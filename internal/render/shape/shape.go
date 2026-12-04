// Package shape turns a paragraph of text into positioned glyph runs: it
// itemises by script and bidi level, picks a face for each run and shapes it
// with HarfBuzz. Metrics are in millimetres. No error of this package ever
// contains the input text.
package shape

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"

	"github.com/go-text/typesetting/di"
	gotext "github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"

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
	return fmt.Sprintf("shape: no face covers the text: script %s, U+%04X", e.Script, e.CodePoint)
}

// Is reports whether target is ErrNoFace.
func (e *NoFaceError) Is(target error) bool {
	return target == ErrNoFace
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
	reg     *font.Registry
	metrics map[string]faceMetrics // by face id, fixed by New
	engines sync.Pool              // of *engine
}

// faceMetrics are the measures of a face in font design units.
type faceMetrics struct {
	unitsPerEm float64
	ascent     float64 // above the baseline
	descent    float64 // below the baseline, as a positive depth
}

// engine is the shaping state one goroutine uses at a time: the HarfBuzz
// buffers and one go-text face per font, none of which is safe for concurrent
// use. Engines only cache; they never change a result.
type engine struct {
	hb    shaping.HarfbuzzShaper
	faces map[string]*gotext.Face
}

// face returns the engine's own go-text face of a registry face.
func (e *engine) face(reg *font.Registry, id string) (*gotext.Face, error) {
	if f, ok := e.faces[id]; ok {
		return f, nil
	}
	f, err := reg.Parsed(id)
	if err != nil {
		return nil, err
	}
	e.faces[id] = f
	return f, nil
}

// New returns a shaper over reg. A nil reg is an empty registry.
func New(reg *font.Registry) *Shaper {
	s := &Shaper{reg: reg, metrics: map[string]faceMetrics{}}
	for _, f := range reg.Faces() {
		parsed, err := reg.Parsed(f.ID)
		if err != nil {
			// Faces lists only what Parsed knows; a face without a font is left out.
			continue
		}
		m := faceMetrics{unitsPerEm: float64(parsed.Upem())}
		if ext, ok := parsed.FontHExtents(); ok {
			m.ascent = float64(ext.Ascender)
			m.descent = math.Max(0, -float64(ext.Descender))
		}
		s.metrics[f.ID] = m
	}
	return s
}

// toMM converts design units of a face to millimetres at a size in points.
func (m faceMetrics) toMM(units, sizePt float64) float64 {
	return units * sizePt / m.unitsPerEm * 25.4 / 72
}

// checkSize refuses a size that is not a finite number in (0, MaxSizePt].
func checkSize(sizePt float64) error {
	if math.IsNaN(sizePt) || math.IsInf(sizePt, 0) || sizePt <= 0 || sizePt > MaxSizePt {
		return fmt.Errorf("%w: the size is not in (0, %d] points", ErrInput, MaxSizePt)
	}
	return nil
}

// Shape itemises in.Text, picks for each run the first of FaceID and Fallback
// whose manifest scripts cover it, shapes it and returns the runs in visual
// order, with TrackingEm added between clusters. It fails with ErrInput, with
// font.ErrUnknownFace for an unknown face id, or with a *NoFaceError; the empty
// text gives no runs and no error.
func (s *Shaper) Shape(in Input) ([]Run, error) {
	if in.Dir != LTR && in.Dir != RTL {
		return nil, fmt.Errorf("%w: the direction is neither LTR nor RTL", ErrInput)
	}
	if err := checkSize(in.SizePt); err != nil {
		return nil, err
	}
	if math.IsNaN(in.TrackingEm) || math.IsInf(in.TrackingEm, 0) {
		return nil, fmt.Errorf("%w: the tracking is not a finite number", ErrInput)
	}
	para, err := analyse(in.Text, in.Dir)
	if err != nil {
		return nil, err
	}
	candidates, err := s.candidates(in)
	if err != nil {
		return nil, err
	}
	if len(para.items) == 0 {
		return nil, nil
	}
	chosen, err := choose(para, candidates)
	if err != nil {
		return nil, err
	}

	eng := s.engine()
	defer s.engines.Put(eng)
	lang := language.NewLanguage(in.Lang)
	runs := make([]Run, len(para.items))
	for i, it := range para.items {
		face := chosen[i]
		m := s.metrics[face.ID]
		parsed, err := eng.face(s.reg, face.ID)
		if err != nil {
			return nil, fmt.Errorf("shape: candidate face of item %d: %w", i, err)
		}
		dir := di.DirectionLTR
		if it.dir == RTL {
			dir = di.DirectionRTL
		}
		// A size of one em in design units makes HarfBuzz answer in design
		// units, exactly: the scaling to millimetres is done here in float64.
		out := eng.hb.ShapeNoExtents(shaping.Input{
			Text:      para.runes,
			RunStart:  it.start,
			RunEnd:    it.end,
			Direction: dir,
			Face:      parsed,
			Size:      fixed.I(int(m.unitsPerEm)),
			Script:    it.script,
			Language:  lang,
		})
		pub := para.public(it)
		run := Run{
			FaceID:    face.ID,
			SizePt:    in.SizePt,
			Script:    pub.Script,
			Dir:       pub.Dir,
			Start:     pub.Start,
			End:       pub.End,
			Glyphs:    make([]Glyph, len(out.Glyphs)),
			AscentMM:  m.toMM(m.ascent, in.SizePt),
			DescentMM: m.toMM(m.descent, in.SizePt),
		}
		for j, g := range out.Glyphs {
			run.Glyphs[j] = Glyph{
				ID:       uint32(g.GlyphID),
				Cluster:  para.offsets[g.TextIndex()],
				XAdvance: m.toMM(units(g.Advance), in.SizePt),
				XOffset:  m.toMM(units(g.XOffset), in.SizePt),
				YOffset:  m.toMM(units(g.YOffset), in.SizePt),
			}
		}
		runs[i] = run
	}

	track(runs, in.SizePt*in.TrackingEm*25.4/72)
	for i := range runs {
		sum := 0.0
		for _, g := range runs[i].Glyphs {
			sum += g.XAdvance
		}
		runs[i].AdvanceMM = sum
	}
	return runs, nil
}

// units converts a 26.6 fixed-point value to a float64.
func units(v fixed.Int26_6) float64 {
	return float64(v) / 64
}

// engine takes a shaping engine from the pool, or makes one.
func (s *Shaper) engine() *engine {
	if eng, ok := s.engines.Get().(*engine); ok {
		return eng
	}
	return &engine{faces: map[string]*gotext.Face{}}
}

// candidates returns the faces of in.FaceID and in.Fallback, in that order. An
// id that is not in the registry fails with font.ErrUnknownFace, whether or not
// shaping would need it. The error names the position of the id, not the id.
func (s *Shaper) candidates(in Input) ([]*font.Face, error) {
	out := make([]*font.Face, 0, 1+len(in.Fallback))
	for i, id := range slices.Concat([]string{in.FaceID}, in.Fallback) {
		face, ok := s.reg.Face(id)
		if _, measured := s.metrics[id]; !ok || !measured {
			return nil, fmt.Errorf("shape: candidate face %d: %w", i, font.ErrUnknownFace)
		}
		out = append(out, face)
	}
	return out, nil
}

// choose picks the face of every item: the first candidate whose manifest
// scripts hold the item's script, and the first candidate for an item of
// ScriptCommon. The first item, in logical order, that no candidate covers
// fails with a *NoFaceError.
func choose(para *paragraph, candidates []*font.Face) ([]*font.Face, error) {
	chosen := make([]*font.Face, len(para.items))
	var uncovered *item
	for i := range para.items {
		it := &para.items[i]
		if it.script == language.Common {
			chosen[i] = candidates[0]
			continue
		}
		code := it.script.String()
		k := slices.IndexFunc(candidates, func(f *font.Face) bool { return slices.Contains(f.Scripts, code) })
		if k < 0 {
			if uncovered == nil || it.start < uncovered.start {
				uncovered = it
			}
			continue
		}
		chosen[i] = candidates[k]
	}
	if uncovered == nil {
		return chosen, nil
	}
	// The code point named is the first one of the item that is itself of the
	// script; an item that only inherited its script names its first one.
	codePoint := para.runes[uncovered.start]
	for _, r := range para.runes[uncovered.start:uncovered.end] {
		if language.LookupScript(r) == uncovered.script {
			codePoint = r
			break
		}
	}
	return nil, &NoFaceError{Script: uncovered.script.String(), CodePoint: codePoint}
}

// track adds step to the advance of the last glyph of every cluster except the
// visually last cluster of the whole result. Clusters are never split.
func track(runs []Run, step float64) {
	if step == 0 {
		return
	}
	var last *Glyph // the last glyph of the cluster before the current one
	for i := range runs {
		glyphs := runs[i].Glyphs
		for j := range glyphs {
			if j > 0 && glyphs[j].Cluster == glyphs[j-1].Cluster {
				continue
			}
			// glyphs[j] opens a cluster, so the one before it is complete.
			if last != nil {
				last.XAdvance += step
			}
			end := j
			for end+1 < len(glyphs) && glyphs[end+1].Cluster == glyphs[j].Cluster {
				end++
			}
			last = &glyphs[end]
		}
	}
}

// Metrics returns the typographic ascent and descent of a face at sizePt, in
// millimetres, both as positive distances from the baseline. It fails with
// ErrInput for an invalid size and with font.ErrUnknownFace for an unknown id.
func (s *Shaper) Metrics(faceID string, sizePt float64) (ascentMM, descentMM float64, err error) {
	if err := checkSize(sizePt); err != nil {
		return 0, 0, err
	}
	m, ok := s.metrics[faceID]
	if !ok {
		return 0, 0, fmt.Errorf("shape: metrics: %w", font.ErrUnknownFace)
	}
	return m.toMM(m.ascent, sizePt), m.toMM(m.descent, sizePt), nil
}
