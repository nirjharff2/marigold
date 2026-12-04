package layout_test

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"
	"unicode/utf8"

	"marigold/internal/render/font"
	"marigold/internal/render/layout"
	"marigold/internal/render/shape"
)

// AC-06-9: Lay wraps at word boundaries so that no line exceeds MaxWidthMM.
func TestLay(t *testing.T) {
	s := shaper(t)
	const text = "one two three four five six"
	wordStarts := []int{0, 4, 8, 14, 19, 24}

	unwrapped := lay(t, s, latin(text, 12), layout.Options{})
	if len(unwrapped.Lines) != 1 {
		t.Fatalf("without a width: %d lines, want 1", len(unwrapped.Lines))
	}

	// The box holds "one two three" and a tenth of "four": the fourth word
	// cannot join the first line.
	head := measure(t, s, latin("one two three", 12))
	box := head + measure(t, s, latin("four", 12))/10
	if !(box < unwrapped.WidthMM) {
		t.Fatalf("fixture: the box %v is not narrower than the text %v", box, unwrapped.WidthMM)
	}

	o := layout.Options{MaxWidthMM: box}
	b := lay(t, s, latin(text, 12), o)
	if len(b.Lines) < 2 {
		t.Fatalf("%d lines, want more than one", len(b.Lines))
	}
	if b.Overflow {
		t.Error("Overflow is set though every word fits the box")
	}
	if b.WidthMM > box {
		t.Errorf("Block.WidthMM = %v exceeds the box %v", b.WidthMM, box)
	}
	for i, l := range b.Lines {
		if l.WidthMM > box {
			t.Errorf("line %d: WidthMM = %v exceeds the box %v", i, l.WidthMM, box)
		}
		if len(l.Runs) == 0 {
			t.Errorf("line %d has no runs", i)
			continue
		}
		start, end := lineRange(l)
		if !slices.Contains(wordStarts, start) {
			t.Errorf("line %d starts at byte %d, which is not the start of a word", i, start)
		}
		if text[end-1] == ' ' {
			t.Errorf("line %d ends at byte %d with a trailing space", i, end)
		}
		for _, r := range l.Runs {
			for _, g := range r.Glyphs {
				if g.Cluster == end-1 && text[g.Cluster] == ' ' {
					t.Errorf("line %d: its last cluster is a space", i)
				}
			}
		}
	}
	// Greedy: the first line takes exactly the three words that fit.
	if start, end := lineRange(b.Lines[0]); start != 0 || end != 13 {
		t.Errorf("first line spans [%d,%d), want [0,13)", start, end)
	}
	if start, _ := lineRange(b.Lines[1]); start != 14 {
		t.Errorf("second line starts at byte %d, want 14", start)
	}
	checkCoverage(t, text, b, func(c byte) bool { return c == ' ' })

	// B44: a box at least as wide as the paragraph gives the unwrapped line.
	for _, wide := range []float64{unwrapped.WidthMM, unwrapped.WidthMM * 3} {
		got := lay(t, s, latin(text, 12), layout.Options{MaxWidthMM: wide})
		if !reflect.DeepEqual(got.Lines, unwrapped.Lines) {
			t.Errorf("a box of %v mm does not give the single unwrapped line", wide)
		}
		if got.Overflow {
			t.Errorf("a box of %v mm overflows", wide)
		}
	}
}

// AC-06-9: Lay never splits a conjunct, nor a consonant from its vowel sign.
func TestLayConjunct(t *testing.T) {
	s := shaper(t)
	const groupBytes = 15 // KA VIRAMA SSA (9 bytes), then KA I-KAR (6 bytes)
	group := conjunct + kaI
	text := strings.Repeat(group, 6)
	allowed := func(offset int) bool { return offset%groupBytes == 0 || offset%groupBytes == 9 }

	whole, err := s.Shape(bangla(text, 12))
	if err != nil {
		t.Fatalf("Shape: %v", err)
	}
	shaped := clusterSet(whole)

	box := 1.5 * measure(t, s, bangla(group, 12))
	b := lay(t, s, bangla(text, 12), layout.Options{MaxWidthMM: box})
	if len(b.Lines) < 2 {
		t.Fatalf("%d lines, want more than one", len(b.Lines))
	}
	if b.Overflow {
		t.Error("Overflow is set though every cluster fits the box")
	}
	for i, l := range b.Lines {
		if len(l.Runs) == 0 {
			t.Errorf("line %d has no runs", i)
			continue
		}
		if l.WidthMM > box {
			t.Errorf("line %d: WidthMM = %v exceeds the box %v", i, l.WidthMM, box)
		}
		for j, r := range l.Runs {
			if !allowed(r.Start) {
				t.Errorf("line %d run %d starts at byte %d, inside a conjunct or before a vowel sign", i, j, r.Start)
			}
			if !allowed(r.End) {
				t.Errorf("line %d run %d ends at byte %d, inside a conjunct or before a vowel sign", i, j, r.End)
			}
			if !shaped[r.Start] {
				t.Errorf("line %d run %d starts at byte %d, which is no cluster of the unwrapped shaping", i, j, r.Start)
			}
		}
	}
	checkCoverage(t, text, b, nil)
}

// AC-06-9: Overflow is set when a single unbreakable cluster is wider than the
// box, and when the lines exceed MaxHeightMM.
func TestLayOverflow(t *testing.T) {
	s := shaper(t)

	t.Run("a cluster wider than the box", func(t *testing.T) {
		in := latin("M", 72)
		wide := measure(t, s, in)
		box := wide / 10
		b := lay(t, s, in, layout.Options{MaxWidthMM: box})
		if !b.Overflow {
			t.Error("Overflow is not set")
		}
		if len(b.Lines) != 1 || len(b.Lines[0].Runs) == 0 {
			t.Fatalf("lines = %+v, want the one line with its run", b.Lines)
		}
		if !(b.Lines[0].WidthMM > box) {
			t.Errorf("the line is %v mm wide in a box of %v mm", b.Lines[0].WidthMM, box)
		}
		if b.Lines[0].WidthMM != wide {
			t.Errorf("the line is %v mm wide, want the measured %v", b.Lines[0].WidthMM, wide)
		}
	})

	t.Run("lines taller than the box", func(t *testing.T) {
		in := latin("a\nb", 12)
		free := lay(t, s, in, layout.Options{})
		if len(free.Lines) != 2 || !(free.HeightMM > 0) {
			t.Fatalf("%d lines of height %v, want 2 lines", len(free.Lines), free.HeightMM)
		}
		if free.Overflow {
			t.Error("Overflow is set without any limit")
		}
		tests := []struct {
			name   string
			height float64
			want   bool
		}{
			{"just under", free.HeightMM * 0.999, true},
			{"exactly", free.HeightMM, false},
			{"just over", free.HeightMM * 1.001, false},
			{"half", free.HeightMM / 2, true},
		}
		for _, tt := range tests {
			b := lay(t, s, in, layout.Options{MaxHeightMM: tt.height})
			if b.Overflow != tt.want {
				t.Errorf("%s the height: Overflow = %v, want %v", tt.name, b.Overflow, tt.want)
			}
			if !reflect.DeepEqual(b.Lines, free.Lines) || b.HeightMM != free.HeightMM {
				t.Errorf("%s the height: the lines changed with MaxHeightMM", tt.name)
			}
		}
	})
}

// AC-06-10: Lay positions lines for start, center and end alignment, with and
// without a width, and swaps start and end for a right-to-left paragraph.
func TestLayAlign(t *testing.T) {
	s := shaper(t)
	const text = "Marigold"
	w := measure(t, s, latin(text, 12))
	narrow := measure(t, s, latin("M", 12)) / 10

	tests := []struct {
		name  string
		text  string
		dir   shape.Direction
		align layout.Align
		box   float64
		want  func(lineWidth float64) float64
	}{
		{"start, no width", text, shape.LTR, layout.AlignStart, 0, func(float64) float64 { return 0 }},
		{"center, no width", text, shape.LTR, layout.AlignCenter, 0, func(lw float64) float64 { return -lw / 2 }},
		{"end, no width", text, shape.LTR, layout.AlignEnd, 0, func(lw float64) float64 { return -lw }},
		{"start, in a box", text, shape.LTR, layout.AlignStart, 2 * w, func(float64) float64 { return 0 }},
		{"center, in a box", text, shape.LTR, layout.AlignCenter, 2 * w, func(lw float64) float64 { return (2*w - lw) / 2 }},
		{"end, in a box", text, shape.LTR, layout.AlignEnd, 2 * w, func(lw float64) float64 { return 2*w - lw }},

		{"rtl start, no width", text, shape.RTL, layout.AlignStart, 0, func(lw float64) float64 { return -lw }},
		{"rtl end, no width", text, shape.RTL, layout.AlignEnd, 0, func(float64) float64 { return 0 }},
		{"rtl center, in a box", text, shape.RTL, layout.AlignCenter, 2 * w, func(lw float64) float64 { return (2*w - lw) / 2 }},
		{"rtl start, in a box", text, shape.RTL, layout.AlignStart, 2 * w, func(lw float64) float64 { return 2*w - lw }},
		{"rtl end, in a box", text, shape.RTL, layout.AlignEnd, 2 * w, func(float64) float64 { return 0 }},

		{"overflowing start", "M", shape.LTR, layout.AlignStart, narrow, func(float64) float64 { return 0 }},
		{"overflowing center", "M", shape.LTR, layout.AlignCenter, narrow, func(lw float64) float64 { return (narrow - lw) / 2 }},
		{"overflowing end", "M", shape.LTR, layout.AlignEnd, narrow, func(lw float64) float64 { return narrow - lw }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := latin(tt.text, 12)
			in.Dir = tt.dir
			b := lay(t, s, in, layout.Options{MaxWidthMM: tt.box, Align: tt.align})
			if len(b.Lines) != 1 {
				t.Fatalf("%d lines, want 1", len(b.Lines))
			}
			l := b.Lines[0]
			if !(l.WidthMM > 0) {
				t.Fatalf("WidthMM = %v, want > 0", l.WidthMM)
			}
			if want := tt.want(l.WidthMM); !near(l.OffsetMM, want) {
				t.Errorf("OffsetMM = %v, want %v (line width %v, box %v)", l.OffsetMM, want, l.WidthMM, tt.box)
			}
			if strings.HasPrefix(tt.name, "overflowing") {
				if !b.Overflow {
					t.Error("Overflow is not set")
				}
				if tt.align != layout.AlignStart && !(l.OffsetMM < 0) {
					t.Errorf("OffsetMM = %v, want a negative offset for an overflowing line", l.OffsetMM)
				}
			}
			if b.WidthMM != l.WidthMM {
				t.Errorf("Block.WidthMM = %v, want the line width %v, not the box", b.WidthMM, l.WidthMM)
			}
		})
	}

	t.Run("every line of a block is aligned", func(t *testing.T) {
		in := latin("Marigold\nand\nmore words", 12)
		box := 2 * measure(t, s, latin("more words", 12))
		for _, align := range []layout.Align{layout.AlignStart, layout.AlignCenter, layout.AlignEnd} {
			b := lay(t, s, in, layout.Options{MaxWidthMM: box, Align: align})
			if len(b.Lines) != 3 {
				t.Fatalf("align %s: %d lines, want 3", align, len(b.Lines))
			}
			widest := 0.0
			for i, l := range b.Lines {
				want := map[layout.Align]float64{
					layout.AlignStart:  0,
					layout.AlignCenter: (box - l.WidthMM) / 2,
					layout.AlignEnd:    box - l.WidthMM,
				}[align]
				if !near(l.OffsetMM, want) {
					t.Errorf("align %s line %d: OffsetMM = %v, want %v", align, i, l.OffsetMM, want)
				}
				widest = math.Max(widest, l.WidthMM)
			}
			if b.WidthMM != widest {
				t.Errorf("align %s: Block.WidthMM = %v, want the widest line %v", align, b.WidthMM, widest)
			}
		}
	})
}

// AC-06-10: baselines are Leading x SizePt apart, the first one at the ascent,
// and the block is as tall as ascent + descent + the pitches between.
func TestLayLeading(t *testing.T) {
	s := shaper(t)
	in := latin("a\nb\nc", 10)
	asc, desc, err := s.Metrics(cormorant, 10)
	if err != nil {
		t.Fatalf("Metrics: %v", err)
	}

	tests := []struct {
		name    string
		leading float64
		pitch   float64
	}{
		{"leading 1.5", 1.5, 1.5 * 10 * 25.4 / 72},
		{"leading 1", 1, 10 * 25.4 / 72},
		{"leading 0 is the default 1.2", 0, 1.2 * 10 * 25.4 / 72},
		{"explicit default", layout.DefaultLeading, 1.2 * 10 * 25.4 / 72},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := lay(t, s, in, layout.Options{Leading: tt.leading})
			if len(b.Lines) != 3 {
				t.Fatalf("%d lines, want 3", len(b.Lines))
			}
			if !near(b.Lines[0].BaselineMM, asc) {
				t.Errorf("first baseline = %v, want the ascent %v", b.Lines[0].BaselineMM, asc)
			}
			for i := range 2 {
				if got := b.Lines[i+1].BaselineMM - b.Lines[i].BaselineMM; !near(got, tt.pitch) {
					t.Errorf("baselines %d and %d are %v apart, want %v", i, i+1, got, tt.pitch)
				}
			}
			if want := asc + desc + 2*tt.pitch; !near(b.HeightMM, want) {
				t.Errorf("HeightMM = %v, want %v", b.HeightMM, want)
			}
		})
	}

	t.Run("DefaultLeading is 1.2", func(t *testing.T) {
		if layout.DefaultLeading != 1.2 {
			t.Errorf("DefaultLeading = %v, want 1.2", layout.DefaultLeading)
		}
	})

	t.Run("one line is ascent plus descent", func(t *testing.T) {
		b := lay(t, s, latin("a", 10), layout.Options{Leading: 3})
		if !near(b.HeightMM, asc+desc) {
			t.Errorf("HeightMM = %v, want %v", b.HeightMM, asc+desc)
		}
	})

	t.Run("fallback faces do not move the baselines", func(t *testing.T) {
		mixed := shape.Input{Text: "Hi " + ka + ka + "\n" + ka + aakar, FaceID: cormorant, Fallback: []string{tiro}, SizePt: 10, Dir: shape.LTR}
		b := lay(t, s, mixed, layout.Options{Leading: 1.5})
		if len(b.Lines) != 2 {
			t.Fatalf("%d lines, want 2", len(b.Lines))
		}
		if !near(b.Lines[0].BaselineMM, asc) {
			t.Errorf("first baseline = %v, want the ascent %v of the first face", b.Lines[0].BaselineMM, asc)
		}
		if want := asc + desc + 1.5*10*25.4/72; !near(b.HeightMM, want) {
			t.Errorf("HeightMM = %v, want %v", b.HeightMM, want)
		}
	})
}

// AC-06-15: Lay honours mandatory breaks with and without a width, gives an
// empty line for an empty paragraph and no line for the empty text, and
// rebases run offsets to the original text.
func TestLayBreaks(t *testing.T) {
	s := shaper(t)
	wideBox := 10 * measure(t, s, latin("abcd", 12))

	type span struct{ start, end int } // -1, -1: a line without runs
	empty := span{-1, -1}
	tests := []struct {
		name string
		text string
		want []span
	}{
		{"LF", "a\nb", []span{{0, 1}, {2, 3}}},
		{"CR LF is one break", "a\r\nb", []span{{0, 1}, {3, 4}}},
		{"CR", "a\rb", []span{{0, 1}, {2, 3}}},
		{"vertical tab", "a\vb", []span{{0, 1}, {2, 3}}},
		{"form feed", "a\fb", []span{{0, 1}, {2, 3}}},
		{"next line U+0085", "a\u0085b", []span{{0, 1}, {3, 4}}},
		{"line separator U+2028", "a b", []span{{0, 1}, {4, 5}}},
		{"paragraph separator U+2029", "a b", []span{{0, 1}, {4, 5}}},
		{"an empty paragraph", "a\n\nb", []span{{0, 1}, empty, {3, 4}}},
		{"an empty paragraph between CR LF", "a\r\n\r\nb", []span{{0, 1}, empty, {5, 6}}},
		{"LF then CR are two breaks", "a\n\rb", []span{{0, 1}, empty, {3, 4}}},
		{"a break at the end adds no line", "a\n", []span{{0, 1}}},
		{"CR LF at the end adds no line", "a\r\n", []span{{0, 1}}},
		{"offsets are those of the original text", "ab\ncd", []span{{0, 2}, {3, 5}}},
		{"no break", "ab", []span{{0, 2}}},
	}
	for _, tt := range tests {
		for _, box := range []float64{0, wideBox} {
			t.Run(fmt.Sprintf("%s/box=%v", tt.name, box != 0), func(t *testing.T) {
				b := lay(t, s, latin(tt.text, 12), layout.Options{MaxWidthMM: box})
				if len(b.Lines) != len(tt.want) {
					t.Fatalf("%d lines, want %d", len(b.Lines), len(tt.want))
				}
				for i, want := range tt.want {
					l := b.Lines[i]
					if want == empty {
						if len(l.Runs) != 0 || l.WidthMM != 0 {
							t.Errorf("line %d: %d runs, width %v, want an empty line", i, len(l.Runs), l.WidthMM)
						}
						continue
					}
					if len(l.Runs) == 0 {
						t.Errorf("line %d has no runs", i)
						continue
					}
					if start, end := lineRange(l); start != want.start || end != want.end {
						t.Errorf("line %d spans [%d,%d), want [%d,%d)", i, start, end, want.start, want.end)
					}
					if !(l.WidthMM > 0) {
						t.Errorf("line %d: WidthMM = %v, want > 0", i, l.WidthMM)
					}
				}
				if b.Overflow {
					t.Error("Overflow is set")
				}
			})
		}
	}

	t.Run("clusters are rebased", func(t *testing.T) {
		b := lay(t, s, latin("ab\ncd", 12), layout.Options{})
		if len(b.Lines) != 2 || len(b.Lines[1].Runs) != 1 {
			t.Fatalf("lines = %+v, want two lines of one run", b.Lines)
		}
		r := b.Lines[1].Runs[0]
		if r.Start != 3 || r.End != 5 {
			t.Errorf("second line's run spans [%d,%d), want [3,5)", r.Start, r.End)
		}
		if got, want := clusterSet(b.Lines[1].Runs), map[int]bool{3: true, 4: true}; !reflect.DeepEqual(got, want) {
			t.Errorf("second line's clusters = %v, want 3 and 4", got)
		}
		if got, want := clusterSet(b.Lines[0].Runs), map[int]bool{0: true, 1: true}; !reflect.DeepEqual(got, want) {
			t.Errorf("first line's clusters = %v, want 0 and 1", got)
		}
	})

	t.Run("a line is shaped on its own", func(t *testing.T) {
		// B43: the runs of a line are those of Shape on the line's text.
		alone, err := s.Shape(latin("Marigold", 12))
		if err != nil {
			t.Fatalf("Shape: %v", err)
		}
		b := lay(t, s, latin("Marigold\nxyz", 12), layout.Options{})
		if len(b.Lines) != 2 {
			t.Fatalf("%d lines, want 2", len(b.Lines))
		}
		if !reflect.DeepEqual(b.Lines[0].Runs, alone) {
			t.Error("the first line's runs differ from Shape of its text alone")
		}
	})

	t.Run("the empty text", func(t *testing.T) {
		for _, o := range []layout.Options{{}, {MaxWidthMM: wideBox, MaxHeightMM: 1, Align: layout.AlignCenter}} {
			b, err := layout.Lay(s, latin("", 12), o)
			if err != nil || b == nil {
				t.Fatalf("Lay = %v, %v, want a block", b, err)
			}
			if len(b.Lines) != 0 || b.WidthMM != 0 || b.HeightMM != 0 || b.Overflow {
				t.Errorf("block = %+v, want no lines, no size and no overflow", *b)
			}
		}
	})

	t.Run("other control characters are refused", func(t *testing.T) {
		for _, text := range []string{"a\tb", "a\x00b", "a\x1bb", "a\x7fb", "\xff", "a\nb\tc"} {
			b, err := layout.Lay(s, latin(text, 12), layout.Options{})
			if !errors.Is(err, shape.ErrInput) {
				t.Errorf("Lay(%+q): error = %v, want one matching shape.ErrInput", text, err)
			}
			if b != nil {
				t.Errorf("Lay(%+q): the block is not nil", text)
			}
		}
	})
}

// AC-06-15: Lay rejects invalid options with ErrOptions before it looks at the
// input, defaults Align to start, and returns the errors of the shaper.
func TestLayOptions(t *testing.T) {
	s := shaper(t)
	valid := latin("Marigold", 12)
	nan, inf := math.NaN(), math.Inf(1)

	t.Run("invalid options", func(t *testing.T) {
		tests := []struct {
			name string
			o    layout.Options
		}{
			{"negative width", layout.Options{MaxWidthMM: -1}},
			{"NaN width", layout.Options{MaxWidthMM: nan}},
			{"+Inf width", layout.Options{MaxWidthMM: inf}},
			{"-Inf width", layout.Options{MaxWidthMM: -inf}},
			{"negative height", layout.Options{MaxHeightMM: -0.5}},
			{"NaN height", layout.Options{MaxHeightMM: nan}},
			{"+Inf height", layout.Options{MaxHeightMM: inf}},
			{"negative leading", layout.Options{Leading: -1.2}},
			{"NaN leading", layout.Options{Leading: nan}},
			{"+Inf leading", layout.Options{Leading: inf}},
			{"align justify", layout.Options{Align: layout.Align("justify")}},
			{"align left", layout.Options{Align: layout.Align("left")}},
			{"align in upper case", layout.Options{Align: layout.Align("Start")}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				b, err := layout.Lay(s, valid, tt.o)
				if !errors.Is(err, layout.ErrOptions) {
					t.Errorf("error = %v, want one matching layout.ErrOptions", err)
				}
				if b != nil {
					t.Error("the block is not nil")
				}
				// Options are checked before the input.
				bad := valid
				bad.SizePt = 0
				bad.FaceID = "nope"
				b, err = layout.Lay(s, bad, tt.o)
				if !errors.Is(err, layout.ErrOptions) || errors.Is(err, shape.ErrInput) || errors.Is(err, font.ErrUnknownFace) {
					t.Errorf("with an invalid input too: error = %v, want only layout.ErrOptions", err)
				}
				if b != nil {
					t.Error("with an invalid input too: the block is not nil")
				}
			})
		}
	})

	t.Run("nil shaper", func(t *testing.T) {
		b, err := layout.Lay(nil, valid, layout.Options{})
		if !errors.Is(err, layout.ErrOptions) {
			t.Errorf("error = %v, want one matching layout.ErrOptions", err)
		}
		if b != nil {
			t.Error("the block is not nil")
		}
	})

	t.Run("the empty Align is AlignStart", func(t *testing.T) {
		box := 2 * measure(t, s, valid)
		for _, dir := range []shape.Direction{shape.LTR, shape.RTL} {
			for _, width := range []float64{0, box} {
				in := valid
				in.Dir = dir
				unset := lay(t, s, in, layout.Options{MaxWidthMM: width})
				start := lay(t, s, in, layout.Options{MaxWidthMM: width, Align: layout.AlignStart})
				if !reflect.DeepEqual(unset, start) {
					t.Errorf("dir %d, width %v: the empty Align differs from AlignStart", dir, width)
				}
				end := lay(t, s, in, layout.Options{MaxWidthMM: width, Align: layout.AlignEnd})
				if near(unset.Lines[0].OffsetMM, end.Lines[0].OffsetMM) {
					t.Errorf("dir %d, width %v: start and end give one offset", dir, width)
				}
			}
		}
	})

	t.Run("input errors", func(t *testing.T) {
		tests := []struct {
			name string
			edit func(in *shape.Input)
			want error
		}{
			{"size 0", func(in *shape.Input) { in.SizePt = 0 }, shape.ErrInput},
			{"size NaN", func(in *shape.Input) { in.SizePt = nan }, shape.ErrInput},
			{"size above MaxSizePt", func(in *shape.Input) { in.SizePt = shape.MaxSizePt + 1 }, shape.ErrInput},
			{"tracking +Inf", func(in *shape.Input) { in.TrackingEm = inf }, shape.ErrInput},
			{"direction 7", func(in *shape.Input) { in.Dir = shape.Direction(7) }, shape.ErrInput},
			{"invalid UTF-8", func(in *shape.Input) { in.Text = "a\xffb" }, shape.ErrInput},
			{"tab", func(in *shape.Input) { in.Text = "a\tb" }, shape.ErrInput},
			{"text one byte too long", func(in *shape.Input) { in.Text = strings.Repeat("a", shape.MaxTextBytes+1) }, shape.ErrInput},
			{"unknown face", func(in *shape.Input) { in.FaceID = "nope" }, font.ErrUnknownFace},
			{"unknown fallback", func(in *shape.Input) { in.Fallback = []string{"nope"} }, font.ErrUnknownFace},
			{"unknown face with the empty text", func(in *shape.Input) { in.Text = ""; in.FaceID = "nope" }, font.ErrUnknownFace},
			{"invalid size before unknown face", func(in *shape.Input) { in.SizePt = -1; in.FaceID = "nope" }, shape.ErrInput},
			{"uncovered script", func(in *shape.Input) { in.Text = devanagari }, shape.ErrNoFace},
			{"uncovered script in a later paragraph", func(in *shape.Input) { in.Text = "abc\n" + devanagari }, shape.ErrNoFace},
		}
		for _, tt := range tests {
			for _, width := range []float64{0, 50} {
				t.Run(fmt.Sprintf("%s/width=%v", tt.name, width), func(t *testing.T) {
					in := valid
					tt.edit(&in)
					b, err := layout.Lay(s, in, layout.Options{MaxWidthMM: width})
					if !errors.Is(err, tt.want) {
						t.Errorf("error = %v, want one matching %v", err, tt.want)
					}
					if errors.Is(err, layout.ErrOptions) {
						t.Errorf("error %v matches layout.ErrOptions for valid options", err)
					}
					if b != nil {
						t.Error("the block is not nil")
					}
					if tt.want == shape.ErrNoFace {
						var nf *shape.NoFaceError
						if !errors.As(err, &nf) {
							t.Fatalf("errors.As finds no *shape.NoFaceError in %v", err)
						}
						if nf.Script != "Deva" || nf.CodePoint != 0x0915 {
							t.Errorf("NoFaceError{%q, U+%04X}, want {Deva, U+0915}", nf.Script, nf.CodePoint)
						}
					}
					if err != nil {
						checkErrorText(t, err, in.Text)
					}
				})
			}
		}
	})
}

// AC-06-16: Lay splits a word wider than the box between clusters without
// overflow when each piece fits, and returns every line of an overflowing
// block.
func TestLayEmergencyBreak(t *testing.T) {
	s := shaper(t)

	t.Run("a long word is split between clusters", func(t *testing.T) {
		const word = "abcdefghijklmnopqrstuvwxyzabcd" // 30 letters, no space
		in := latin(word, 12)
		box := measure(t, s, in) / 3
		b := lay(t, s, in, layout.Options{MaxWidthMM: box})
		if len(b.Lines) < 3 {
			t.Fatalf("%d lines, want at least 3", len(b.Lines))
		}
		if b.Overflow {
			t.Error("Overflow is set though every piece fits")
		}
		pos := 0
		for i, l := range b.Lines {
			if len(l.Runs) == 0 {
				t.Fatalf("line %d has no runs", i)
			}
			if l.WidthMM > box {
				t.Errorf("line %d: WidthMM = %v exceeds the box %v", i, l.WidthMM, box)
			}
			start, end := lineRange(l)
			if start != pos {
				t.Errorf("line %d starts at byte %d, want %d", i, start, pos)
			}
			pos = end
		}
		if pos != len(word) {
			t.Errorf("the lines end at byte %d of %d", pos, len(word))
		}
		checkCoverage(t, word, b, nil)
	})

	t.Run("a box narrower than any cluster gives one line per cluster", func(t *testing.T) {
		const word = "MMM"
		in := latin(word, 72)
		box := measure(t, s, latin("M", 72)) / 10
		whole, err := s.Shape(in)
		if err != nil {
			t.Fatalf("Shape: %v", err)
		}
		clusters := clusterCount(whole)
		if clusters < 2 {
			t.Fatalf("the word has %d clusters, the test needs several", clusters)
		}
		b := lay(t, s, in, layout.Options{MaxWidthMM: box, MaxHeightMM: 1})
		if !b.Overflow {
			t.Error("Overflow is not set")
		}
		if len(b.Lines) != clusters {
			t.Fatalf("%d lines, want one per cluster: %d", len(b.Lines), clusters)
		}
		for i, l := range b.Lines {
			if len(l.Runs) == 0 {
				t.Errorf("line %d has no runs", i)
				continue
			}
			if !(l.WidthMM > box) {
				t.Errorf("line %d: WidthMM = %v, want wider than the box %v", i, l.WidthMM, box)
			}
			if clusterCount(l.Runs) != 1 {
				t.Errorf("line %d holds %d clusters, want 1", i, clusterCount(l.Runs))
			}
		}
		checkCoverage(t, word, b, nil)
	})
}

// AC-06-7: Lay is deterministic and safe for concurrent use with one shared
// Shaper, and returns a fresh block on each call (B49).
func TestLayConcurrent(t *testing.T) {
	s := shaper(t)
	in := shape.Input{
		Text:       "Hi " + conjunct + kaI + " and more\n" + strings.Repeat(conjunct+kaI, 3) + " words to wrap",
		FaceID:     cormorant,
		Fallback:   []string{tiro},
		SizePt:     12,
		Lang:       "bn",
		Dir:        shape.LTR,
		TrackingEm: 0.02,
	}
	o := layout.Options{MaxWidthMM: 2 * measure(t, s, latin("words to wrap", 12)) / 3, Align: layout.AlignCenter, Leading: 1.4}
	ref := lay(t, s, in, o)
	if len(ref.Lines) < 3 {
		t.Fatalf("the reference has %d lines, want several", len(ref.Lines))
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			<-start
			for range 20 {
				got, err := layout.Lay(s, in, o)
				if err != nil {
					t.Errorf("Lay: %v", err)
					return
				}
				if !reflect.DeepEqual(got, ref) {
					t.Error("a concurrent Lay differs from the reference")
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()

	scratch := lay(t, s, in, o)
	if scratch == ref {
		t.Fatal("two calls returned the same block")
	}
	scratch.Overflow = !scratch.Overflow
	for i := range scratch.Lines {
		scratch.Lines[i].WidthMM = -1
		for j := range scratch.Lines[i].Runs {
			scratch.Lines[i].Runs[j].Start = -1
			for k := range scratch.Lines[i].Runs[j].Glyphs {
				scratch.Lines[i].Runs[j].Glyphs[k].ID = 0xffff
			}
		}
	}
	if got := lay(t, s, in, o); !reflect.DeepEqual(got, ref) {
		t.Error("modifying a returned block changed the result of the next call")
	}
}

// refusedByLay reports whether B39 refuses the text: too long, invalid UTF-8,
// or a control character that is not a mandatory break.
func refusedByLay(text string) bool {
	if len(text) > shape.MaxTextBytes || !utf8.ValidString(text) {
		return true
	}
	for _, r := range text {
		switch r {
		case '\n', '\r', '\v', '\f', 0x85:
			continue
		}
		if unicode.Is(unicode.Cc, r) {
			return true
		}
	}
	return false
}

// checkErrorText asserts B28 on an error: ASCII only, and nothing of an input
// that is long or not ASCII.
func checkErrorText(t testing.TB, err error, text string) {
	t.Helper()
	msg := err.Error()
	for i := range len(msg) {
		if msg[i] >= 0x80 || msg[i] < 0x20 {
			t.Errorf("the error text %q is not printable ASCII", msg)
			break
		}
	}
	long := len(text) > 64
	nonASCII := strings.IndexFunc(text, func(r rune) bool { return r >= 0x80 }) >= 0
	if (long || nonASCII) && strings.Contains(msg, text) {
		t.Errorf("the error text %q contains the input", msg)
	}
}

// AC-06-17: Lay never panics on arbitrary text and width; it fails with
// ErrInput exactly for the texts B39 refuses and otherwise only with
// ErrNoFace; no error text holds the input; on success every run range lies
// inside the text and the geometry holds.
func FuzzLay(f *testing.F) {
	seeds := []string{
		"",
		"Marigold",
		conjunct,
		kaI,
		strings.Repeat(conjunct+kaI, 4),
		conjunct + kaI + " Hi " + ka + ka,
		"one two three four five six",
		"abc " + hebrew,
		devanagari,
		"\xff",
		"a\nb",
		"a\r\n\r\nb\n",
		"a\tb",
		"a b c",
		strings.Repeat(" ", 200),
		"‍",
	}
	for _, seed := range seeds {
		f.Add(seed, uint16(0))
		f.Add(seed, uint16(1))
		f.Add(seed, uint16(120))
		f.Add(seed, uint16(65535))
	}
	s := shaper(f)
	f.Fuzz(func(t *testing.T, text string, width uint16) {
		in := shape.Input{Text: text, FaceID: tiro, Fallback: []string{cormorant}, SizePt: 10, Dir: shape.LTR}
		o := layout.Options{MaxWidthMM: float64(width) / 10}
		b, err := layout.Lay(s, in, o)
		if err != nil {
			if b != nil {
				t.Error("a block is returned with an error")
			}
			checkErrorText(t, err, text)
			switch {
			case errors.Is(err, layout.ErrOptions):
				t.Errorf("ErrOptions for valid options: %v", err)
			case errors.Is(err, shape.ErrInput):
				if !refusedByLay(text) {
					t.Errorf("Lay(%+q) gave ErrInput for a text B39 accepts: %v", text, err)
				}
			case errors.Is(err, shape.ErrNoFace):
				if refusedByLay(text) {
					t.Errorf("Lay(%+q) gave ErrNoFace for a text B39 refuses", text)
				}
			default:
				t.Fatalf("error %v matches none of ErrInput, ErrNoFace, ErrOptions", err)
			}
			return
		}
		if b == nil {
			t.Fatal("a nil block and a nil error")
		}
		if refusedByLay(text) {
			t.Fatalf("Lay(%+q) accepted a text B39 refuses", text)
		}
		if text == "" && len(b.Lines) != 0 {
			t.Errorf("the empty text gave %d lines", len(b.Lines))
		}
		if !(b.HeightMM >= 0) || !(b.WidthMM >= 0) {
			t.Errorf("block of %v x %v mm", b.WidthMM, b.HeightMM)
		}
		checkBlock(t, s, in, o, b)
		pos := 0
		for i, l := range b.Lines {
			start, end := lineRange(l)
			if len(l.Runs) == 0 {
				continue
			}
			if start < pos {
				t.Errorf("line %d starts at byte %d, before the end %d of an earlier line", i, start, pos)
			}
			pos = end
		}
	})
}
