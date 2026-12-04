package carddoc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
)

// The prefixes of the three kinds of reference a node can carry.
const (
	FactPrefix  = "fact:"
	CopyPrefix  = "copy."
	AssetPrefix = "asset:"
)

// FactKey is the key of a fact. A well-formed key matches ^[a-z][a-z0-9_]*$.
type FactKey string

// RequiredFacts are the keys a card needs before its facts can be locked.
// Callers never modify it.
var RequiredFacts = []FactKey{"bride", "groom", "date", "venue"}

var (
	// ErrFactRef reports a string that is not FactPrefix followed by a
	// well-formed key.
	ErrFactRef = errors.New("carddoc: malformed fact reference")
	// ErrFactValuesJSON is returned when a FactValues is encoded as JSON.
	ErrFactValuesJSON = errors.New("carddoc: fact values cannot be encoded as JSON")
)

// The separators of the hashed encoding: the ASCII unit separator after a key
// and the record separator after a value.
const (
	hashAfterKey   = 0x1F
	hashAfterValue = 0x1E
)

// ParseFactRef returns the key of a reference of the form fact:<key>. Any
// other string gives an empty key and an error that is ErrFactRef and whose
// text does not repeat the input.
func ParseFactRef(ref string) (FactKey, error) {
	key, ok := strings.CutPrefix(ref, FactPrefix)
	if !ok || !validFactKey(key) {
		return "", ErrFactRef
	}
	return FactKey(key), nil
}

// validFactKey reports whether key matches ^[a-z][a-z0-9_]*$.
func validFactKey(key string) bool {
	if key == "" || !isLower(key[0]) {
		return false
	}
	for i := 1; i < len(key); i++ {
		c := key[i]
		if !isLower(c) && !isDigit(c) && c != '_' {
			return false
		}
	}
	return true
}

func isLower(c byte) bool { return c >= 'a' && c <= 'z' }
func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// Ref returns the reference to the key: FactPrefix followed by the key. It
// does not validate the key.
func (k FactKey) Ref() string {
	return FactPrefix + string(k)
}

// HashFacts returns the lower-case hex SHA-256 over the keys in ascending byte
// order, each written as key, 0x1F, value, 0x1E. Keys and values are hashed
// byte for byte: no trimming and no Unicode normalisation. A nil or empty map
// hashes the empty input.
func HashFacts(values map[FactKey]string) string {
	return hashFacts(values, slices.Sorted(maps.Keys(values)))
}

// hashFacts hashes values in the order of keys, which holds every key of
// values in ascending byte order.
func hashFacts(values map[FactKey]string, keys []FactKey) string {
	h := sha256.New()
	for _, k := range keys {
		// A hash.Hash never returns an error from Write.
		_, _ = io.WriteString(h, string(k))
		_, _ = h.Write([]byte{hashAfterKey})
		_, _ = io.WriteString(h, values[k])
		_, _ = h.Write([]byte{hashAfterValue})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// FactsRef names a set of facts without their values: the keys in ascending
// order and the hash. It is safe to log, to checkpoint and to send to a model.
type FactsRef struct {
	Keys   []FactKey `json:"keys"`
	SHA256 string    `json:"sha256"`
}

// FactValues is the only type that holds fact values. It is immutable and safe
// for concurrent use. fmt, slog and JSON encoding of it reveal the hash and
// never a value or a key; JSON encoding fails. The zero value is the empty set.
type FactValues struct {
	// The values sit behind a pointer so that fmt, when it cannot call the
	// methods below (an unexported field of another package's struct), finds
	// an address to print and nothing else.
	set *factSet
}

// factSet is the immutable content of a FactValues. It is never exposed.
type factSet struct {
	values map[FactKey]string
	keys   []FactKey // ascending byte order
	sha256 string
}

// NewFactValues returns the set holding a copy of values. Keys are kept as
// given, without validation; a nil map gives the empty set.
func NewFactValues(values map[FactKey]string) FactValues {
	if len(values) == 0 {
		return FactValues{}
	}
	set := &factSet{values: maps.Clone(values)}
	set.keys = slices.Sorted(maps.Keys(set.values))
	set.sha256 = hashFacts(set.values, set.keys)
	return FactValues{set: set}
}

// Value returns the value of k byte for byte and true when k is present, also
// when the value is empty; otherwise "" and false.
func (f FactValues) Value(k FactKey) (string, bool) {
	if f.set == nil {
		return "", false
	}
	v, ok := f.set.values[k]
	return v, ok
}

// Keys returns every key in ascending byte order, in a slice the caller owns.
func (f FactValues) Keys() []FactKey {
	if f.set == nil {
		return nil
	}
	return slices.Clone(f.set.keys)
}

// SHA256 returns HashFacts of the values.
func (f FactValues) SHA256() string {
	if f.set == nil {
		return HashFacts(nil)
	}
	return f.set.sha256
}

// Ref returns the keys and the hash, without any value.
func (f FactValues) Ref() FactsRef {
	return FactsRef{Keys: f.Keys(), SHA256: f.SHA256()}
}

// Missing returns, in the order of RequiredFacts, each required key that is
// absent or whose value is the empty string.
func (f FactValues) Missing() []FactKey {
	var missing []FactKey
	for _, k := range RequiredFacts {
		if v, _ := f.Value(k); v == "" {
			missing = append(missing, k)
		}
	}
	return missing
}

// String returns exactly "FactValues(sha256=<hash>)" and never a value.
func (f FactValues) String() string {
	return "FactValues(sha256=" + f.SHA256() + ")"
}

// GoString returns the same text as String, so that %#v reveals no value.
func (f FactValues) GoString() string {
	return f.String()
}

// Format writes the text of String for every verb, flag, width and precision.
func (f FactValues) Format(s fmt.State, verb rune) {
	// fmt.State has nowhere to report a write error: fmt drops it as well.
	_, _ = io.WriteString(s, f.String())
}

// LogValue returns slog.StringValue of String, so that every slog handler
// logs the hash and never a value.
func (f FactValues) LogValue() slog.Value {
	return slog.StringValue(f.String())
}

// MarshalJSON always fails with ErrFactValuesJSON and returns no bytes.
func (f FactValues) MarshalJSON() ([]byte, error) {
	return nil, ErrFactValuesJSON
}
