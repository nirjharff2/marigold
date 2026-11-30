package store

import "errors"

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

// NewAESGCM returns a Sealer that uses AES-256-GCM with key, which must be exactly
// 32 bytes and is not retained. A sealed value is a random 12-byte nonce, the
// ciphertext and the 16-byte tag, in that order.
func NewAESGCM(key []byte) (Sealer, error) {
	panic("harness:stub phase-01")
}
