// Package layout breaks a shaped paragraph into lines, aligns them and detects
// overflow. Lengths are in millimetres; y grows downwards from the block origin.
package layout

import (
	"errors"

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

// Lay cuts in.Text at mandatory breaks, wraps each paragraph greedily at UAX #14
// opportunities inside MaxWidthMM (never inside a grapheme or a shaped cluster),
// re-shapes each line with s, and positions the lines: baselines Leading × SizePt
// apart, each line offset for its alignment inside MaxWidthMM, or around the
// origin when MaxWidthMM is 0. It fails with ErrOptions, or with the errors of
// shape.Shaper.Shape.
func Lay(s *shape.Shaper, in shape.Input, o Options) (*Block, error) {
	panic("harness:stub phase-06")
}
