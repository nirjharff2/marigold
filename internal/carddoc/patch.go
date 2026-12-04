package carddoc

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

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
	text := "carddoc: patch operation " + strconv.Itoa(e.Op)
	if e.Kind.known() {
		text += " (" + string(e.Kind) + ")"
	}
	if e.Err != nil {
		text += ": " + strings.TrimPrefix(e.Err.Error(), "carddoc: ")
	}
	return text
}

// Unwrap returns Err, so that errors.Is finds the sentinel.
func (e *PatchError) Unwrap() error {
	return e.Err
}

// patchWire is the envelope of a patch with its operations still raw, so that
// an operation that is not a JSON object can be told from an empty one.
type patchWire struct {
	Card        string           `json:"card"`
	BaseVersion int              `json:"base_version"`
	Ops         []jsontext.Value `json:"ops"`
	Reason      string           `json:"reason,omitzero"`
}

// ParsePatch parses one patch. It is strict about the envelope and the
// operations and leaves Set and Value raw. An input longer than MaxPatchBytes
// is ErrPatchTooLarge; malformed JSON, an unknown or duplicate member, a wrong
// type, an empty card or a base version below 1 is ErrPatchDecode; no
// operation is ErrEmptyPatch; an operation that does not fit its kind is a
// *PatchError wrapping ErrInvalidOp. The patch is nil on every error.
// ParsePatch never panics and never reports ErrFactsLocked.
func ParsePatch(data []byte) (*Patch, error) {
	if len(data) > MaxPatchBytes {
		return nil, ErrPatchTooLarge
	}
	if !startsObject(data) {
		return nil, fmt.Errorf("%w: not a JSON object", ErrPatchDecode)
	}
	// The first pass checks the whole input: syntax, UTF-8 and duplicate
	// member names at every depth, Set and Value included.
	var wire patchWire
	if err := json.Unmarshal(data, &wire, json.RejectUnknownMembers(true)); err != nil {
		return nil, patchDecodeError(err)
	}
	p := &Patch{Card: wire.Card, BaseVersion: wire.BaseVersion, Reason: wire.Reason}
	p.Ops = make([]Op, len(wire.Ops))
	for i, raw := range wire.Ops {
		if !startsObject(raw) {
			return nil, fmt.Errorf("%w: operation %d is not a JSON object", ErrPatchDecode, i)
		}
		if err := json.Unmarshal(raw, &p.Ops[i], json.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("%w: operation %d has the wrong shape", ErrPatchDecode, i)
		}
	}
	if p.Card == "" {
		return nil, fmt.Errorf("%w: no card", ErrPatchDecode)
	}
	if p.BaseVersion < 1 {
		return nil, fmt.Errorf("%w: base version below 1", ErrPatchDecode)
	}
	if len(p.Ops) == 0 {
		return nil, ErrEmptyPatch
	}
	for i := range p.Ops {
		if !p.Ops[i].wellFormed() {
			return nil, &PatchError{Op: i, Kind: p.Ops[i].Op, Err: ErrInvalidOp}
		}
	}
	return p, nil
}

// patchDecodeError turns a decoder error into ErrPatchDecode with the byte
// offset only: the decoder's own text quotes member names and values.
func patchDecodeError(err error) error {
	if sem, ok := errors.AsType[*json.SemanticError](err); ok {
		return fmt.Errorf("%w: wrong shape at byte %d", ErrPatchDecode, sem.ByteOffset)
	}
	if syn, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
		return fmt.Errorf("%w: malformed JSON at byte %d", ErrPatchDecode, syn.ByteOffset)
	}
	return ErrPatchDecode
}

// startsObject reports whether the first byte after JSON whitespace opens an
// object. A null would otherwise decode into a zero value.
func startsObject(data []byte) bool {
	for _, c := range data {
		if !isJSONSpace(c) {
			return c == '{'
		}
	}
	return false
}

// isNull reports whether a raw value, without its surrounding JSON whitespace,
// is exactly null.
func isNull(raw jsontext.Value) bool {
	return string(bytes.Trim(raw, " \t\n\r")) == "null"
}

// decodeObject strictly decodes a raw value that must be a JSON object into a
// T: undeclared and duplicate members, invalid UTF-8, wrong types, wrong array
// lengths and numbers outside float64 are refused.
func decodeObject[T any](raw jsontext.Value) (T, bool) {
	var v T
	if !startsObject(raw) {
		return v, false
	}
	if err := json.Unmarshal(raw, &v, json.RejectUnknownMembers(true)); err != nil {
		var zero T
		return zero, false
	}
	return v, true
}

// TouchesFacts reports whether any operation would write a fact rather than
// reference one: a Set key that begins with "facts" or is one of text, content,
// literal, value, raw, string, caption, label; an add or add_layer whose Value
// carries such a member at any depth; or a bind that is neither null nor a
// well-formed fact reference. Re-pointing a binding from one reference to
// another does not touch facts. It is false for a nil patch and never panics.
func (p *Patch) TouchesFacts() bool {
	return p.firstFactsOp() >= 0
}

// firstFactsOp returns the lowest index of an operation that would write a
// fact, or -1. It is the one definition TouchesFacts and Apply share.
func (p *Patch) firstFactsOp() int {
	if p == nil {
		return -1
	}
	for i := range p.Ops {
		if p.Ops[i].writesFact() {
			return i
		}
	}
	return -1
}

// forbiddenPrefix opens every name that addresses the locked facts.
const forbiddenPrefix = "facts"

// forbiddenName reports whether a member name could carry literal text or
// address the locked facts. The comparison is byte for byte.
func forbiddenName(name string) bool {
	if strings.HasPrefix(name, forbiddenPrefix) {
		return true
	}
	switch name {
	case "text", "content", "literal", "value", "raw", "string", "caption", "label":
		return true
	}
	return false
}

// bindAllowed reports whether a raw bind value references a fact rather than
// writing one: null, or a JSON string that is a well-formed fact reference.
func bindAllowed(raw jsontext.Value) bool {
	if isNull(raw) {
		return true
	}
	var ref string
	if err := json.Unmarshal(raw, &ref); err != nil {
		return false
	}
	_, err := ParseFactRef(ref)
	return err == nil
}

// writesFact reports whether the operation has a forbidden Set key, a
// forbidden bind or, for add and add_layer, a forbidden member in its Value.
func (op *Op) writesFact() bool {
	for key, raw := range op.Set {
		if forbiddenName(key) || key == pathBind && !bindAllowed(raw) {
			return true
		}
	}
	if op.Op == OpAdd || op.Op == OpAddLayer {
		return valueWritesFact(op.Value)
	}
	return false
}

// valueWritesFact reads a raw value to its end, duplicate member names
// tolerated, and reports whether any object member at any depth has a
// forbidden name or is a forbidden bind. A value that is not valid JSON
// reports false.
func valueWritesFact(raw jsontext.Value) bool {
	dec := jsontext.NewDecoder(bytes.NewReader(raw), jsontext.AllowDuplicateNames(true))
	found, err := scanValue(dec)
	if err != nil {
		return false
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return false
	}
	return found
}

// scanValue consumes one value from the decoder and reports whether it holds a
// forbidden member. The decoder bounds the nesting depth.
func scanValue(dec *jsontext.Decoder) (bool, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return false, err
	}
	found := false
	switch tok.Kind() {
	case '{':
		for dec.PeekKind() != '}' {
			name, err := dec.ReadToken()
			if err != nil {
				return false, err
			}
			key := name.String()
			if forbiddenName(key) {
				found = true
			}
			if key == pathBind {
				val, err := dec.ReadValue()
				if err != nil {
					return false, err
				}
				if !bindAllowed(val) {
					found = true
				}
				continue
			}
			inner, err := scanValue(dec)
			if err != nil {
				return false, err
			}
			found = found || inner
		}
		_, err = dec.ReadToken()
	case '[':
		for dec.PeekKind() != ']' {
			inner, err := scanValue(dec)
			if err != nil {
				return false, err
			}
			found = found || inner
		}
		_, err = dec.ReadToken()
	}
	return found, err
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
	if doc == nil {
		return nil, ErrNilDoc
	}
	if p == nil || len(p.Ops) == 0 {
		return nil, ErrEmptyPatch
	}
	if p.Card != doc.ID {
		return nil, ErrWrongCard
	}
	if p.BaseVersion != doc.Version {
		return nil, ErrVersionConflict
	}
	if i := p.firstFactsOp(); i >= 0 {
		return nil, &PatchError{Op: i, Kind: p.Ops[i].Op, Err: ErrFactsLocked}
	}

	w := &working{doc: doc.Clone(), seen: map[string]bool{}}
	for i := range p.Ops {
		if err := w.apply(&p.Ops[i]); err != nil {
			return nil, &PatchError{Op: i, Kind: p.Ops[i].Op, Err: err}
		}
	}

	w.doc.Version = p.BaseVersion + 1
	if err := Validate(w.doc); err != nil {
		return nil, err
	}
	encoded, err := w.doc.Encode()
	if err != nil {
		return nil, err
	}
	if len(encoded) > MaxDocBytes {
		return nil, ErrTooLarge
	}
	return &Result{
		Doc:      w.doc,
		Version:  w.doc.Version,
		Changed:  w.changed,
		Warnings: warnings(w.doc),
	}, nil
}

// warnings returns the advisory findings of a document in document order, nil
// when there is none. They hold ids, plates and swatch keys only.
func warnings(d *Doc) []string {
	var out []string
	s := d.Size
	for li := range d.Layers {
		l := &d.Layers[li]
		offPress := l.Plate == PlateFoil || l.Plate == PlateEmboss
		for ni := range l.Nodes {
			n := &l.Nodes[ni]
			if offPress {
				if sw, ok := d.Swatches[n.Fill]; ok && sw.CMYK != nil {
					out = append(out, n.ID+" on "+string(l.Plate)+": fill "+n.Fill+" is a process colour")
				}
			}
			if at := n.AtMM; n.Type == NodeText && at != nil &&
				(at[0] < s.SafeMM || at[0] > s.WMM-s.SafeMM || at[1] < s.SafeMM || at[1] > s.HMM-s.SafeMM) {
				out = append(out, n.ID+": text anchor is outside the safe zone")
			}
			if b := n.BoxMM; b != nil &&
				(b[0] < -s.BleedMM || b[1] < -s.BleedMM || b[0]+b[2] > s.WMM+s.BleedMM || b[1]+b[3] > s.HMM+s.BleedMM) {
				out = append(out, n.ID+": box is outside the bleed box")
			}
		}
	}
	return out
}
