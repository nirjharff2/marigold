package shape_test

import (
	"cmp"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"marigold/internal/render/shape"
)

// AC-06-13: Itemize resolves weak characters to the neighbouring script,
// returns the items of B20, and orders a right-to-left item after a
// left-to-right one.
func TestItemize(t *testing.T) {
	ltr, rtl := shape.LTR, shape.RTL
	tests := []struct {
		name string
		text string
		dir  shape.Direction
		want []shape.Item
	}{
		{"latin word", "Hello", ltr, []shape.Item{{0, 5, "Latn", ltr}}},
		{"digits and punctuation are common", "12 — 3", ltr, []shape.Item{{0, 8, "Zyyy", ltr}}},
		{"a single space is common", " ", ltr, []shape.Item{{0, 1, "Zyyy", ltr}}},
		{"ScriptCommon is Zyyy", "7", ltr, []shape.Item{{0, 1, shape.ScriptCommon, ltr}}},
		{"a space joins the script before it", ka + ka + " " + "Hi", ltr,
			[]shape.Item{{0, 7, "Beng", ltr}, {7, 9, "Latn", ltr}}},
		{"a trailing space of the first script", "Hi " + ka, ltr,
			[]shape.Item{{0, 3, "Latn", ltr}, {3, 6, "Beng", ltr}}},
		{"a leading space takes the first real script", " " + ka, ltr, []shape.Item{{0, 4, "Beng", ltr}}},
		{"alternating scripts", "a" + ka + "b" + ka, ltr,
			[]shape.Item{{0, 1, "Latn", ltr}, {1, 4, "Beng", ltr}, {4, 5, "Latn", ltr}, {5, 8, "Beng", ltr}}},
		{"a conjunct is one item", conjunct, ltr, []shape.Item{{0, 9, "Beng", ltr}}},
		{"a joiner never starts an item", "a‍" + ka, ltr,
			[]shape.Item{{0, 4, "Latn", ltr}, {4, 7, "Beng", ltr}}},
		{"a non-joiner never starts an item", ka + "‌" + ka, ltr, []shape.Item{{0, 9, "Beng", ltr}}},
		{"hebrew after latin", "abc " + hebrew, ltr,
			[]shape.Item{{0, 4, "Latn", ltr}, {4, 10, "Hebr", rtl}}},
		// The first strong character decides the paragraph: a text without a
		// right-to-left character is left to right for either direction.
		{"latin word in an RTL paragraph", "Hello", rtl, []shape.Item{{0, 5, "Latn", ltr}}},
		{"two scripts in an RTL paragraph", "Hi " + ka, rtl,
			[]shape.Item{{0, 3, "Latn", ltr}, {3, 6, "Beng", ltr}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := shape.Itemize(tt.text, tt.dir)
			if err != nil {
				t.Fatalf("Itemize: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Itemize(%+q) = %+v, want %+v", tt.text, got, tt.want)
			}
		})
	}
}

// AC-06-13: Itemize rejects invalid UTF-8, control characters, line and
// paragraph separators, an invalid direction and an over-long text with
// ErrInput and a nil slice.
func TestItemizeRejects(t *testing.T) {
	tests := []struct {
		name string
		text string
		dir  shape.Direction
	}{
		{"invalid UTF-8", "\xff", shape.LTR},
		{"truncated UTF-8", "a\xe0\xa6", shape.LTR},
		{"tab", "a\tb", shape.LTR},
		{"line feed", "a\nb", shape.LTR},
		{"carriage return", "a\rb", shape.LTR},
		{"NUL", "a\x00b", shape.LTR},
		{"DEL", "a\x7fb", shape.LTR},
		{"next line U+0085", "a\u0085b", shape.LTR},
		{"line separator U+2028", "a b", shape.LTR},
		{"paragraph separator U+2029", "a b", shape.RTL},
		{"direction 7", "abc", shape.Direction(7)},
		{"direction -1", "abc", shape.Direction(-1)},
		{"one byte too long", strings.Repeat("a", shape.MaxTextBytes+1), shape.LTR},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := shape.Itemize(tt.text, tt.dir)
			if !errors.Is(err, shape.ErrInput) {
				t.Errorf("error = %v, want one matching shape.ErrInput", err)
			}
			if got != nil {
				t.Errorf("items = %+v, want nil", got)
			}
			if err != nil {
				checkErrorText(t, err, tt.text)
			}
		})
	}
}

// AC-06-13: the empty text gives no item, and a text of exactly MaxTextBytes
// is accepted.
func TestItemizeLimits(t *testing.T) {
	if shape.MaxTextBytes != 65536 {
		t.Fatalf("MaxTextBytes = %d, want 65536", shape.MaxTextBytes)
	}
	for _, dir := range []shape.Direction{shape.LTR, shape.RTL} {
		got, err := shape.Itemize("", dir)
		if err != nil || len(got) != 0 {
			t.Errorf("Itemize of the empty text, dir %d = %+v, %v, want no item and no error", dir, got, err)
		}
	}
	got, err := shape.Itemize(strings.Repeat("a", shape.MaxTextBytes), shape.LTR)
	if err != nil {
		t.Fatalf("Itemize of MaxTextBytes bytes: %v", err)
	}
	if want := []shape.Item{{0, shape.MaxTextBytes, "Latn", shape.LTR}}; !slices.Equal(got, want) {
		t.Errorf("Itemize of MaxTextBytes bytes = %+v, want %+v", got, want)
	}
}

// AC-06-13: Itemize is a pure function, safe for concurrent use (B21).
func TestItemizeConcurrent(t *testing.T) {
	text := conjunct + kaI + " Hi " + ka + " abc " + hebrew
	ref, err := shape.Itemize(text, shape.LTR)
	if err != nil {
		t.Fatalf("Itemize: %v", err)
	}
	if len(ref) == 0 {
		t.Fatal("no items")
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			<-start
			for range 50 {
				got, err := shape.Itemize(text, shape.LTR)
				if err != nil || !reflect.DeepEqual(got, ref) {
					t.Errorf("Itemize = %+v, %v, want %+v", got, err, ref)
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()
}

// AC-06-17: Itemize never panics on arbitrary text; it fails exactly for the
// texts B15 refuses, only with ErrInput, and its error never holds the input;
// on success the items are disjoint and cover the text.
func FuzzItemize(f *testing.F) {
	for _, seed := range fuzzSeeds() {
		f.Add(seed, false)
		f.Add(seed, true)
	}
	f.Fuzz(func(t *testing.T, text string, rightToLeft bool) {
		dir := shape.LTR
		if rightToLeft {
			dir = shape.RTL
		}
		items, err := shape.Itemize(text, dir)
		if err != nil {
			if !errors.Is(err, shape.ErrInput) {
				t.Fatalf("error %v does not match shape.ErrInput", err)
			}
			if items != nil {
				t.Errorf("items = %+v with an error", items)
			}
			if !refused(text) {
				t.Errorf("Itemize(%+q) failed for a text B15 accepts: %v", text, err)
			}
			checkErrorText(t, err, text)
			return
		}
		if refused(text) {
			t.Fatalf("Itemize(%+q) accepted a text B15 refuses", text)
		}
		if text == "" {
			if len(items) != 0 {
				t.Errorf("items of the empty text = %+v", items)
			}
			return
		}
		for i, it := range items {
			if it.Start < 0 || it.End > len(text) || it.Start >= it.End {
				t.Fatalf("item %d: range [%d,%d) in a text of %d bytes", i, it.Start, it.End, len(text))
			}
			if !utf8.RuneStart(text[it.Start]) || (it.End < len(text) && !utf8.RuneStart(text[it.End])) {
				t.Errorf("item %d: range [%d,%d) is not on UTF-8 boundaries", i, it.Start, it.End)
			}
			if it.Dir != shape.LTR && it.Dir != shape.RTL {
				t.Errorf("item %d: Dir = %d", i, it.Dir)
			}
			if len(it.Script) != 4 {
				t.Errorf("item %d: Script = %q, want a four-letter code", i, it.Script)
			}
		}
		sorted := slices.Clone(items)
		slices.SortFunc(sorted, func(a, b shape.Item) int { return cmp.Compare(a.Start, b.Start) })
		pos := 0
		for _, it := range sorted {
			if it.Start != pos {
				t.Fatalf("items leave a gap or overlap at byte %d: %+v", pos, items)
			}
			pos = it.End
		}
		if pos != len(text) {
			t.Errorf("items end at byte %d of %d", pos, len(text))
		}
		again, err := shape.Itemize(text, dir)
		if err != nil || !slices.Equal(again, items) {
			t.Errorf("a second call gave %+v, %v, want %+v", again, err, items)
		}
	})
}
