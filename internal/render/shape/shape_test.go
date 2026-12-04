package shape_test

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"marigold/internal/render/font"
	"marigold/internal/render/shape"
)

// AC-06-3: a Latin word shapes to one left-to-right run whose clusters
// increase and whose advances are positive, and doubling the size doubles the
// run advance and every other metric.
func TestShape(t *testing.T) {
	s := shaper(t)
	const text = "Marigold"
	for _, faceID := range []string{tiro, cormorant, cormorantItalic} {
		t.Run(faceID, func(t *testing.T) {
			in := shape.Input{Text: text, FaceID: faceID, SizePt: 12, Lang: "en", Dir: shape.LTR}
			runs := mustShape(t, s, in)
			if len(runs) != 1 {
				t.Fatalf("got %d runs, want 1", len(runs))
			}
			checkRuns(t, text, runs)
			r := runs[0]
			if r.Dir != shape.LTR {
				t.Errorf("Dir = %d, want LTR", r.Dir)
			}
			if r.Script != "Latn" {
				t.Errorf("Script = %q, want Latn", r.Script)
			}
			if r.FaceID != faceID {
				t.Errorf("FaceID = %q, want %q", r.FaceID, faceID)
			}
			if r.SizePt != 12 {
				t.Errorf("SizePt = %v, want 12", r.SizePt)
			}
			if r.Start != 0 || r.End != 8 {
				t.Errorf("range = [%d,%d), want [0,8)", r.Start, r.End)
			}
			if len(r.Glyphs) == 0 {
				t.Fatal("no glyphs")
			}
			sum := 0.0
			for i, g := range r.Glyphs {
				if !(g.XAdvance > 0) {
					t.Errorf("glyph %d: XAdvance = %v, want > 0", i, g.XAdvance)
				}
				if g.YAdvance != 0 {
					t.Errorf("glyph %d: YAdvance = %v, want 0", i, g.YAdvance)
				}
				if g.Cluster < 0 || g.Cluster >= 8 {
					t.Errorf("glyph %d: cluster %d outside [0,8)", i, g.Cluster)
				}
				if i > 0 && g.Cluster < r.Glyphs[i-1].Cluster {
					t.Errorf("glyph %d: cluster decreases from %d to %d", i, r.Glyphs[i-1].Cluster, g.Cluster)
				}
				sum += g.XAdvance
			}
			if clusterCount(r) < 2 {
				t.Errorf("the word has %d clusters, want several", clusterCount(r))
			}
			if !near(r.AdvanceMM, sum) {
				t.Errorf("AdvanceMM = %v, the glyph advances add up to %v", r.AdvanceMM, sum)
			}
			if !(r.AscentMM > 0) || !(r.DescentMM >= 0) {
				t.Errorf("AscentMM = %v, DescentMM = %v, want > 0 and >= 0", r.AscentMM, r.DescentMM)
			}

			// B31: twice the size, twice every metric, the same glyphs.
			in.SizePt = 24
			double := mustShape(t, s, in)
			if len(double) != 1 {
				t.Fatalf("at 24 pt: %d runs, want 1", len(double))
			}
			d := double[0]
			if d.SizePt != 24 {
				t.Errorf("at 24 pt: SizePt = %v", d.SizePt)
			}
			if len(d.Glyphs) != len(r.Glyphs) {
				t.Fatalf("at 24 pt: %d glyphs, want %d", len(d.Glyphs), len(r.Glyphs))
			}
			for i, g := range d.Glyphs {
				b := r.Glyphs[i]
				if g.ID != b.ID || g.Cluster != b.Cluster {
					t.Errorf("glyph %d: id %d cluster %d at 24 pt, id %d cluster %d at 12 pt", i, g.ID, g.Cluster, b.ID, b.Cluster)
				}
				if !near(g.XAdvance, 2*b.XAdvance) || !near(g.XOffset, 2*b.XOffset) || !near(g.YOffset, 2*b.YOffset) {
					t.Errorf("glyph %d: metrics at 24 pt are not twice those at 12 pt: %+v against %+v", i, g, b)
				}
			}
			if !near(d.AdvanceMM, 2*r.AdvanceMM) {
				t.Errorf("AdvanceMM = %v at 24 pt, want twice %v", d.AdvanceMM, r.AdvanceMM)
			}
			if !near(d.AscentMM, 2*r.AscentMM) || !near(d.DescentMM, 2*r.DescentMM) {
				t.Errorf("ascent and descent at 24 pt (%v, %v) are not twice those at 12 pt (%v, %v)",
					d.AscentMM, d.DescentMM, r.AscentMM, r.DescentMM)
			}
		})
	}
}

// AC-06-4: ka + virama + ssa shapes to fewer glyphs than code points, and a
// pre-base vowel sign is reordered so that both glyphs of consonant + i-kar
// belong to one cluster.
func TestShapeBangla(t *testing.T) {
	s := shaper(t)
	in := func(text string) shape.Input {
		return shape.Input{Text: text, FaceID: tiro, SizePt: 12, Lang: "bn", Dir: shape.LTR}
	}
	one := func(t *testing.T, text string) shape.Run {
		t.Helper()
		runs := mustShape(t, s, in(text))
		if len(runs) != 1 {
			t.Fatalf("Shape(%+q): %d runs, want 1", text, len(runs))
		}
		checkRuns(t, text, runs)
		r := runs[0]
		if r.Script != "Beng" || r.FaceID != tiro || r.Dir != shape.LTR {
			t.Errorf("Shape(%+q): script %q, face %q, dir %d, want Beng, %s, LTR", text, r.Script, r.FaceID, r.Dir, tiro)
		}
		if r.Start != 0 || r.End != len(text) {
			t.Errorf("Shape(%+q): range [%d,%d), want [0,%d)", text, r.Start, r.End, len(text))
		}
		return r
	}

	alone := one(t, ka)
	if len(alone.Glyphs) != 1 {
		t.Fatalf("KA alone shapes to %d glyphs, want 1", len(alone.Glyphs))
	}
	kaGlyph := alone.Glyphs[0].ID

	t.Run("conjunct", func(t *testing.T) {
		r := one(t, conjunct)
		if n := len(r.Glyphs); n < 1 || n >= 3 {
			t.Errorf("KA VIRAMA SSA shapes to %d glyphs, want 1 or 2", n)
		}
		for i, g := range r.Glyphs {
			if g.Cluster != 0 {
				t.Errorf("glyph %d: cluster %d, want 0", i, g.Cluster)
			}
		}
	})

	t.Run("pre-base vowel sign", func(t *testing.T) {
		r := one(t, kaI)
		if len(r.Glyphs) < 2 {
			t.Fatalf("KA I-KAR shapes to %d glyphs, want at least 2", len(r.Glyphs))
		}
		for i, g := range r.Glyphs {
			if g.Cluster != 0 {
				t.Errorf("glyph %d: cluster %d, want 0", i, g.Cluster)
			}
		}
		if r.Glyphs[0].ID == kaGlyph {
			t.Error("the first glyph is KA: the vowel sign was not reordered before its consonant")
		}
	})

	t.Run("post-base vowel sign", func(t *testing.T) {
		r := one(t, ka+aakar)
		if len(r.Glyphs) == 0 {
			t.Fatal("no glyphs")
		}
		if r.Glyphs[0].ID != kaGlyph {
			t.Error("the first glyph of KA AA-KAR is not KA")
		}
	})
}

// AC-06-5: text mixing Bangla and Latin is split into one run per script, each
// shaped with the first candidate face that covers it.
func TestShapeMixed(t *testing.T) {
	s := shaper(t)
	type want struct {
		start, end int
		script     string
		faceID     string
	}
	tests := []struct {
		name     string
		text     string
		faceID   string
		fallback []string
		want     []want
	}{
		{"one face covers both scripts", ka + ka + " Hi", tiro, nil,
			[]want{{0, 7, "Beng", tiro}, {7, 9, "Latn", tiro}}},
		{"the fallback covers the script the first face lacks", "Hi " + ka + ka, cormorant, []string{tiro},
			[]want{{0, 3, "Latn", cormorant}, {3, 9, "Beng", tiro}}},
		{"the first candidate that covers wins", "Hi " + ka + ka, tiro, []string{cormorant},
			[]want{{0, 3, "Latn", tiro}, {3, 9, "Beng", tiro}}},
		{"the second fallback is reached", "Hi " + ka + ka, cormorantItalic, []string{cormorant, tiro},
			[]want{{0, 3, "Latn", cormorantItalic}, {3, 9, "Beng", tiro}}},
		{"three alternations", "a" + ka + "b" + ka, cormorant, []string{tiro},
			[]want{{0, 1, "Latn", cormorant}, {1, 4, "Beng", tiro}, {4, 5, "Latn", cormorant}, {5, 8, "Beng", tiro}}},
		{"common text takes the first face", "12 — 3", cormorant, []string{tiro},
			[]want{{0, 8, shape.ScriptCommon, cormorant}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs := mustShape(t, s, shape.Input{
				Text: tt.text, FaceID: tt.faceID, Fallback: tt.fallback, SizePt: 12, Dir: shape.LTR,
			})
			if len(runs) != len(tt.want) {
				t.Fatalf("got %d runs, want %d: %+v", len(runs), len(tt.want), runs)
			}
			checkRuns(t, tt.text, runs)
			for i, w := range tt.want {
				r := runs[i]
				if r.Start != w.start || r.End != w.end || r.Script != w.script || r.FaceID != w.faceID {
					t.Errorf("run %d: [%d,%d) %s with %s, want [%d,%d) %s with %s",
						i, r.Start, r.End, r.Script, r.FaceID, w.start, w.end, w.script, w.faceID)
				}
				if r.Dir != shape.LTR {
					t.Errorf("run %d: Dir = %d, want LTR", i, r.Dir)
				}
				if r.SizePt != 12 {
					t.Errorf("run %d: SizePt = %v, want 12", i, r.SizePt)
				}
				if len(r.Glyphs) == 0 {
					t.Errorf("run %d: no glyphs", i)
				}
				asc, desc, err := s.Metrics(r.FaceID, 12)
				if err != nil || r.AscentMM != asc || r.DescentMM != desc {
					t.Errorf("run %d: ascent %v, descent %v, Metrics(%s) = %v, %v, %v", i, r.AscentMM, r.DescentMM, r.FaceID, asc, desc, err)
				}
			}
		})
	}
}

// AC-06-6: shaping text in a script no face covers fails with ErrNoFace, whose
// message names the script and a code point and contains none of the input.
func TestShapeNoFace(t *testing.T) {
	s := shaper(t)
	deva := strings.Repeat(devaKa+devaAa, 4) // 24 bytes
	tests := []struct {
		name      string
		text      string
		faceID    string
		fallback  []string
		script    string
		codePoint rune
		message   string
	}{
		{"devanagari with every face", deva, tiro, []string{cormorant, cormorantItalic},
			"Deva", 0x0915, "shape: no face covers the text: script Deva, U+0915"},
		{"the code point is not the covered text before it", "Hi " + deva, cormorant, nil,
			"Deva", 0x0915, "shape: no face covers the text: script Deva, U+0915"},
		{"bangla with latin faces only", ka + aakar + ka, cormorant, []string{cormorantItalic},
			"Beng", 0x0995, "shape: no face covers the text: script Beng, U+0995"},
		{"the code point is not a leading space", " " + ka + aakar, cormorant, nil,
			"Beng", 0x0995, "shape: no face covers the text: script Beng, U+0995"},
		{"the first uncovered item in logical order", deva + ka + ka, cormorant, nil,
			"Deva", 0x0915, "shape: no face covers the text: script Deva, U+0915"},
		{"a covered item after the uncovered one", ka + ka + " Hi", cormorant, nil,
			"Beng", 0x0995, "shape: no face covers the text: script Beng, U+0995"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs, err := s.Shape(shape.Input{
				Text: tt.text, FaceID: tt.faceID, Fallback: tt.fallback, SizePt: 12, Dir: shape.LTR,
			})
			if runs != nil {
				t.Errorf("runs = %+v, want nil", runs)
			}
			if !errors.Is(err, shape.ErrNoFace) {
				t.Fatalf("error = %v, want one matching shape.ErrNoFace", err)
			}
			if errors.Is(err, shape.ErrInput) || errors.Is(err, font.ErrUnknownFace) {
				t.Errorf("error %v also matches another sentinel", err)
			}
			var nf *shape.NoFaceError
			if !errors.As(err, &nf) {
				t.Fatalf("errors.As finds no *shape.NoFaceError in %v", err)
			}
			if nf.Script != tt.script || nf.CodePoint != tt.codePoint {
				t.Errorf("NoFaceError{%q, U+%04X}, want {%q, U+%04X}", nf.Script, nf.CodePoint, tt.script, tt.codePoint)
			}
			msg := err.Error()
			if msg != tt.message {
				t.Errorf("message = %q, want %q", msg, tt.message)
			}
			if !strings.Contains(msg, tt.script) || !strings.Contains(msg, fmt.Sprintf("U+%04X", tt.codePoint)) {
				t.Errorf("message %q does not name the script and the code point", msg)
			}
			if strings.Contains(msg, tt.text) {
				t.Errorf("message %q contains the text", msg)
			}
			for _, r := range tt.text {
				if r >= 0x80 && strings.ContainsRune(msg, r) {
					t.Errorf("message %q contains the character U+%04X of the text", msg, r)
				}
			}
			checkErrorText(t, err, tt.text)
		})
	}
}

// AC-06-6: the text of a NoFaceError is exactly the sentence of B27, with at
// least four upper-case hexadecimal digits, and it matches only ErrNoFace.
func TestNoFaceError(t *testing.T) {
	tests := []struct {
		err  shape.NoFaceError
		want string
	}{
		{shape.NoFaceError{Script: "Deva", CodePoint: 0x0915}, "shape: no face covers the text: script Deva, U+0915"},
		{shape.NoFaceError{Script: "Grek", CodePoint: 0x3b1}, "shape: no face covers the text: script Grek, U+03B1"},
		{shape.NoFaceError{Script: "Hani", CodePoint: 0x2a6b2}, "shape: no face covers the text: script Hani, U+2A6B2"},
		{shape.NoFaceError{Script: "Arab", CodePoint: 0xfdfa}, "shape: no face covers the text: script Arab, U+FDFA"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			e := tt.err
			if got := e.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
			if !e.Is(shape.ErrNoFace) || !errors.Is(&e, shape.ErrNoFace) {
				t.Error("the error does not match shape.ErrNoFace")
			}
			if e.Is(shape.ErrInput) || e.Is(font.ErrUnknownFace) || e.Is(nil) {
				t.Error("Is reports true for a target other than shape.ErrNoFace")
			}
		})
	}
}

// AC-06-14: Shape rejects invalid sizes, non-finite tracking, an invalid
// direction, invalid UTF-8 and control characters with ErrInput, an unknown
// FaceID or Fallback id with font.ErrUnknownFace, in that order, and returns
// no runs for the empty text.
func TestShapeInput(t *testing.T) {
	s := shaper(t)
	valid := func() shape.Input {
		return shape.Input{Text: "Marigold", FaceID: tiro, SizePt: 12, Dir: shape.LTR}
	}
	tests := []struct {
		name string
		edit func(in *shape.Input)
		want error // nil: success
	}{
		{"size 0", func(in *shape.Input) { in.SizePt = 0 }, shape.ErrInput},
		{"size -1", func(in *shape.Input) { in.SizePt = -1 }, shape.ErrInput},
		{"size NaN", func(in *shape.Input) { in.SizePt = math.NaN() }, shape.ErrInput},
		{"size +Inf", func(in *shape.Input) { in.SizePt = math.Inf(1) }, shape.ErrInput},
		{"size -Inf", func(in *shape.Input) { in.SizePt = math.Inf(-1) }, shape.ErrInput},
		{"size above MaxSizePt", func(in *shape.Input) { in.SizePt = shape.MaxSizePt + 1 }, shape.ErrInput},
		{"tracking NaN", func(in *shape.Input) { in.TrackingEm = math.NaN() }, shape.ErrInput},
		{"tracking +Inf", func(in *shape.Input) { in.TrackingEm = math.Inf(1) }, shape.ErrInput},
		{"tracking -Inf", func(in *shape.Input) { in.TrackingEm = math.Inf(-1) }, shape.ErrInput},
		{"direction 7", func(in *shape.Input) { in.Dir = shape.Direction(7) }, shape.ErrInput},
		{"direction -1", func(in *shape.Input) { in.Dir = shape.Direction(-1) }, shape.ErrInput},
		{"invalid UTF-8", func(in *shape.Input) { in.Text = "\xff" }, shape.ErrInput},
		{"line feed", func(in *shape.Input) { in.Text = "a\nb" }, shape.ErrInput},
		{"tab", func(in *shape.Input) { in.Text = "a\tb" }, shape.ErrInput},
		{"line separator", func(in *shape.Input) { in.Text = "a b" }, shape.ErrInput},
		{"text one byte too long", func(in *shape.Input) { in.Text = strings.Repeat("a", shape.MaxTextBytes+1) }, shape.ErrInput},

		{"unknown face", func(in *shape.Input) { in.FaceID = "nope" }, font.ErrUnknownFace},
		{"empty face id", func(in *shape.Input) { in.FaceID = "" }, font.ErrUnknownFace},
		{"unknown fallback the text does not need", func(in *shape.Input) { in.Fallback = []string{cormorant, "nope"} }, font.ErrUnknownFace},

		// The order of B23.
		{"invalid size before unknown face", func(in *shape.Input) { in.SizePt = 0; in.FaceID = "nope" }, shape.ErrInput},
		{"invalid text before unknown face", func(in *shape.Input) { in.Text = "a\nb"; in.FaceID = "nope" }, shape.ErrInput},
		{"invalid size with the empty text", func(in *shape.Input) { in.Text = ""; in.SizePt = 0 }, shape.ErrInput},
		{"unknown face before the empty text", func(in *shape.Input) { in.Text = ""; in.FaceID = "nope" }, font.ErrUnknownFace},
		{"unknown fallback before the empty text", func(in *shape.Input) { in.Text = ""; in.Fallback = []string{"nope"} }, font.ErrUnknownFace},
		{"unknown fallback before no face", func(in *shape.Input) {
			in.Text = devaKa + devaAa
			in.Fallback = []string{"nope"}
		}, font.ErrUnknownFace},

		// What B24 allows.
		{"size of MaxSizePt", func(in *shape.Input) { in.SizePt = shape.MaxSizePt }, nil},
		{"negative tracking", func(in *shape.Input) { in.TrackingEm = -0.05 }, nil},
		{"a language that is not a tag", func(in *shape.Input) { in.Lang = "not a language tag !" }, nil},
		{"no language", func(in *shape.Input) { in.Lang = "" }, nil},
		{"right-to-left paragraph", func(in *shape.Input) { in.Dir = shape.RTL }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := valid()
			tt.edit(&in)
			runs, err := s.Shape(in)
			if tt.want == nil {
				if err != nil {
					t.Fatalf("Shape: %v", err)
				}
				if len(runs) == 0 {
					t.Fatal("no runs")
				}
				checkRuns(t, in.Text, runs)
				return
			}
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want one matching %v", err, tt.want)
			}
			if runs != nil {
				t.Errorf("runs = %+v, want nil", runs)
			}
			if err != nil {
				checkErrorText(t, err, in.Text)
			}
		})
	}

	t.Run("MaxSizePt is 2000", func(t *testing.T) {
		if shape.MaxSizePt != 2000 {
			t.Errorf("MaxSizePt = %v, want 2000", shape.MaxSizePt)
		}
	})

	t.Run("empty text", func(t *testing.T) {
		for _, dir := range []shape.Direction{shape.LTR, shape.RTL} {
			runs, err := s.Shape(shape.Input{Text: "", FaceID: tiro, Fallback: []string{cormorant}, SizePt: 12, Dir: dir})
			if err != nil || len(runs) != 0 {
				t.Errorf("dir %d: runs = %+v, error = %v, want no run and no error", dir, runs, err)
			}
		}
	})

	t.Run("shaper over a nil registry", func(t *testing.T) {
		empty := shape.New(nil)
		if empty == nil {
			t.Fatal("shape.New(nil) returned nil")
		}
		runs, err := empty.Shape(valid())
		if runs != nil || !errors.Is(err, font.ErrUnknownFace) {
			t.Errorf("Shape = %+v, %v, want nil and font.ErrUnknownFace", runs, err)
		}
		asc, desc, err := empty.Metrics(tiro, 12)
		if asc != 0 || desc != 0 || !errors.Is(err, font.ErrUnknownFace) {
			t.Errorf("Metrics = %v, %v, %v, want 0, 0 and font.ErrUnknownFace", asc, desc, err)
		}
	})

	t.Run("Fallback is not modified", func(t *testing.T) {
		fallback := []string{cormorantItalic, cormorant, tiro}
		want := slices.Clone(fallback)
		in := shape.Input{Text: "Hi " + ka + ka, FaceID: cormorant, Fallback: fallback, SizePt: 12, Dir: shape.LTR}
		mustShape(t, s, in)
		if !slices.Equal(fallback, want) {
			t.Errorf("Fallback = %v after Shape, want %v", fallback, want)
		}
	})
}

// AC-06-14: Metrics agrees with the runs, scales with the size, and rejects an
// invalid size with ErrInput before an unknown face with font.ErrUnknownFace.
func TestMetrics(t *testing.T) {
	s := shaper(t)
	for _, faceID := range []string{tiro, cormorant, cormorantItalic} {
		t.Run(faceID, func(t *testing.T) {
			asc, desc, err := s.Metrics(faceID, 12)
			if err != nil {
				t.Fatalf("Metrics: %v", err)
			}
			if !(asc > 0) || !(desc >= 0) {
				t.Errorf("Metrics = %v, %v, want ascent > 0 and descent >= 0", asc, desc)
			}
			for _, text := range []string{"Marigold", "x", "Ag (9)"} {
				runs := mustShape(t, s, shape.Input{Text: text, FaceID: faceID, SizePt: 12, Dir: shape.LTR})
				for i, r := range runs {
					if r.AscentMM != asc || r.DescentMM != desc {
						t.Errorf("Shape(%q) run %d: ascent %v, descent %v, Metrics gives %v, %v", text, i, r.AscentMM, r.DescentMM, asc, desc)
					}
				}
			}
			asc2, desc2, err := s.Metrics(faceID, 24)
			if err != nil {
				t.Fatalf("Metrics at 24 pt: %v", err)
			}
			if !near(asc2, 2*asc) || !near(desc2, 2*desc) {
				t.Errorf("Metrics at 24 pt = %v, %v, want twice %v, %v", asc2, desc2, asc, desc)
			}
			again, againDesc, err := s.Metrics(faceID, 12)
			if err != nil || again != asc || againDesc != desc {
				t.Errorf("a second call gave %v, %v, %v, want %v, %v", again, againDesc, err, asc, desc)
			}
		})
	}

	errs := []struct {
		name   string
		faceID string
		size   float64
		want   error
	}{
		{"size 0", tiro, 0, shape.ErrInput},
		{"size -1", tiro, -1, shape.ErrInput},
		{"size NaN", tiro, math.NaN(), shape.ErrInput},
		{"size +Inf", tiro, math.Inf(1), shape.ErrInput},
		{"size -Inf", tiro, math.Inf(-1), shape.ErrInput},
		{"size above MaxSizePt", tiro, shape.MaxSizePt + 1, shape.ErrInput},
		{"unknown face", "nope", 12, font.ErrUnknownFace},
		{"empty face id", "", 12, font.ErrUnknownFace},
		{"the size is checked first", "nope", 0, shape.ErrInput},
	}
	for _, tt := range errs {
		t.Run(tt.name, func(t *testing.T) {
			asc, desc, err := s.Metrics(tt.faceID, tt.size)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want one matching %v", err, tt.want)
			}
			if asc != 0 || desc != 0 {
				t.Errorf("Metrics = %v, %v on error, want 0, 0", asc, desc)
			}
		})
	}
}

// AC-06-8: TrackingEm widens a run by the tracking amount once per cluster
// boundary and leaves clusters intact.
func TestShapeTracking(t *testing.T) {
	s := shaper(t)
	const sizePt = 10
	texts := []struct {
		name     string
		text     string
		faceID   string
		fallback []string
		lang     string
		runs     int
	}{
		{"latin word", "Marigold", cormorant, nil, "en", 1},
		{"conjunct and vowel sign", conjunct + kaI, tiro, nil, "bn", 1},
		{"two runs", "Hi " + ka + ka, cormorant, []string{tiro}, "", 2},
	}
	for _, tx := range texts {
		for _, tracking := range []float64{0.1, -0.02} {
			t.Run(fmt.Sprintf("%s/%v", tx.name, tracking), func(t *testing.T) {
				in := shape.Input{Text: tx.text, FaceID: tx.faceID, Fallback: tx.fallback, SizePt: sizePt, Lang: tx.lang, Dir: shape.LTR}
				base := mustShape(t, s, in)
				in.TrackingEm = tracking
				tracked := mustShape(t, s, in)
				if len(base) != tx.runs || len(tracked) != tx.runs {
					t.Fatalf("%d runs without tracking, %d with, want %d", len(base), len(tracked), tx.runs)
				}
				checkRuns(t, tx.text, tracked)
				n := totalClusters(base)
				if n < 2 {
					t.Fatalf("the text has %d clusters, the row needs several", n)
				}
				step := sizePt * tracking * mmPerPt

				for ri := range tracked {
					tr, br := tracked[ri], base[ri]
					if len(tr.Glyphs) != len(br.Glyphs) {
						t.Fatalf("run %d: %d glyphs with tracking, %d without", ri, len(tr.Glyphs), len(br.Glyphs))
					}
					if tr.Start != br.Start || tr.End != br.End || tr.Script != br.Script || tr.FaceID != br.FaceID ||
						tr.Dir != br.Dir || tr.AscentMM != br.AscentMM || tr.DescentMM != br.DescentMM {
						t.Errorf("run %d: tracking changed more than advances", ri)
					}
					lastRun := ri == len(tracked)-1
					lastCluster := tr.Glyphs[len(tr.Glyphs)-1].Cluster
					for gi, g := range tr.Glyphs {
						b := br.Glyphs[gi]
						if g.ID != b.ID || g.Cluster != b.Cluster || g.XOffset != b.XOffset || g.YOffset != b.YOffset || g.YAdvance != b.YAdvance {
							t.Errorf("run %d glyph %d: %+v with tracking, %+v without", ri, gi, g, b)
						}
						endsCluster := gi == len(tr.Glyphs)-1 || tr.Glyphs[gi+1].Cluster != g.Cluster
						final := lastRun && g.Cluster == lastCluster
						switch {
						case endsCluster && !final:
							if !near(g.XAdvance, b.XAdvance+step) {
								t.Errorf("run %d glyph %d ends a cluster: XAdvance %v, want %v + %v", ri, gi, g.XAdvance, b.XAdvance, step)
							}
						default:
							if g.XAdvance != b.XAdvance {
								t.Errorf("run %d glyph %d: XAdvance %v, want the untracked %v", ri, gi, g.XAdvance, b.XAdvance)
							}
						}
					}
					boundaries := clusterCount(br)
					if lastRun {
						boundaries--
					}
					if want := br.AdvanceMM + float64(boundaries)*step; !near(tr.AdvanceMM, want) {
						t.Errorf("run %d: AdvanceMM = %v, want %v (%d cluster boundaries)", ri, tr.AdvanceMM, want, boundaries)
					}
				}
				if got, want := totalAdvance(tracked)-totalAdvance(base), float64(n-1)*step; !near(got, want) {
					t.Errorf("the advance grew by %v, want (%d - 1) x %v = %v", got, n, step, want)
				}
			})
		}
	}

	t.Run("a single cluster is unchanged", func(t *testing.T) {
		in := shape.Input{Text: conjunct, FaceID: tiro, SizePt: sizePt, Lang: "bn", Dir: shape.LTR}
		base := mustShape(t, s, in)
		if totalClusters(base) != 1 {
			t.Fatalf("KA VIRAMA SSA has %d clusters, want 1", totalClusters(base))
		}
		for _, tracking := range []float64{0.1, -0.02} {
			in.TrackingEm = tracking
			if tracked := mustShape(t, s, in); !reflect.DeepEqual(tracked, base) {
				t.Errorf("tracking %v changed a single-cluster result:\n got %+v\nwant %+v", tracking, tracked, base)
			}
		}
	})
}

// AC-06-7: shaping one input from many goroutines at once gives identical runs
// every time, also from a shaper over a second load of the fonts.
func TestShapeConcurrent(t *testing.T) {
	s := shaper(t)
	in := shape.Input{
		Text:       "Hi " + conjunct + kaI + " and " + ka + aakar + " again",
		FaceID:     cormorant,
		Fallback:   []string{tiro},
		SizePt:     14,
		Lang:       "bn",
		Dir:        shape.LTR,
		TrackingEm: 0.05,
	}
	ref := mustShape(t, s, in)
	if len(ref) < 2 {
		t.Fatalf("the reference has %d runs, want several", len(ref))
	}
	checkRuns(t, in.Text, ref)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			<-start
			for range 50 {
				got, err := s.Shape(in)
				if err != nil {
					t.Errorf("Shape: %v", err)
					return
				}
				if !reflect.DeepEqual(got, ref) {
					t.Error("a concurrent Shape differs from the reference")
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()

	other := shaper(t)
	if got := mustShape(t, other, in); !reflect.DeepEqual(got, ref) {
		t.Error("a shaper over a second font.Load gives different runs")
	}
}

// AC-06-7: every call returns freshly allocated runs: a caller that modifies
// them does not change the next result (B37).
func TestShapeReturnsFreshRuns(t *testing.T) {
	s := shaper(t)
	in := shape.Input{Text: "Hi " + ka + ka, FaceID: cormorant, Fallback: []string{tiro}, SizePt: 12, Dir: shape.LTR}
	ref := mustShape(t, s, in)
	scratch := mustShape(t, s, in)
	if !reflect.DeepEqual(scratch, ref) {
		t.Fatal("two calls with one input differ")
	}
	for i := range scratch {
		scratch[i].FaceID = "changed"
		scratch[i].AdvanceMM = -1
		for j := range scratch[i].Glyphs {
			scratch[i].Glyphs[j] = shape.Glyph{ID: 0xffff, Cluster: -1, XAdvance: -1}
		}
	}
	slices.Reverse(scratch)
	if got := mustShape(t, s, in); !reflect.DeepEqual(got, ref) {
		t.Error("modifying returned runs changed the result of the next call")
	}
}

// AC-06-17: Shape never panics on arbitrary text; it fails with ErrInput
// exactly for the texts B15 refuses and otherwise only with ErrNoFace; no error
// text holds the input; on success every cluster lies inside its run's range.
func FuzzShape(f *testing.F) {
	for _, seed := range fuzzSeeds() {
		f.Add(seed)
	}
	s := shaper(f)
	f.Fuzz(func(t *testing.T, text string) {
		in := shape.Input{Text: text, FaceID: tiro, Fallback: []string{cormorant}, SizePt: 10, Dir: shape.LTR}
		runs, err := s.Shape(in)
		if err != nil {
			if runs != nil {
				t.Errorf("runs = %+v with an error", runs)
			}
			checkErrorText(t, err, text)
			switch {
			case errors.Is(err, shape.ErrInput):
				if !refused(text) {
					t.Errorf("Shape(%+q) gave ErrInput for a text B15 accepts: %v", text, err)
				}
			case errors.Is(err, shape.ErrNoFace):
				if refused(text) {
					t.Errorf("Shape(%+q) gave ErrNoFace for a text B15 refuses", text)
				}
				var nf *shape.NoFaceError
				if !errors.As(err, &nf) {
					t.Fatalf("errors.As finds no *shape.NoFaceError in %v", err)
				}
				if nf.Script == "Beng" || nf.Script == "Latn" || nf.Script == shape.ScriptCommon {
					t.Errorf("NoFaceError names the script %s, which a candidate covers", nf.Script)
				}
				if !strings.ContainsRune(text, nf.CodePoint) {
					t.Errorf("NoFaceError names U+%04X, which is not in the text", nf.CodePoint)
				}
				if want := fmt.Sprintf("shape: no face covers the text: script %s, U+%04X", nf.Script, nf.CodePoint); err.Error() != want {
					t.Errorf("message = %q, want %q", err.Error(), want)
				}
			default:
				t.Fatalf("error %v matches neither shape.ErrInput nor shape.ErrNoFace", err)
			}
			return
		}
		if refused(text) {
			t.Fatalf("Shape(%+q) accepted a text B15 refuses", text)
		}
		if text == "" {
			if len(runs) != 0 {
				t.Errorf("runs of the empty text = %+v", runs)
			}
			return
		}
		checkRuns(t, text, runs)
		for i, r := range runs {
			if r.SizePt != 10 {
				t.Errorf("run %d: SizePt = %v", i, r.SizePt)
			}
			if r.FaceID != tiro && r.FaceID != cormorant {
				t.Errorf("run %d: FaceID = %q, not a candidate", i, r.FaceID)
			}
		}
	})
}
