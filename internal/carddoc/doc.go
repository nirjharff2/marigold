// Package carddoc is the card document of sheet 11: a layered vector scene
// graph in millimetres with CMYK and spot swatches and one layer per printing
// plate. A document holds no name, date or venue: only fact:<key> references
// and one hash. The package is pure: it imports the standard library only and
// reads no clock, no environment and no randomness.
package carddoc

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// MaxDocBytes is the largest input Decode accepts: 1 MiB.
const MaxDocBytes = 1 << 20

var (
	// ErrDecode reports an input that is not exactly one JSON object of the
	// shape of Doc: malformed JSON, an unknown or duplicate member, invalid
	// UTF-8, a wrong type or a wrong array length.
	ErrDecode = errors.New("carddoc: document does not decode")
	// ErrTooLarge reports an input longer than MaxDocBytes.
	ErrTooLarge = errors.New("carddoc: document is too large")
	// ErrEncode reports a document that has no JSON form: a NaN or infinite
	// number, or a string that is not valid UTF-8.
	ErrEncode = errors.New("carddoc: document cannot be encoded")
	// ErrNilDoc reports a nil *Doc given to Validate or Encode.
	ErrNilDoc = errors.New("carddoc: nil document")
)

// Doc is a card: a layered vector scene graph in millimetres. The origin is the
// top-left corner of the trim box and y grows downwards. It holds no fact
// value: only fact:<key> references and FactsSHA256.
type Doc struct {
	ID          string               `json:"id"`
	Version     int                  `json:"version"`
	Size        Size                 `json:"size"`
	Locale      Locale               `json:"locale"`
	Swatches    map[string]Swatch    `json:"swatches"`
	Styles      map[string]TextStyle `json:"styles,omitzero"`
	Copy        map[string]CopyBlock `json:"copy,omitzero"`
	FactsSHA256 string               `json:"facts_sha256,omitzero"`
	Layers      []Layer              `json:"layers"`
}

// Size is the trim size of the card, the bleed beyond it and the safe margin
// inside it, in millimetres.
type Size struct {
	WMM     float64 `json:"w_mm"`
	HMM     float64 `json:"h_mm"`
	BleedMM float64 `json:"bleed_mm"`
	SafeMM  float64 `json:"safe_mm"`
}

// Locale is the language, script and direction of the card.
type Locale struct {
	Lang   string `json:"lang"`   // BCP 47 primary tag: bn, hi, ur, en
	Script string `json:"script"` // ISO 15924: Beng, Deva, Arab, Latn
	Dir    string `json:"dir"`    // ltr | rtl
}

// Swatch is a colour: exactly one of CMYK and Spot. Preview is a derived screen
// colour written #RRGGBB and never the source of truth.
type Swatch struct {
	CMYK    *[4]float64 `json:"cmyk,omitzero"` // percentages 0..100
	Spot    string      `json:"spot,omitzero"` // a named spot colour such as GoldFoil
	Preview string      `json:"preview,omitzero"`
}

// Plate is the printing plate of a layer.
type Plate string

// The three plates a layer can print on.
const (
	PlateProcess Plate = "process"
	PlateFoil    Plate = "foil"
	PlateEmboss  Plate = "emboss"
)

// Layer is an ordered group of nodes printed on one plate. Its id shares one
// namespace with the node ids of the document.
type Layer struct {
	ID    string `json:"id"`
	Plate Plate  `json:"plate"`
	Name  string `json:"name"`
	Nodes []Node `json:"nodes"`
}

// NodeType is the kind of a node.
type NodeType string

// The four kinds of node.
const (
	NodeText  NodeType = "text"
	NodeAsset NodeType = "asset"
	NodeShape NodeType = "shape"
	NodeImage NodeType = "image"
)

// Node is one element of a layer. A text node has exactly one of Bind and Copy.
// No member can hold literal text.
type Node struct {
	ID        string      `json:"id"`
	Type      NodeType    `json:"type"`
	Bind      string      `json:"bind,omitzero"`  // "fact:<key>": text nodes only
	Copy      string      `json:"copy,omitzero"`  // "copy.<id>": text nodes only
	Ref       string      `json:"ref,omitzero"`   // "asset:<id>": asset and image nodes
	Style     string      `json:"style,omitzero"` // a key of Doc.Styles
	StyleOver *TextStyle  `json:"style_over,omitzero"`
	AtMM      *[2]float64 `json:"at_mm,omitzero"`
	BoxMM     *[4]float64 `json:"box_mm,omitzero"` // x, y, w, h
	Fill      string      `json:"fill,omitzero"`   // a key of Doc.Swatches
	Stroke    string      `json:"stroke,omitzero"`
	StrokeMM  float64     `json:"stroke_mm,omitzero"`
	Path      string      `json:"path,omitzero"` // shape nodes: SVG path data in millimetres
	RotateDeg float64     `json:"rotate_deg,omitzero"`
	Opacity   *float64    `json:"opacity,omitzero"`
}

// TextStyle is a named text style or, in Node.StyleOver, a partial override. A
// zero member is unset.
type TextStyle struct {
	Font       string  `json:"font,omitzero"` // a face id of the font registry
	SizePt     float64 `json:"size_pt,omitzero"`
	Align      string  `json:"align,omitzero"` // start | center | end
	Leading    float64 `json:"leading,omitzero"`
	TrackingEm float64 `json:"tracking_em,omitzero"`
	Fill       string  `json:"fill,omitzero"`
}

// CopyBlock is wording a text node can show. Its key in Doc.Copy is the <id> of
// the reference copy.<id>. A text node may reference it only when Approved.
type CopyBlock struct {
	Text     string `json:"text"` // wording; may contain {{fact.<key>}} slots
	Lang     string `json:"lang,omitzero"`
	Approved bool   `json:"approved"`
}

// Decode parses one CardDoc and validates it. It is strict: an input longer
// than MaxDocBytes is ErrTooLarge; malformed JSON, an unknown member, a
// duplicate member, invalid UTF-8 or a wrong type is ErrDecode; a well-formed
// but invalid document is a *ValidationError. The document is nil on every
// error. Decode never panics.
func Decode(data []byte) (*Doc, error) {
	if len(data) > MaxDocBytes {
		return nil, ErrTooLarge
	}
	// A top-level null would decode into the zero document: only an object is
	// a card.
	start := 0
	for start < len(data) && isJSONSpace(data[start]) {
		start++
	}
	if start == len(data) || data[start] != '{' {
		return nil, fmt.Errorf("%w: not a JSON object at byte %d", ErrDecode, start)
	}
	d := new(Doc)
	if err := json.Unmarshal(data, d, json.RejectUnknownMembers(true)); err != nil {
		return nil, decodeError(err)
	}
	if err := Validate(d); err != nil {
		return nil, err
	}
	return d, nil
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// decodeError turns a decoder error into ErrDecode with the byte offset only:
// the decoder's own text quotes member names and values of the input.
func decodeError(err error) error {
	if sem, ok := errors.AsType[*json.SemanticError](err); ok {
		return fmt.Errorf("%w: wrong shape at byte %d", ErrDecode, sem.ByteOffset)
	}
	if syn, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
		return fmt.Errorf("%w: malformed JSON at byte %d", ErrDecode, syn.ByteOffset)
	}
	return ErrDecode
}

// Encode returns the canonical JSON of the document: compact, members in
// declaration order, map keys ascending, no trailing newline. Equal documents
// give identical bytes whatever the map insertion order. It does not validate.
// It fails with ErrEncode for a non-finite number or invalid UTF-8 and with
// ErrNilDoc for a nil receiver.
func (d *Doc) Encode() ([]byte, error) {
	if d == nil {
		return nil, ErrNilDoc
	}
	out, err := json.Marshal(d, json.Deterministic(true))
	if err != nil {
		// The encoder's text may quote a string of the document: it is dropped.
		return nil, ErrEncode
	}
	return out, nil
}

// Clone returns a deep copy that shares no mutable memory with the receiver:
// maps, slices and the values behind pointers are copied. A nil map stays nil.
// Clone of a nil receiver is nil.
func (d *Doc) Clone() *Doc {
	if d == nil {
		return nil
	}
	c := *d
	c.Swatches = maps.Clone(d.Swatches)
	for key, sw := range c.Swatches {
		sw.CMYK = clonePtr(sw.CMYK)
		c.Swatches[key] = sw
	}
	c.Styles = maps.Clone(d.Styles)
	c.Copy = maps.Clone(d.Copy)
	c.Layers = slices.Clone(d.Layers)
	for i := range c.Layers {
		nodes := slices.Clone(c.Layers[i].Nodes)
		for j := range nodes {
			n := &nodes[j]
			n.StyleOver = clonePtr(n.StyleOver)
			n.AtMM = clonePtr(n.AtMM)
			n.BoxMM = clonePtr(n.BoxMM)
			n.Opacity = clonePtr(n.Opacity)
		}
		c.Layers[i].Nodes = nodes
	}
	return &c
}

// clonePtr returns a pointer to a copy of *p, or nil for a nil p. It is used
// for values without inner pointers only.
func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Equal reports whether both documents are nil, or both are non-nil, both
// encode, and their Encode outputs are byte-identical. This is the equality of
// documents; reflect.DeepEqual is not.
func (d *Doc) Equal(o *Doc) bool {
	if d == nil || o == nil {
		return d == nil && o == nil
	}
	a, err := d.Encode()
	if err != nil {
		return false
	}
	b, err := o.Encode()
	if err != nil {
		return false
	}
	return bytes.Equal(a, b)
}

// Node returns pointers into the document to the first node, in document
// order, whose id is id, and to its layer. It returns nil, nil, false when
// there is none, when id is empty and when the receiver is nil. A layer id is
// not a node id.
func (d *Doc) Node(id string) (*Layer, *Node, bool) {
	if d == nil || id == "" {
		return nil, nil, false
	}
	for i := range d.Layers {
		l := &d.Layers[i]
		for j := range l.Nodes {
			if l.Nodes[j].ID == id {
				return l, &l.Nodes[j], true
			}
		}
	}
	return nil, nil, false
}

// Slots returns the fact keys of the well-formed {{fact.<key>}} slots of Text
// in order of appearance, one entry per occurrence. Malformed slots are
// skipped; Validate reports them as copy.slot.
func (c CopyBlock) Slots() []FactKey {
	keys, _ := scanSlots(c.Text)
	return keys
}

// The delimiters of a slot and the prefix of its body.
const (
	slotOpen   = "{{"
	slotClose  = "}}"
	slotPrefix = "fact."
)

// scanSlots reads text from left to right. Each "{{" opens an occurrence that
// runs to the next "}}"; without one it is malformed and scanning stops. The
// occurrence is a slot when its body is slotPrefix and a well-formed key, and
// malformed otherwise.
func scanSlots(text string) (keys []FactKey, malformed bool) {
	for {
		open := strings.Index(text, slotOpen)
		if open < 0 {
			return keys, malformed
		}
		text = text[open+len(slotOpen):]
		end := strings.Index(text, slotClose)
		if end < 0 {
			return keys, true
		}
		key, ok := strings.CutPrefix(text[:end], slotPrefix)
		if ok && validFactKey(key) {
			keys = append(keys, FactKey(key))
		} else {
			malformed = true
		}
		text = text[end+len(slotClose):]
	}
}
