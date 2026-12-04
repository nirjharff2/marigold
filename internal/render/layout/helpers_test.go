package layout_test

import (
	"cmp"
	"math"
	"slices"
	"testing"

	"marigold/internal/render/font"
	"marigold/internal/render/layout"
	"marigold/internal/render/shape"
	"marigold/packs"
)

// The embedded faces.
const (
	tiro            = "tiro-bangla-regular"
	cormorant       = "cormorant-garamond-regular"
	cormorantItalic = "cormorant-garamond-italic"
)

// Test wording, by code point.
const (
	ka     = "ক" // BENGALI LETTER KA
	virama = "্" // BENGALI SIGN VIRAMA
	ssa    = "ষ" // BENGALI LETTER SSA
	ikar   = "ি" // BENGALI VOWEL SIGN I
	aakar  = "া" // BENGALI VOWEL SIGN AA

	conjunct = ka + virama + ssa // 9 bytes, one cluster
	kaI      = ka + ikar         // 6 bytes, one cluster

	devanagari = "काका"
	hebrew     = "אבג"

	mmPerPt = 25.4 / 72
)

// registry loads the embedded fonts and fails the test on error.
func registry(t testing.TB) *font.Registry {
	t.Helper()
	reg, err := font.Load(packs.Fonts())
	if err != nil {
		t.Fatalf("font.Load(packs.Fonts()): %v", err)
	}
	if reg == nil {
		t.Fatal("font.Load(packs.Fonts()) returned a nil registry and a nil error")
	}
	return reg
}

func shaper(t testing.TB) *shape.Shaper {
	t.Helper()
	s := shape.New(registry(t))
	if s == nil {
		t.Fatal("shape.New returned nil")
	}
	return s
}

// latin is a left-to-right input in the Cormorant face.
func latin(text string, sizePt float64) shape.Input {
	return shape.Input{Text: text, FaceID: cormorant, SizePt: sizePt, Lang: "en", Dir: shape.LTR}
}

// bangla is a left-to-right input in the Tiro Bangla face.
func bangla(text string, sizePt float64) shape.Input {
	return shape.Input{Text: text, FaceID: tiro, SizePt: sizePt, Lang: "bn", Dir: shape.LTR}
}

// near reports whether a and b agree within 1e-9, relative for large values.
func near(a, b float64) bool {
	scale := math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
	return math.Abs(a-b) <= 1e-9*scale
}

// lay calls layout.Lay, fails the test on error and checks the geometry and
// the runs of the block against the specification.
func lay(t testing.TB, s *shape.Shaper, in shape.Input, o layout.Options) *layout.Block {
	t.Helper()
	b, err := layout.Lay(s, in, o)
	if err != nil {
		t.Fatalf("Lay(%+q, %+v): %v", in.Text, o, err)
	}
	if b == nil {
		t.Fatalf("Lay(%+q, %+v) returned a nil block and a nil error", in.Text, o)
	}
	checkBlock(t, s, in, o, b)
	return b
}

// measure is the width of text on one line.
func measure(t testing.TB, s *shape.Shaper, in shape.Input) float64 {
	t.Helper()
	b := lay(t, s, in, layout.Options{})
	if len(b.Lines) != 1 {
		t.Fatalf("measuring %+q: %d lines, want 1", in.Text, len(b.Lines))
	}
	if !(b.Lines[0].WidthMM > 0) {
		t.Fatalf("measuring %+q: width %v, want > 0", in.Text, b.Lines[0].WidthMM)
	}
	return b.Lines[0].WidthMM
}

// lineRange is the byte range the runs of a line span in the original text.
func lineRange(l layout.Line) (start, end int) {
	if len(l.Runs) == 0 {
		return -1, -1
	}
	start, end = l.Runs[0].Start, l.Runs[0].End
	for _, r := range l.Runs[1:] {
		start = min(start, r.Start)
		end = max(end, r.End)
	}
	return start, end
}

// checkBlock asserts what B43 and B45 to B48 state for every block: run
// offsets are those of the original text, widths add up, baselines are one
// pitch apart, each line is offset for its alignment, the height runs from the
// first ascent to the last descent, and Overflow says what the numbers say.
func checkBlock(t testing.TB, s *shape.Shaper, in shape.Input, o layout.Options, b *layout.Block) {
	t.Helper()
	asc, desc, err := s.Metrics(in.FaceID, in.SizePt)
	if err != nil {
		t.Fatalf("Metrics(%q, %v): %v", in.FaceID, in.SizePt, err)
	}
	leading := o.Leading
	if leading == 0 {
		leading = layout.DefaultLeading
	}
	pitch := leading * in.SizePt * mmPerPt

	widest := 0.0
	tooWide := false
	for i, l := range b.Lines {
		sum := 0.0
		for j, r := range l.Runs {
			sum += r.AdvanceMM
			if r.Start < 0 || r.End > len(in.Text) || r.Start >= r.End {
				t.Errorf("line %d run %d: range [%d,%d) in a text of %d bytes", i, j, r.Start, r.End, len(in.Text))
			}
			for k, g := range r.Glyphs {
				if g.Cluster < r.Start || g.Cluster >= r.End {
					t.Errorf("line %d run %d glyph %d: cluster %d outside [%d,%d)", i, j, k, g.Cluster, r.Start, r.End)
				}
			}
		}
		if !near(l.WidthMM, sum) {
			t.Errorf("line %d: WidthMM = %v, the run advances add up to %v", i, l.WidthMM, sum)
		}
		if want := asc + float64(i)*pitch; !near(l.BaselineMM, want) {
			t.Errorf("line %d: BaselineMM = %v, want %v", i, l.BaselineMM, want)
		}
		if want := wantOffset(in.Dir, o, l.WidthMM); !near(l.OffsetMM, want) {
			t.Errorf("line %d: OffsetMM = %v, want %v (align %q, width %v, box %v)", i, l.OffsetMM, want, o.Align, l.WidthMM, o.MaxWidthMM)
		}
		widest = math.Max(widest, l.WidthMM)
		if o.MaxWidthMM > 0 && l.WidthMM > o.MaxWidthMM {
			tooWide = true
		}
	}
	if !near(b.WidthMM, widest) {
		t.Errorf("Block.WidthMM = %v, the widest line is %v", b.WidthMM, widest)
	}
	wantHeight := 0.0
	if n := len(b.Lines); n > 0 {
		wantHeight = asc + desc + float64(n-1)*pitch
	}
	if !near(b.HeightMM, wantHeight) {
		t.Errorf("Block.HeightMM = %v, want %v for %d lines", b.HeightMM, wantHeight, len(b.Lines))
	}
	tooTall := o.MaxHeightMM > 0 && b.HeightMM > o.MaxHeightMM
	if b.Overflow != (tooWide || tooTall) {
		t.Errorf("Overflow = %v, want %v (too wide %v, too tall %v)", b.Overflow, tooWide || tooTall, tooWide, tooTall)
	}
}

// wantOffset is the table of B47.
func wantOffset(dir shape.Direction, o layout.Options, w float64) float64 {
	left := 0.0
	center, right := -w/2, -w
	if o.MaxWidthMM > 0 {
		center, right = (o.MaxWidthMM-w)/2, o.MaxWidthMM-w
	}
	start, end := left, right
	if dir == shape.RTL {
		start, end = right, left
	}
	switch o.Align {
	case layout.AlignCenter:
		return center
	case layout.AlignEnd:
		return end
	default:
		return start
	}
}

// checkCoverage asserts that the byte ranges of the lines' runs are disjoint,
// ascending from line to line, and cover every byte of text except those for
// which skip is true.
func checkCoverage(t testing.TB, text string, b *layout.Block, skip func(c byte) bool) {
	t.Helper()
	pos := 0
	gap := func(from, to int) {
		for i := from; i < to; i++ {
			if skip == nil || !skip(text[i]) {
				t.Errorf("byte %d (%+q) of the text is in no line", i, text[i:i+1])
			}
		}
	}
	for i, l := range b.Lines {
		runs := slices.Clone(l.Runs)
		slices.SortFunc(runs, func(a, b shape.Run) int { return cmp.Compare(a.Start, b.Start) })
		for _, r := range runs {
			if r.Start < pos {
				t.Fatalf("line %d: the run [%d,%d) overlaps or precedes byte %d", i, r.Start, r.End, pos)
			}
			gap(pos, r.Start)
			pos = r.End
		}
	}
	gap(pos, len(text))
}

// clusterSet is the set of Glyph.Cluster values of the runs.
func clusterSet(runs []shape.Run) map[int]bool {
	set := map[int]bool{}
	for _, r := range runs {
		for _, g := range r.Glyphs {
			set[g.Cluster] = true
		}
	}
	return set
}

// clusterCount is the number of clusters of the runs: the groups of adjacent
// glyphs sharing one Cluster value.
func clusterCount(runs []shape.Run) int {
	n := 0
	for _, r := range runs {
		for i, g := range r.Glyphs {
			if i == 0 || g.Cluster != r.Glyphs[i-1].Cluster {
				n++
			}
		}
	}
	return n
}
