// Package layout breaks a shaped paragraph into lines, aligns them and detects
// overflow. Lengths are in millimetres; y grows downwards from the block origin.
package layout

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/go-text/typesetting/segmenter"

	"marigold/internal/render/shape"
)

// Align is the horizontal alignment of the lines of a block.
type Align string

const (
	// AlignStart aligns to the left for a left-to-right paragraph and to the
	// right for a right-to-left one. The empty Align means AlignStart.
	AlignStart Align = "start"
	// AlignCenter centres each line.
	AlignCenter Align = "center"
	// AlignEnd is the opposite side of AlignStart.
	AlignEnd Align = "end"
)

// DefaultLeading is the leading used when Options.Leading is 0.
const DefaultLeading = 1.2

// ErrOptions is returned by Lay for a nil shaper, a negative or non-finite
// width, height or leading, or an unknown alignment.
var ErrOptions = errors.New("layout: invalid options")

// Options are the box and the alignment of a block.
type Options struct {
	MaxWidthMM  float64 // 0: one line, no wrapping
	MaxHeightMM float64 // 0: unlimited
	Align       Align
	Leading     float64 // multiple of the font size, default 1.2
}

// Line is one laid-out line. Its runs carry byte offsets into the original
// text. WidthMM is the sum of the runs' advances.
type Line struct {
	Runs       []shape.Run
	WidthMM    float64
	OffsetMM   float64 // x of the line start relative to the block origin
	BaselineMM float64 // y of the baseline relative to the block origin
}

// Block is a laid-out paragraph. WidthMM is the widest line; HeightMM runs from
// the ascent of the first line to the descent of the last. Overflow is set when
// a line is wider than MaxWidthMM or the block is taller than MaxHeightMM; an
// overflowing block still holds every line.
type Block struct {
	Lines    []Line
	WidthMM  float64
	HeightMM float64
	Overflow bool
}

// span is a byte range of the text given to Lay.
type span struct{ start, end int }

// Lay cuts in.Text at mandatory breaks, wraps each paragraph greedily at UAX #14
// opportunities inside MaxWidthMM (never inside a grapheme or a shaped cluster),
// re-shapes each line with s, and positions the lines: baselines Leading × SizePt
// apart, each line offset for its alignment inside MaxWidthMM, or around the
// origin when MaxWidthMM is 0. It fails with ErrOptions, or with the errors of
// shape.Shaper.Shape.
func Lay(s *shape.Shaper, in shape.Input, o Options) (*Block, error) {
	if err := checkOptions(s, o); err != nil {
		return nil, err
	}
	if err := checkText(in.Text); err != nil {
		return nil, err
	}
	// Shaping the empty text checks the direction, the size, the tracking and
	// every face id, as Shape does, before any paragraph is looked at.
	probe := in
	probe.Text = ""
	if _, err := s.Shape(probe); err != nil {
		return nil, err
	}
	ascent, descent, err := s.Metrics(in.FaceID, in.SizePt)
	if err != nil {
		return nil, err
	}

	w := wrapper{shaper: s, in: in, maxWidth: o.MaxWidthMM}
	var lines []span
	for _, p := range paragraphs(in.Text) {
		lines, err = w.wrap(lines, p)
		if err != nil {
			return nil, err
		}
	}

	leading := o.Leading
	if leading == 0 {
		leading = DefaultLeading
	}
	pitch := leading * in.SizePt * 25.4 / 72
	block := &Block{}
	for i, l := range lines {
		runs, width, err := w.shape(l)
		if err != nil {
			return nil, err
		}
		for j := range runs {
			runs[j].Start += l.start
			runs[j].End += l.start
			for k := range runs[j].Glyphs {
				runs[j].Glyphs[k].Cluster += l.start
			}
		}
		block.Lines = append(block.Lines, Line{
			Runs:       runs,
			WidthMM:    width,
			OffsetMM:   offset(in.Dir, o, width),
			BaselineMM: ascent + float64(i)*pitch,
		})
		block.WidthMM = math.Max(block.WidthMM, width)
		if o.MaxWidthMM > 0 && width > o.MaxWidthMM {
			block.Overflow = true
		}
	}
	if n := len(block.Lines); n > 0 {
		block.HeightMM = ascent + descent + float64(n-1)*pitch
	}
	if o.MaxHeightMM > 0 && block.HeightMM > o.MaxHeightMM {
		block.Overflow = true
	}
	return block, nil
}

// checkOptions refuses a nil shaper, a negative or non-finite number and an
// unknown alignment.
func checkOptions(s *shape.Shaper, o Options) error {
	if s == nil {
		return fmt.Errorf("%w: no shaper", ErrOptions)
	}
	for _, v := range []float64{o.MaxWidthMM, o.MaxHeightMM, o.Leading} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("%w: a width, height or leading is negative or not finite", ErrOptions)
		}
	}
	switch o.Align {
	case "", AlignStart, AlignCenter, AlignEnd:
		return nil
	}
	return fmt.Errorf("%w: the alignment is not start, center or end", ErrOptions)
}

// breakLen returns the byte length of the mandatory break at the start of s:
// CR LF, LF, CR, U+000B, U+000C, U+0085, U+2028 or U+2029. It is 0 when s does
// not start with one.
func breakLen(s string) int {
	r, size := utf8.DecodeRuneInString(s)
	switch r {
	case '\r':
		if len(s) > 1 && s[1] == '\n' {
			return 2
		}
		return 1
	case '\n', '\v', '\f', 0x85, 0x2028, 0x2029:
		return size
	}
	return 0
}

// checkText refuses what Shape refuses in a text, except the mandatory break
// characters. The error never holds any part of the text.
func checkText(text string) error {
	if len(text) > shape.MaxTextBytes {
		return fmt.Errorf("layout: the text is longer than %d bytes: %w", shape.MaxTextBytes, shape.ErrInput)
	}
	if !utf8.ValidString(text) {
		return fmt.Errorf("layout: the text is not valid UTF-8: %w", shape.ErrInput)
	}
	for i, r := range text {
		if unicode.Is(unicode.Cc, r) && breakLen(text[i:]) == 0 {
			return fmt.Errorf("layout: the text holds a control character: %w", shape.ErrInput)
		}
	}
	return nil
}

// paragraphs cuts the text at its mandatory breaks. The break characters belong
// to no paragraph, and a break at the very end of the text opens none.
func paragraphs(text string) []span {
	var out []span
	start := 0
	for i := 0; i < len(text); {
		if n := breakLen(text[i:]); n > 0 {
			out = append(out, span{start, i})
			i += n
			start = i
			continue
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		i += size
	}
	if start < len(text) {
		out = append(out, span{start, len(text)})
	}
	return out
}

// trim returns end moved back over the spaces that end text[start:end]: the
// code points of category Zs, except the no-break spaces U+00A0, U+2007 and
// U+202F.
func trim(text string, start, end int) int {
	for end > start {
		r, size := utf8.DecodeLastRuneInString(text[start:end])
		if !unicode.Is(unicode.Zs, r) || r == 0xA0 || r == 0x2007 || r == 0x202F {
			break
		}
		end -= size
	}
	return end
}

// offset is the x of the left edge of a line of the given width.
func offset(dir shape.Direction, o Options, width float64) float64 {
	left := o.Align == "" || o.Align == AlignStart
	if dir == shape.RTL && o.Align != AlignCenter {
		left = !left
	}
	switch {
	case left:
		return 0
	case o.Align == AlignCenter && o.MaxWidthMM > 0:
		return (o.MaxWidthMM - width) / 2
	case o.Align == AlignCenter:
		return -width / 2
	case o.MaxWidthMM > 0:
		return o.MaxWidthMM - width
	}
	return -width
}

// wrapper breaks paragraphs of one input into lines.
type wrapper struct {
	shaper   *shape.Shaper
	in       shape.Input
	maxWidth float64
}

// shape shapes a range of the text on its own and returns its runs, with
// offsets relative to the range, and the sum of their advances.
func (w *wrapper) shape(l span) ([]shape.Run, float64, error) {
	in := w.in
	in.Text = w.in.Text[l.start:l.end]
	runs, err := w.shaper.Shape(in)
	if err != nil {
		return nil, 0, err
	}
	width := 0.0
	for _, r := range runs {
		width += r.AdvanceMM
	}
	return runs, width, nil
}

// fits reports whether a range of the text, shaped on its own, is no wider
// than the box.
func (w *wrapper) fits(l span) (bool, error) {
	_, width, err := w.shape(l)
	return width <= w.maxWidth, err
}

// wrap appends the lines of the paragraph p to lines. Without a width the
// paragraph is one line. With one, each line ends at the last break opportunity
// that still fits; a word wider than the box is split between clusters; and a
// cluster wider than the box stands alone on its line. Lines lose the spaces
// that end them.
func (w *wrapper) wrap(lines []span, p span) ([]span, error) {
	text := w.in.Text
	if w.maxWidth == 0 || p.start == p.end {
		return append(lines, span{p.start, trim(text, p.start, p.end)}), nil
	}
	opportunities, graphemes, err := segments(text[p.start:p.end], p.start)
	if err != nil {
		return nil, err
	}
	var clusters []int // the cluster starts of p, found when a word must be split

	for pos := p.start; pos < p.end; {
		for opportunities[0] <= pos {
			opportunities = opportunities[1:]
		}
		end := -1
		for _, e := range opportunities {
			ok, err := w.fits(span{pos, trim(text, pos, e)})
			if err != nil {
				return nil, err
			}
			if !ok {
				break
			}
			end = e
		}
		if end < 0 {
			if clusters == nil {
				if clusters, err = w.clusterStarts(p, graphemes); err != nil {
					return nil, err
				}
			}
			// The line holds at least one cluster, however wide: it ends at the
			// first cluster start, or at the opportunity when there is none.
			smallest := opportunities[0]
			for _, c := range clusters {
				if c <= pos {
					continue
				}
				if c >= opportunities[0] {
					break
				}
				smallest = min(smallest, c)
				ok, err := w.fits(span{pos, c})
				if err != nil {
					return nil, err
				}
				if !ok {
					break
				}
				end = c
			}
			if end < 0 {
				end = smallest
			}
		}
		lines = append(lines, span{pos, trim(text, pos, end)})
		pos = end
	}
	return lines, nil
}

// segments returns, as ascending byte offsets shifted by base, the line break
// opportunities of a paragraph (UAX #14: the end of every segment, the end of
// the paragraph included) and the starts of its extended grapheme clusters
// (UAX #29).
func segments(paragraph string, base int) (opportunities, graphemes []int, err error) {
	var seg segmenter.Segmenter
	if err := seg.InitWithString(paragraph); err != nil {
		return nil, nil, fmt.Errorf("layout: the text is not valid UTF-8: %w", shape.ErrInput)
	}
	for it := seg.LineIterator(); it.Next(); {
		l := it.Line()
		if e := l.OffsetInBytes + l.LengthInBytes; e > 0 && e <= len(paragraph) {
			opportunities = append(opportunities, base+e)
		}
	}
	if n := len(opportunities); n == 0 || opportunities[n-1] != base+len(paragraph) {
		opportunities = append(opportunities, base+len(paragraph))
	}
	for it := seg.GraphemeIterator(); it.Next(); {
		graphemes = append(graphemes, base+it.Grapheme().OffsetInBytes)
	}
	return opportunities, graphemes, nil
}

// clusterStarts returns, in ascending order, the offsets of the paragraph p
// that start both an extended grapheme cluster and a cluster of the shaping of
// the whole paragraph: the only places where a word may be split.
func (w *wrapper) clusterStarts(p span, graphemes []int) ([]int, error) {
	runs, _, err := w.shape(p)
	if err != nil {
		return nil, err
	}
	shaped := map[int]bool{}
	for _, r := range runs {
		for _, g := range r.Glyphs {
			shaped[p.start+g.Cluster] = true
		}
	}
	out := []int{}
	for _, g := range graphemes {
		if shaped[g] {
			out = append(out, g)
		}
	}
	slices.Sort(out)
	return out, nil
}
