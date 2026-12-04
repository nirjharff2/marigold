package shape_test

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"marigold/internal/render/font"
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
	ikar   = "ি" // BENGALI VOWEL SIGN I, drawn before its consonant
	aakar  = "া" // BENGALI VOWEL SIGN AA, drawn after its consonant

	conjunct = ka + virama + ssa // 9 bytes, one cluster
	kaI      = ka + ikar         // 6 bytes, one cluster

	devaKa   = "क" // DEVANAGARI LETTER KA
	devaAa   = "ा" // DEVANAGARI VOWEL SIGN AA
	hebrew   = "אבג"
	mmPerPt  = 25.4 / 72
	tolerant = 1e-9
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

func mustShape(t testing.TB, s *shape.Shaper, in shape.Input) []shape.Run {
	t.Helper()
	runs, err := s.Shape(in)
	if err != nil {
		t.Fatalf("Shape(%+q): %v", in.Text, err)
	}
	return runs
}

// near reports whether a and b agree within a relative error of 1e-9.
func near(a, b float64) bool {
	scale := math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
	return math.Abs(a-b) <= tolerant*scale
}

// clusterCount is the number of clusters of a run: the groups of adjacent
// glyphs sharing one Cluster value.
func clusterCount(r shape.Run) int {
	n := 0
	for i, g := range r.Glyphs {
		if i == 0 || g.Cluster != r.Glyphs[i-1].Cluster {
			n++
		}
	}
	return n
}

func totalClusters(runs []shape.Run) int {
	n := 0
	for _, r := range runs {
		n += clusterCount(r)
	}
	return n
}

func totalAdvance(runs []shape.Run) float64 {
	sum := 0.0
	for _, r := range runs {
		sum += r.AdvanceMM
	}
	return sum
}

// checkRuns asserts what holds for the runs of every successful Shape of a
// non-empty text: the byte ranges are on rune boundaries, disjoint and cover
// the text (B18, B29); every cluster lies in its run, clusters are adjacent
// and ordered by the run's direction (B30); advances add up (B32, B33).
func checkRuns(t testing.TB, text string, runs []shape.Run) {
	t.Helper()
	for i, r := range runs {
		if r.Start < 0 || r.End > len(text) || r.Start >= r.End {
			t.Errorf("run %d: range [%d,%d) is not a non-empty range of a text of %d bytes", i, r.Start, r.End, len(text))
			continue
		}
		if !utf8.RuneStart(text[r.Start]) || (r.End < len(text) && !utf8.RuneStart(text[r.End])) {
			t.Errorf("run %d: range [%d,%d) is not on UTF-8 boundaries", i, r.Start, r.End)
		}
		if r.Dir != shape.LTR && r.Dir != shape.RTL {
			t.Errorf("run %d: Dir = %d", i, r.Dir)
		}
		sum := 0.0
		closed := map[int]bool{}
		for j, g := range r.Glyphs {
			sum += g.XAdvance
			if g.Cluster < r.Start || g.Cluster >= r.End {
				t.Errorf("run %d glyph %d: cluster %d outside [%d,%d)", i, j, g.Cluster, r.Start, r.End)
			}
			if g.YAdvance != 0 {
				t.Errorf("run %d glyph %d: YAdvance = %v, want 0", i, j, g.YAdvance)
			}
			if j == 0 {
				continue
			}
			prev := r.Glyphs[j-1].Cluster
			if g.Cluster == prev {
				continue
			}
			closed[prev] = true
			if closed[g.Cluster] {
				t.Errorf("run %d glyph %d: the glyphs of cluster %d are not adjacent", i, j, g.Cluster)
			}
			if r.Dir == shape.LTR && g.Cluster < prev {
				t.Errorf("run %d glyph %d: cluster decreases from %d to %d in an LTR run", i, j, prev, g.Cluster)
			}
			if r.Dir == shape.RTL && g.Cluster > prev {
				t.Errorf("run %d glyph %d: cluster increases from %d to %d in an RTL run", i, j, prev, g.Cluster)
			}
		}
		if !near(r.AdvanceMM, sum) {
			t.Errorf("run %d: AdvanceMM = %v, the glyph advances add up to %v", i, r.AdvanceMM, sum)
		}
	}

	sorted := slices.Clone(runs)
	slices.SortFunc(sorted, func(a, b shape.Run) int { return cmp.Compare(a.Start, b.Start) })
	pos := 0
	for _, r := range sorted {
		if r.Start != pos {
			t.Errorf("the run ranges leave a gap or overlap at byte %d (next run starts at %d)", pos, r.Start)
		}
		pos = r.End
	}
	if pos != len(text) {
		t.Errorf("the run ranges end at byte %d of %d", pos, len(text))
	}
}

// refused reports whether B15 refuses the text: too long, invalid UTF-8, or a
// code point of general category Cc, Zl or Zp.
func refused(text string) bool {
	if len(text) > shape.MaxTextBytes || !utf8.ValidString(text) {
		return true
	}
	for _, r := range text {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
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

// fuzzSeeds is the seed corpus shared by the fuzz targets.
func fuzzSeeds() []string {
	return []string{
		"",
		"Marigold",
		conjunct,
		kaI,
		ka + aakar,
		conjunct + kaI + " Hi " + ka + ka,
		"abc " + hebrew,
		devaKa + devaAa,
		"\xff",
		"a\nb",
		"a\tb",
		"a b",
		strings.Repeat(" ", 200),
		"‍",
		"12 — 3",
	}
}
