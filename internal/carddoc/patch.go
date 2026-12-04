package carddoc

import "errors"

// MaxPatchBytes is the largest input ParsePatch accepts: 256 KiB.
const MaxPatchBytes = 1 << 18

// The sentinel errors of the patch engine. Match them with errors.Is.
var (
	// ErrEmptyPatch reports a patch without operations, or a nil patch.
	ErrEmptyPatch = errors.New("carddoc: patch has no operations")
	// ErrWrongCard reports a patch whose Card is not the id of the document.
	ErrWrongCard = errors.New("carddoc: patch is for another card")
	// ErrVersionConflict reports a patch whose BaseVersion is not the version
	// of the document: somebody changed the card in between.
	ErrVersionConflict = errors.New("carddoc: base version is stale")
	// ErrFactsLocked reports a patch for which TouchesFacts is true.
	ErrFactsLocked = errors.New("carddoc: facts cannot be written through a patch")
	// ErrUnknownNode reports an update, move or remove of a node id the
	// document does not have.
	ErrUnknownNode = errors.New("carddoc: unknown node")
	// ErrUnknownLayer reports a layer id the document does not have, in add,
	// move or remove_layer.
	ErrUnknownLayer = errors.New("carddoc: unknown layer")
	// ErrUnknownPath reports a Set key outside the vocabulary of UpdatePaths.
	ErrUnknownPath = errors.New("carddoc: unknown path")
	// ErrDuplicateID reports an added node or layer whose id is already used by
	// a layer or a node.
	ErrDuplicateID = errors.New("carddoc: duplicate id")
	// ErrInvalidValue reports a Set entry or a Value of the wrong JSON type or
	// shape, and an Index outside the layer.
	ErrInvalidValue = errors.New("carddoc: invalid value")
	// ErrPatchDecode reports an input that is not exactly one JSON object of
	// the shape of Patch: malformed JSON, an unknown or duplicate member,
	// invalid UTF-8, a wrong type, an empty card or a base version below 1.
	ErrPatchDecode = errors.New("carddoc: patch does not decode")
	// ErrPatchTooLarge reports an input longer than MaxPatchBytes.
	ErrPatchTooLarge = errors.New("carddoc: patch is too large")
	// ErrInvalidOp reports an operation of an unknown kind, without a member
	// its kind requires, or with a member its kind does not use.
	ErrInvalidOp = errors.New("carddoc: malformed operation")
	// ErrUnknownKey reports a set_copy, set_swatch or set_style that deletes an
	// entry the document does not have.
	ErrUnknownKey = errors.New("carddoc: unknown key")
)

// Patch is a typed change to one card against a known version. A chat request
// and a drag produce the same patch.
type Patch struct {
	Card        string `json:"card"`
	BaseVersion int    `json:"base_version"`
	Ops         []Op   `json:"ops"`
	Reason      string `json:"reason,omitzero"`
}

// Result is the outcome of a successful Apply: the new document, its version
// (the base version plus one), the ids and keys the patch touched in order of
// first touch without repeats, and the advisory warnings of the new document,
// nil when there is none.
type Result struct {
	Doc      *Doc     `json:"-"`
	Version  int      `json:"version"`
	Changed  []string `json:"changed"`
	Warnings []string `json:"warnings,omitzero"`
}

// PatchError reports the operation that failed: its zero-based index, its kind
// and the cause, which is or wraps one of the sentinel errors.
type PatchError struct {
	Op   int // index of the failing operation
	Kind OpKind
	Err  error
}

// Error returns a text that starts with "carddoc:" and holds the index of the
// operation and, when it is one of the nine constants, its kind. It contains no
// id, key, path or value of the patch; its exact wording is not guaranteed.
func (e *PatchError) Error() string {
	panic("harness:stub phase-05")
}

// Unwrap returns Err, so that errors.Is finds the sentinel.
func (e *PatchError) Unwrap() error {
	panic("harness:stub phase-05")
}

// ParsePatch parses one patch. It is strict about the envelope and the
// operations and leaves Set and Value raw. An input longer than MaxPatchBytes
// is ErrPatchTooLarge; malformed JSON, an unknown or duplicate member, a wrong
// type, an empty card or a base version below 1 is ErrPatchDecode; no
// operation is ErrEmptyPatch; an operation that does not fit its kind is a
// *PatchError wrapping ErrInvalidOp. The patch is nil on every error.
// ParsePatch never panics and never reports ErrFactsLocked.
func ParsePatch(data []byte) (*Patch, error) {
	panic("harness:stub phase-05")
}

// TouchesFacts reports whether any operation would write a fact rather than
// reference one: a Set key that begins with "facts" or is one of text, content,
// literal, value, raw, string, caption, label; an add or add_layer whose Value
// carries such a member at any depth; or a bind that is neither null nor a
// well-formed fact reference. Re-pointing a binding from one reference to
// another does not touch facts. It is false for a nil patch and never panics.
func (p *Patch) TouchesFacts() bool {
	panic("harness:stub phase-05")
}

// Apply applies the operations of p in order to a clone of doc, atomically,
// validates the result and returns it with Version = BaseVersion + 1. It never
// modifies doc or p. It fails with ErrNilDoc, ErrEmptyPatch, ErrWrongCard,
// ErrVersionConflict, in that order; with a *PatchError wrapping ErrFactsLocked
// when p.TouchesFacts(); with a *PatchError wrapping the sentinel of the first
// operation that fails; with a *ValidationError when the result is invalid;
// and with ErrTooLarge or ErrEncode when the result has no storable encoding.
// The result is nil on every error.
func Apply(doc *Doc, p *Patch) (*Result, error) {
	panic("harness:stub phase-05")
}
