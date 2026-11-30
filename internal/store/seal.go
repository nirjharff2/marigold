package store

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
)

// Sealer encrypts small secrets before they are stored and authenticates the
// additional data they are bound to. An implementation is safe for concurrent use.
type Sealer interface {
	// Seal encrypts plaintext and binds the result to aad. Two calls with equal
	// arguments return different bytes.
	Seal(plaintext, aad []byte) ([]byte, error)
	// Open returns the plaintext of a value that Seal produced under the same
	// key with the same aad. For anything else it fails with ErrUnseal.
	Open(sealed, aad []byte) ([]byte, error)
}

// ErrKeySize is the error of NewAESGCM for a key that is not exactly 32 bytes.
var ErrKeySize = errors.New("store: sealing key must be 32 bytes")

// ErrUnseal is the error of Sealer.Open for a value that does not authenticate:
// another key, other additional data, a changed or a truncated value.
var ErrUnseal = errors.New("store: sealed value cannot be opened")

// sealKeySize is the length of an AES-256 key in bytes.
const sealKeySize = 32

// NewAESGCM returns a Sealer that uses AES-256-GCM with key, which must be exactly
// 32 bytes and is not retained. A sealed value is a random 12-byte nonce, the
// ciphertext and the 16-byte tag, in that order.
func NewAESGCM(key []byte) (Sealer, error) {
	// aes.NewCipher takes 16 and 24 bytes too, for AES-128 and AES-192.
	if len(key) != sealKeySize {
		return nil, ErrKeySize
	}
	// The cipher expands key into a schedule of its own: key is not kept.
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create the AES-256 cipher: %w", err)
	}
	// This AEAD draws a 12-byte nonce from crypto/rand for every Seal and
	// writes it in front of the ciphertext and the tag; Open reads it there.
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("create the AES-256-GCM mode: %w", err)
	}
	return aesGCM{aead: aead}, nil
}

// aesGCM is the Sealer of NewAESGCM. The AEAD holds the key schedule and no other
// state, so one value serves any number of goroutines.
type aesGCM struct {
	aead cipher.AEAD
}

// Seal returns nonce, ciphertext and tag in a slice of their own.
func (s aesGCM) Seal(plaintext, aad []byte) ([]byte, error) {
	return s.aead.Seal(nil, nil, plaintext, aad), nil
}

// Open returns the plaintext in a slice of its own, or ErrUnseal. The AEAD's own
// error says nothing more: it is the same for every value that does not open.
func (s aesGCM) Open(sealed, aad []byte) ([]byte, error) {
	plaintext, err := s.aead.Open(nil, nil, sealed, aad)
	if err != nil {
		return nil, ErrUnseal
	}
	return plaintext, nil
}
