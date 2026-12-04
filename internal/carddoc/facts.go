package carddoc

import (
	"errors"
	"fmt"
	"log/slog"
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

// ParseFactRef returns the key of a reference of the form fact:<key>. Any
// other string gives an empty key and an error that is ErrFactRef and whose
// text does not repeat the input.
func ParseFactRef(ref string) (FactKey, error) {
	panic("harness:stub phase-04")
}

// Ref returns the reference to the key: FactPrefix followed by the key. It
// does not validate the key.
func (k FactKey) Ref() string {
	panic("harness:stub phase-04")
}

// HashFacts returns the lower-case hex SHA-256 over the keys in ascending byte
// order, each written as key, 0x1F, value, 0x1E. Keys and values are hashed
// byte for byte: no trimming and no Unicode normalisation. A nil or empty map
// hashes the empty input.
func HashFacts(values map[FactKey]string) string {
	panic("harness:stub phase-04")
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
type FactValues struct{}

// NewFactValues returns the set holding a copy of values. Keys are kept as
// given, without validation; a nil map gives the empty set.
func NewFactValues(values map[FactKey]string) FactValues {
	panic("harness:stub phase-04")
}

// Value returns the value of k byte for byte and true when k is present, also
// when the value is empty; otherwise "" and false.
func (f FactValues) Value(k FactKey) (string, bool) {
	panic("harness:stub phase-04")
}

// Keys returns every key in ascending byte order, in a slice the caller owns.
func (f FactValues) Keys() []FactKey {
	panic("harness:stub phase-04")
}

// SHA256 returns HashFacts of the values.
func (f FactValues) SHA256() string {
	panic("harness:stub phase-04")
}

// Ref returns the keys and the hash, without any value.
func (f FactValues) Ref() FactsRef {
	panic("harness:stub phase-04")
}

// Missing returns, in the order of RequiredFacts, each required key that is
// absent or whose value is the empty string.
func (f FactValues) Missing() []FactKey {
	panic("harness:stub phase-04")
}

// String returns exactly "FactValues(sha256=<hash>)" and never a value.
func (f FactValues) String() string {
	panic("harness:stub phase-04")
}

// GoString returns the same text as String, so that %#v reveals no value.
func (f FactValues) GoString() string {
	panic("harness:stub phase-04")
}

// Format writes the text of String for every verb, flag, width and precision.
func (f FactValues) Format(s fmt.State, verb rune) {
	panic("harness:stub phase-04")
}

// LogValue returns slog.StringValue of String, so that every slog handler
// logs the hash and never a value.
func (f FactValues) LogValue() slog.Value {
	panic("harness:stub phase-04")
}

// MarshalJSON always fails with ErrFactValuesJSON and returns no bytes.
func (f FactValues) MarshalJSON() ([]byte, error) {
	panic("harness:stub phase-04")
}
