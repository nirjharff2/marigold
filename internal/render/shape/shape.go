// Package shape turns a paragraph of text into positioned glyph runs: it
// itemises by script and bidi level, picks a face for each run and shapes it
// with HarfBuzz. Metrics are in millimetres. No error of this package ever
// contains the input text.
package shape

import (
	"errors"

	"marigold/internal/render/font"
)

// Direction is a text direction.
type Direction int

const (
	// LTR is left to right.
	LTR Direction = iota
	// RTL is right to left.
	RTL
)

// MaxTextBytes is the longest Input.Text that Shape and Itemize accept: 64 KiB.
const MaxTextBytes = 64 << 10

// MaxSizePt is the largest Input.SizePt.
const MaxSizePt = 2000

var (
	// ErrNoFace is matched by the *NoFaceError that Shape returns when no
	// candidate face covers the script of a run.
	ErrNoFace = errors.New("shape: no face covers the text")
	// ErrInput is returned for an invalid direction, size or tracking, a text
	// longer than MaxTextBytes, invalid UTF-8, or a control character or line
	// separator in the text.
	ErrInput = errors.New("shape: invalid input")
)

// NoFaceError is the error of a run that no candidate face covers.
// errors.Is(err, ErrNoFace) is true for it.
type NoFaceError struct {
	Script    string // ISO 15924 code of the uncovered run
	CodePoint rune   // the first code point of that script in the run
}

// Error returns exactly "shape: no face covers the text: script <Script>,
// U+<XXXX>", the code point in upper-case hexadecimal of at least four digits.
func (e *NoFaceError) Error() string {
	panic("harness:stub phase-06")
}

// Is reports whether target is ErrNoFace.
func (e *NoFaceError) Is(target error) bool {
	panic("harness:stub phase-06")
}

// Glyph is one positioned glyph. Offsets follow the font's convention: positive
// XOffset is rightwards and positive YOffset is upwards.
type Glyph struct {
	ID       uint32
	Cluster  int     // byte offset of the cluster in the paragraph text
	XAdvance float64 // millimetres
	YAdvance float64
	XOffset  float64
	YOffset  float64
}

// Run is a stretch of one script, one direction and one face, with its glyphs
// in visual order, left to right. AdvanceMM is the sum of the glyphs' XAdvance;
// AscentMM and DescentMM are positive distances from the baseline.
type Run struct {
	FaceID    string
	SizePt    float64
	Script    string
	Dir       Direction
	Start     int // byte range of the run in the paragraph text
	End       int
	Glyphs    []Glyph
	AdvanceMM float64
	AscentMM  float64
	DescentMM float64
}

// Input is one paragraph to shape.
type Input struct {
	Text       string
	FaceID     string
	Fallback   []string // further face ids, tried in order for scripts the first face lacks
	SizePt     float64
	Lang       string
	Dir        Direction // paragraph direction
	TrackingEm float64
}

// Shaper shapes paragraphs against one font registry. It is safe for concurrent
// use and deterministic: equal inputs give equal runs.
type Shaper struct {
	_ struct{}
}

// New returns a shaper over reg. A nil reg is an empty registry.
func New(reg *font.Registry) *Shaper {
	panic("harness:stub phase-06")
}

// Shape itemises in.Text, picks for each run the first of FaceID and Fallback
// whose manifest scripts cover it, shapes it and returns the runs in visual
// order, with TrackingEm added between clusters. It fails with ErrInput, with
// font.ErrUnknownFace for an unknown face id, or with a *NoFaceError; the empty
// text gives no runs and no error.
func (s *Shaper) Shape(in Input) ([]Run, error) {
	panic("harness:stub phase-06")
}

// Metrics returns the typographic ascent and descent of a face at sizePt, in
// millimetres, both as positive distances from the baseline. It fails with
// ErrInput for an invalid size and with font.ErrUnknownFace for an unknown id.
func (s *Shaper) Metrics(faceID string, sizePt float64) (ascentMM, descentMM float64, err error) {
	panic("harness:stub phase-06")
}
