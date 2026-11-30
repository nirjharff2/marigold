package store_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"marigold/internal/store"
)

// The sizes of the contract: a sealed value is a 12-byte nonce, the ciphertext
// and a 16-byte tag.
const (
	nonceSize    = 12
	tagSize      = 16
	sealOverhead = nonceSize + tagSize
)

// sealKey returns n bytes of a fixed pattern that starts at seed.
func sealKey(n int, seed byte) []byte {
	key := make([]byte, n)
	for i := range key {
		key[i] = seed + byte(i*7)
	}
	return key
}

// sealText returns n bytes of plaintext of a fixed pattern.
func sealText(n int) []byte {
	text := make([]byte, n)
	for i := range text {
		text[i] = byte('a' + i%26)
	}
	return text
}

// newSealer returns a Sealer for key and fails the test when there is none.
func newSealer(t *testing.T, key []byte) store.Sealer {
	t.Helper()
	s, err := store.NewAESGCM(key)
	if err != nil {
		t.Fatalf("NewAESGCM with a key of %d bytes returned the error %v, want nil", len(key), err)
	}
	if s == nil {
		t.Fatalf("NewAESGCM with a key of %d bytes returned a nil Sealer and a nil error", len(key))
	}
	return s
}

// mustSeal seals and fails the test on an error.
func mustSeal(t *testing.T, s store.Sealer, plaintext, aad []byte) []byte {
	t.Helper()
	sealed, err := s.Seal(plaintext, aad)
	if err != nil {
		t.Fatalf("Seal of %d bytes returned the error %v, want nil", len(plaintext), err)
	}
	return sealed
}

// checkUnseal asserts that Open refused: nil bytes and ErrUnseal.
func checkUnseal(t *testing.T, what string, got []byte, err error) {
	t.Helper()
	if !errors.Is(err, store.ErrUnseal) {
		t.Errorf("Open of %s returned the error %v, want one that is ErrUnseal", what, err)
	}
	if got != nil {
		t.Errorf("Open of %s returned %d bytes together with its error, want nil bytes", what, len(got))
	}
}

// standardGCM returns AES-256-GCM of the standard library for key.
func standardGCM(t *testing.T, key []byte) cipher.AEAD {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM: %v", err)
	}
	return gcm
}

// AC-01-7: NewAESGCM returns a Sealer for a key of exactly 32 bytes and a nil
// Sealer with ErrKeySize for every other length, 0, 16 and 24 included. The
// error text holds no key material.
func TestNewAESGCMAcceptsOnlyAKeyOf32Bytes(t *testing.T) {
	for _, n := range []int{0, 1, 16, 24, 31, 33, 48, 64} {
		t.Run(fmt.Sprintf("%d bytes", n), func(t *testing.T) {
			// A printable key, so that it would be found in a text.
			key := []byte(strings.Repeat("zz-key-material-7f3a-", 4)[:n])
			s, err := store.NewAESGCM(key)
			if !errors.Is(err, store.ErrKeySize) {
				t.Errorf("NewAESGCM with a key of %d bytes returned the error %v, want one that is ErrKeySize", n, err)
			}
			if s != nil {
				t.Errorf("NewAESGCM with a key of %d bytes returned a Sealer together with its error, want nil", n)
			}
			if err != nil && n >= 8 && strings.Contains(err.Error(), string(key[:8])) {
				t.Errorf("the error text of NewAESGCM holds key material: %q", err.Error())
			}
		})
	}

	t.Run("a nil key", func(t *testing.T) {
		s, err := store.NewAESGCM(nil)
		if !errors.Is(err, store.ErrKeySize) || s != nil {
			t.Errorf("NewAESGCM(nil) returned a Sealer %v and the error %v, want nil and ErrKeySize", s != nil, err)
		}
	})

	t.Run("32 bytes", func(t *testing.T) {
		s, err := store.NewAESGCM(sealKey(32, 3))
		if err != nil {
			t.Fatalf("NewAESGCM with a key of 32 bytes returned the error %v, want nil", err)
		}
		if s == nil {
			t.Fatalf("NewAESGCM with a key of 32 bytes returned a nil Sealer")
		}
	})
}

// AC-01-7: Open returns the plaintext of a value that Seal produced with the
// same additional data.
func TestSealerRoundTripsPlaintextWithMatchingAdditionalData(t *testing.T) {
	s := newSealer(t, sealKey(32, 3))
	aads := []struct {
		name string
		aad  []byte
	}{
		{"additional data", []byte("card:0192f3a1|key:bride")},
		{"no additional data", nil},
	}
	for _, size := range []int{1, 16, 1000} {
		for _, a := range aads {
			t.Run(fmt.Sprintf("%d bytes with %s", size, a.name), func(t *testing.T) {
				plaintext := sealText(size)
				sealed := mustSeal(t, s, plaintext, a.aad)
				got, err := s.Open(sealed, a.aad)
				if err != nil {
					t.Fatalf("Open returned the error %v, want the plaintext", err)
				}
				if !bytes.Equal(got, plaintext) {
					t.Errorf("Open returned %q, want the plaintext %q", got, plaintext)
				}
			})
		}
	}
}

// AC-01-7: Open fails with ErrUnseal and returns nil bytes when the
// additional data differs in a byte or in length.
func TestSealerOpenFailsWithOtherAdditionalData(t *testing.T) {
	s := newSealer(t, sealKey(32, 3))
	plaintext := sealText(16)
	aad := []byte("card:0192f3a1|key:bride")
	sealed := mustSeal(t, s, plaintext, aad)

	others := []struct {
		name string
		aad  []byte
	}{
		{"one byte changed", []byte("card:0192f3a1|key:groom")},
		{"the first byte changed", []byte("Card:0192f3a1|key:bride")},
		{"one byte shorter", aad[:len(aad)-1]},
		{"one byte longer", append(bytes.Clone(aad), 'x')},
		{"empty", []byte{}},
		{"nil", nil},
	}
	for _, o := range others {
		t.Run(o.name, func(t *testing.T) {
			got, err := s.Open(sealed, o.aad)
			checkUnseal(t, "a value with other additional data", got, err)
		})
	}

	t.Run("additional data where none was sealed", func(t *testing.T) {
		bare := mustSeal(t, s, plaintext, nil)
		got, err := s.Open(bare, []byte("x"))
		checkUnseal(t, "a value sealed without additional data", got, err)
	})
}

// AC-01-7: Open fails with ErrUnseal when any bit of the sealed value is
// changed, in the nonce, the ciphertext or the tag.
func TestSealerOpenFailsWhenAnyBitOfTheSealedValueIsFlipped(t *testing.T) {
	s := newSealer(t, sealKey(32, 3))
	plaintext := sealText(5)
	aad := []byte("card:0192f3a1|key:bride")
	sealed := mustSeal(t, s, plaintext, aad)
	if len(sealed) != len(plaintext)+sealOverhead {
		t.Fatalf("len(sealed) = %d, want %d", len(sealed), len(plaintext)+sealOverhead)
	}

	part := func(i int) string {
		switch {
		case i < nonceSize:
			return "nonce"
		case i < len(sealed)-tagSize:
			return "ciphertext"
		default:
			return "tag"
		}
	}
	// The first, a middle and the last byte are among them: every bit of
	// every byte is flipped once.
	for i := range sealed {
		for bit := range 8 {
			changed := bytes.Clone(sealed)
			changed[i] ^= 1 << bit
			got, err := s.Open(changed, aad)
			if !errors.Is(err, store.ErrUnseal) || got != nil {
				t.Errorf("Open with bit %d of byte %d (%s) flipped returned %d bytes and the error %v, want nil bytes and ErrUnseal", bit, i, part(i), len(got), err)
			}
		}
	}

	got, err := s.Open(sealed, aad)
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Errorf("Open of the unchanged value returned %q and the error %v, want the plaintext", got, err)
	}
}

// AC-01-7: two calls of Seal with equal arguments return different bytes: the
// nonces differ.
func TestSealerSealsTheSamePlaintextToDifferentBytes(t *testing.T) {
	s := newSealer(t, sealKey(32, 3))
	plaintext := sealText(16)
	aad := []byte("card:0192f3a1|key:bride")

	const n = 64
	nonces := make(map[string]bool, n)
	values := make(map[string]bool, n)
	for range n {
		sealed := mustSeal(t, s, plaintext, aad)
		if len(sealed) < nonceSize {
			t.Fatalf("Seal returned %d bytes, want at least the nonce", len(sealed))
		}
		nonces[string(sealed[:nonceSize])] = true
		values[string(sealed)] = true
	}
	if len(values) != n {
		t.Errorf("%d calls of Seal with equal arguments returned %d different values, want %d", n, len(values), n)
	}
	if len(nonces) != n {
		t.Errorf("%d calls of Seal used %d different nonces, want %d", n, len(nonces), n)
	}
}

// AC-01-22: a sealed value is the 12-byte nonce, the ciphertext and the
// 16-byte tag of standard AES-256-GCM: 28 bytes longer than the plaintext, and
// the standard library opens it; a value the standard library sealed in that
// form is opened by the Sealer.
func TestSealedValueIsNonceCiphertextAndTagOfStandardAESGCM(t *testing.T) {
	key := sealKey(32, 3)
	s := newSealer(t, key)
	gcm := standardGCM(t, key)
	if gcm.NonceSize() != nonceSize || gcm.Overhead() != tagSize {
		t.Fatalf("test error: the standard GCM has a nonce of %d and a tag of %d bytes", gcm.NonceSize(), gcm.Overhead())
	}
	aads := []struct {
		name string
		aad  []byte
	}{
		{"additional data", []byte("card:0192f3a1|key:bride")},
		{"no additional data", nil},
	}
	for _, size := range []int{0, 1, 100} {
		for _, a := range aads {
			t.Run(fmt.Sprintf("%d bytes with %s", size, a.name), func(t *testing.T) {
				plaintext := sealText(size)
				sealed := mustSeal(t, s, plaintext, a.aad)
				if len(sealed) != len(plaintext)+sealOverhead {
					t.Fatalf("len(sealed) = %d for a plaintext of %d bytes, want %d", len(sealed), len(plaintext), len(plaintext)+sealOverhead)
				}
				got, err := gcm.Open(nil, sealed[:nonceSize], sealed[nonceSize:], a.aad)
				if err != nil {
					t.Fatalf("the standard library cannot open sealed[12:] with the nonce sealed[:12]: %v", err)
				}
				if !bytes.Equal(got, plaintext) {
					t.Errorf("the standard library opened the value to %q, want %q", got, plaintext)
				}

				nonce := sealKey(nonceSize, 200)
				foreign := append(bytes.Clone(nonce), gcm.Seal(nil, nonce, plaintext, a.aad)...)
				got, err = s.Open(foreign, a.aad)
				if err != nil {
					t.Fatalf("Open of nonce, ciphertext and tag from the standard library returned the error %v", err)
				}
				if !bytes.Equal(got, plaintext) {
					t.Errorf("Open of a value from the standard library returned %q, want %q", got, plaintext)
				}
			})
		}
	}
}

// AC-01-22: Open fails with ErrUnseal for a value that is too short, nil and
// empty included, for a truncated and for an extended value.
func TestSealerOpenFailsForATruncatedOrExtendedValue(t *testing.T) {
	s := newSealer(t, sealKey(32, 3))
	aad := []byte("card:0192f3a1|key:bride")
	sealed := mustSeal(t, s, sealText(100), aad)
	empty := mustSeal(t, s, nil, aad)

	tests := []struct {
		name   string
		sealed []byte
	}{
		{"nil", nil},
		{"an empty slice", []byte{}},
		{"one byte", []byte{1}},
		{"12 bytes", bytes.Repeat([]byte{7}, nonceSize)},
		{"27 bytes", bytes.Repeat([]byte{7}, sealOverhead-1)},
		{"28 bytes that Seal did not produce", bytes.Repeat([]byte{7}, sealOverhead)},
		{"a sealed empty plaintext without its last byte", empty[:len(empty)-1]},
		{"a sealed value without its last byte", sealed[:len(sealed)-1]},
		{"a sealed value without its first byte", sealed[1:]},
		{"only the nonce and the tag of a sealed value", append(bytes.Clone(sealed[:nonceSize]), sealed[len(sealed)-tagSize:]...)},
		{"a sealed value with an extra byte", append(bytes.Clone(sealed), 0)},
		{"a sealed value with an extra byte in front", append([]byte{0}, sealed...)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.Open(tc.sealed, aad)
			checkUnseal(t, tc.name, got, err)
		})
	}
}

// AC-01-22: a Sealer of another key fails with ErrUnseal, and two Sealers made
// from equal keys open each other's values.
func TestSealerOpensOnlyWithTheSameKey(t *testing.T) {
	key := sealKey(32, 3)
	s := newSealer(t, key)
	plaintext := sealText(100)
	aad := []byte("card:0192f3a1|key:bride")
	sealed := mustSeal(t, s, plaintext, aad)

	t.Run("another key", func(t *testing.T) {
		other := sealKey(32, 3)
		other[31] ^= 1
		got, err := newSealer(t, other).Open(sealed, aad)
		checkUnseal(t, "a value sealed under another key", got, err)
	})

	t.Run("a copy of the key", func(t *testing.T) {
		twin := newSealer(t, bytes.Clone(key))
		got, err := twin.Open(sealed, aad)
		if err != nil || !bytes.Equal(got, plaintext) {
			t.Errorf("a Sealer from a copy of the key returned %q and the error %v, want the plaintext", got, err)
		}
		back, err := s.Open(mustSeal(t, twin, plaintext, aad), aad)
		if err != nil || !bytes.Equal(back, plaintext) {
			t.Errorf("the first Sealer returned %q and the error %v for a value of its twin, want the plaintext", back, err)
		}
	})
}

// AC-01-22: an empty plaintext seals to 28 bytes and opens to zero bytes, and
// a nil and an empty additional data are equal.
func TestSealerRoundTripsAnEmptyPlaintextAndNilAdditionalData(t *testing.T) {
	s := newSealer(t, sealKey(32, 3))

	sealed := mustSeal(t, s, nil, nil)
	if len(sealed) != sealOverhead {
		t.Errorf("Seal(nil, nil) returned %d bytes, want %d", len(sealed), sealOverhead)
	}
	for _, aad := range [][]byte{nil, {}} {
		got, err := s.Open(sealed, aad)
		if err != nil {
			t.Errorf("Open of a sealed empty plaintext with aad %#v returned the error %v, want nil", aad, err)
		}
		if len(got) != 0 {
			t.Errorf("Open of a sealed empty plaintext returned %d bytes, want none", len(got))
		}
	}

	plaintext := sealText(16)
	withEmpty := mustSeal(t, s, plaintext, []byte{})
	got, err := s.Open(withEmpty, nil)
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Errorf("Open with a nil aad of a value sealed with an empty aad returned %q and the error %v, want the plaintext", got, err)
	}

	emptyText := mustSeal(t, s, []byte{}, []byte("aad"))
	if len(emptyText) != sealOverhead {
		t.Errorf("Seal of an empty plaintext returned %d bytes, want %d", len(emptyText), sealOverhead)
	}
	got, err = s.Open(emptyText, []byte("aad"))
	if err != nil || len(got) != 0 {
		t.Errorf("Open of a sealed empty plaintext returned %d bytes and the error %v, want none and nil", len(got), err)
	}
}

// AC-01-22: NewAESGCM does not retain the key slice: overwriting it afterwards
// does not change the Sealer.
func TestSealerDoesNotRetainTheKeySlice(t *testing.T) {
	key := sealKey(32, 3)
	original := bytes.Clone(key)
	s := newSealer(t, key)
	plaintext := sealText(100)
	aad := []byte("card:0192f3a1|key:bride")
	sealed := mustSeal(t, s, plaintext, aad)

	clear(key)

	got, err := s.Open(sealed, aad)
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Fatalf("after the key slice was overwritten, Open returned %q and the error %v, want the plaintext", got, err)
	}
	// What it seals now still belongs to the original key.
	after := mustSeal(t, s, plaintext, aad)
	gcm := standardGCM(t, original)
	if len(after) < sealOverhead {
		t.Fatalf("Seal returned %d bytes, want at least %d", len(after), sealOverhead)
	}
	opened, err := gcm.Open(nil, after[:nonceSize], after[nonceSize:], aad)
	if err != nil || !bytes.Equal(opened, plaintext) {
		t.Errorf("a value sealed after the key slice was overwritten does not open under the original key: %v", err)
	}
}

// guarded returns a slice of n bytes of content inside a larger array whose
// other bytes hold a guard value, and the whole array. A callee that appends
// to its argument or works in place leaves a trace in the array.
func guarded(content []byte) (arg, array []byte) {
	const pad = 64
	array = bytes.Repeat([]byte{0xA5}, pad+len(content)+pad)
	copy(array[pad:], content)
	return array[pad : pad+len(content)], array
}

// AC-01-22: Seal and Open do not modify their arguments, not even the spare
// capacity behind them, and the slice they return shares no memory with them.
func TestSealerDoesNotModifyItsArguments(t *testing.T) {
	s := newSealer(t, sealKey(32, 3))
	plaintextBytes := sealText(100)
	aadBytes := []byte("card:0192f3a1|key:bride")

	plaintext, plaintextArray := guarded(plaintextBytes)
	aad, aadArray := guarded(aadBytes)
	plaintextBefore, aadBefore := bytes.Clone(plaintextArray), bytes.Clone(aadArray)

	sealedBytes := mustSeal(t, s, plaintext, aad)
	if !bytes.Equal(plaintextArray, plaintextBefore) {
		t.Errorf("Seal changed its plaintext argument or the memory around it")
	}
	if !bytes.Equal(aadArray, aadBefore) {
		t.Errorf("Seal changed its aad argument or the memory around it")
	}

	// Changing the result must not reach the arguments.
	kept := bytes.Clone(sealedBytes)
	for i := range sealedBytes {
		sealedBytes[i] ^= 0xFF
	}
	if !bytes.Equal(plaintextArray, plaintextBefore) || !bytes.Equal(aadArray, aadBefore) {
		t.Errorf("the slice Seal returned shares memory with its arguments")
	}

	sealed, sealedArray := guarded(kept)
	sealedBefore := bytes.Clone(sealedArray)
	got, err := s.Open(sealed, aad)
	if err != nil {
		t.Fatalf("Open returned the error %v, want the plaintext", err)
	}
	if !bytes.Equal(got, plaintextBytes) {
		t.Fatalf("Open returned %q, want the plaintext", got)
	}
	if !bytes.Equal(sealedArray, sealedBefore) {
		t.Errorf("Open changed its sealed argument or the memory around it")
	}
	if !bytes.Equal(aadArray, aadBefore) {
		t.Errorf("Open changed its aad argument or the memory around it")
	}
	for i := range got {
		got[i] ^= 0xFF
	}
	if !bytes.Equal(sealedArray, sealedBefore) || !bytes.Equal(aadArray, aadBefore) {
		t.Errorf("the slice Open returned shares memory with its arguments")
	}

	// A failing Open leaves its arguments alone as well.
	wrong, wrongArray := guarded(kept)
	wrong[len(wrong)-1] ^= 1
	wrongBefore := bytes.Clone(wrongArray)
	if _, err := s.Open(wrong, aad); !errors.Is(err, store.ErrUnseal) {
		t.Fatalf("Open of a changed value returned the error %v, want ErrUnseal", err)
	}
	if !bytes.Equal(wrongArray, wrongBefore) {
		t.Errorf("a failing Open changed its sealed argument or the memory around it")
	}
}

// AC-01-22: a Sealer is safe for concurrent use: sixteen goroutines seal and
// open through one Sealer.
func TestSealerIsSafeForConcurrentUse(t *testing.T) {
	s := newSealer(t, sealKey(32, 3))
	const goroutines, rounds = 16, 50

	start := make(chan struct{})
	failures := make([]error, goroutines)
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			<-start
			aad := fmt.Appendf(nil, "goroutine:%d", g)
			for r := range rounds {
				plaintext := sealText(g*8 + r)
				sealed, err := s.Seal(plaintext, aad)
				if err != nil {
					failures[g] = fmt.Errorf("round %d: Seal: %w", r, err)
					return
				}
				got, err := s.Open(sealed, aad)
				if err != nil {
					failures[g] = fmt.Errorf("round %d: Open: %w", r, err)
					return
				}
				if !bytes.Equal(got, plaintext) {
					failures[g] = fmt.Errorf("round %d: Open returned %q, want %q", r, got, plaintext)
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()

	for g, err := range failures {
		if err != nil {
			t.Errorf("goroutine %d: %v", g, err)
		}
	}
}
