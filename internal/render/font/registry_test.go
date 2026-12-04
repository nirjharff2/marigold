package font_test

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"

	gotext "github.com/go-text/typesetting/font"

	"marigold/internal/render/font"
	"marigold/packs"
)

// AC-06-2: the three required faces are present with the scripts and style of
// B14, each licensed OFL-1.1 with its licence text in the repository, and
// ForScript finds them.
func TestRequiredFaces(t *testing.T) {
	reg := registry(t)
	tests := []struct {
		id      string
		scripts []string
		style   string
	}{
		{tiroID, []string{"Beng", "Latn"}, "regular"},
		{cormorantID, []string{"Latn"}, "regular"},
		{cormorantItalicID, []string{"Latn"}, "italic"},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			f, ok := reg.Face(tt.id)
			if !ok || f == nil {
				t.Fatalf("Face(%q) not found", tt.id)
			}
			if f.ID != tt.id {
				t.Errorf("ID = %q, want %q", f.ID, tt.id)
			}
			if f.Family == "" {
				t.Error("Family is empty")
			}
			if !slices.Equal(f.Scripts, tt.scripts) {
				t.Errorf("Scripts = %v, want %v", f.Scripts, tt.scripts)
			}
			if f.Style != tt.style {
				t.Errorf("Style = %q, want %q", f.Style, tt.style)
			}
			if font.LicenseOFL != "OFL-1.1" {
				t.Errorf("font.LicenseOFL = %q, want OFL-1.1", font.LicenseOFL)
			}
			if f.License != "OFL-1.1" {
				t.Errorf("License = %q, want OFL-1.1", f.License)
			}
			if got := path.Base(f.LicenseFile); got != "OFL.txt" {
				t.Errorf("licence file is named %q, want OFL.txt", got)
			}
			if path.Dir(f.LicenseFile) != path.Dir(f.File) {
				t.Errorf("licence %q is not in the directory of %q", f.LicenseFile, f.File)
			}
			licence, err := fs.ReadFile(packs.Fonts(), f.LicenseFile)
			if err != nil {
				t.Fatalf("read licence: %v", err)
			}
			if len(licence) == 0 || !strings.Contains(string(licence), "SIL OPEN FONT LICENSE") {
				t.Error("the licence file does not hold the OFL text")
			}
			if !strings.HasPrefix(f.Source, "https://github.com/google/fonts/") &&
				!strings.HasPrefix(f.Source, "https://raw.githubusercontent.com/google/fonts/") {
				t.Errorf("Source %q is not under the google/fonts repository", f.Source)
			}
			data, err := fs.ReadFile(packs.Fonts(), f.File)
			if err != nil {
				t.Fatalf("read font: %v", err)
			}
			if got := sha256Hex(data); f.SHA256 != got {
				t.Errorf("SHA256 = %s, the file hashes to %s", f.SHA256, got)
			}
		})
	}

	latn := ids(reg.ForScript("Latn"))
	beng := ids(reg.ForScript("Beng"))
	if len(latn) == 0 || len(beng) == 0 {
		t.Fatalf("ForScript is empty: Latn %v, Beng %v", latn, beng)
	}
	for _, id := range []string{cormorantItalicID, cormorantID, tiroID} {
		if !slices.Contains(latn, id) {
			t.Errorf("ForScript(Latn) = %v, lacks %s", latn, id)
		}
	}
	if !slices.Contains(beng, tiroID) {
		t.Errorf("ForScript(Beng) = %v, lacks %s", beng, tiroID)
	}
	if slices.Contains(beng, cormorantID) || slices.Contains(beng, cormorantItalicID) {
		t.Errorf("ForScript(Beng) = %v holds a Latin-only face", beng)
	}
	if !slices.IsSorted(latn) || !slices.IsSorted(beng) {
		t.Errorf("ForScript is not sorted by id: Latn %v, Beng %v", latn, beng)
	}
	if len(reg.Faces()) == 3 {
		if want := []string{cormorantItalicID, cormorantID, tiroID}; !slices.Equal(latn, want) {
			t.Errorf("ForScript(Latn) = %v, want %v", latn, want)
		}
		if want := []string{tiroID}; !slices.Equal(beng, want) {
			t.Errorf("ForScript(Beng) = %v, want %v", beng, want)
		}
	}
	if got := reg.ForScript("Arab"); len(got) != 0 {
		t.Errorf("ForScript(Arab) = %v, want none", ids(got))
	}
}

// AC-06-12: Faces and ForScript are sorted by id and detached; Face reports
// unknown ids and returns one shared pointer; Parsed returns a distinct go-text
// face per call over one shared font, and ErrUnknownFace for an unknown id.
func TestRegistry(t *testing.T) {
	reg := registry(t)

	t.Run("Faces is sorted and detached", func(t *testing.T) {
		first := reg.Faces()
		want := ids(first)
		if len(want) < 3 {
			t.Fatalf("Faces() holds %d faces, want at least 3", len(want))
		}
		if !slices.IsSorted(want) {
			t.Errorf("Faces() is not in ascending order of ID: %v", want)
		}
		slices.Reverse(first)
		first[0] = nil
		if got := ids(reg.Faces()); !slices.Equal(got, want) {
			t.Errorf("after reordering the returned slice Faces() = %v, want %v", got, want)
		}
	})

	t.Run("ForScript is sorted, exact and detached", func(t *testing.T) {
		first := reg.ForScript("Latn")
		want := ids(first)
		if len(want) < 3 || !slices.IsSorted(want) {
			t.Fatalf("ForScript(Latn) = %v, want at least three ids in ascending order", want)
		}
		slices.Reverse(first)
		first[0] = nil
		if got := ids(reg.ForScript("Latn")); !slices.Equal(got, want) {
			t.Errorf("after reordering the returned slice ForScript(Latn) = %v, want %v", got, want)
		}
		for _, script := range []string{"latn", "LATN", "Lat", "", "Zyyy"} {
			if got := reg.ForScript(script); len(got) != 0 {
				t.Errorf("ForScript(%q) = %v, want none", script, ids(got))
			}
		}
	})

	t.Run("Face", func(t *testing.T) {
		if f, ok := reg.Face("nope"); f != nil || ok {
			t.Errorf("Face(nope) = %v, %v, want nil, false", f, ok)
		}
		if f, ok := reg.Face(""); f != nil || ok {
			t.Errorf("Face of the empty id = %v, %v, want nil, false", f, ok)
		}
		a, okA := reg.Face(tiroID)
		b, okB := reg.Face(tiroID)
		if !okA || !okB || a == nil {
			t.Fatalf("Face(%q) not found", tiroID)
		}
		if a != b {
			t.Error("two calls of Face with one id returned different pointers")
		}
		for _, f := range reg.Faces() {
			got, ok := reg.Face(f.ID)
			if !ok || got != f {
				t.Errorf("Face(%q) is not the entry Faces() returns", f.ID)
			}
		}
	})

	t.Run("Parsed", func(t *testing.T) {
		for _, id := range []string{tiroID, cormorantID, cormorantItalicID} {
			var a, b *gotext.Face
			a, err := reg.Parsed(id)
			if err != nil {
				t.Fatalf("Parsed(%q): %v", id, err)
			}
			b, err = reg.Parsed(id)
			if err != nil {
				t.Fatalf("Parsed(%q) again: %v", id, err)
			}
			if a == nil || b == nil {
				t.Fatalf("Parsed(%q) returned a nil face", id)
			}
			if a == b {
				t.Errorf("Parsed(%q) returned the same *Face twice", id)
			}
			if a.Font == nil || a.Font != b.Font {
				t.Errorf("Parsed(%q): the two faces do not share one font", id)
			}
		}
		tiro, _ := reg.Parsed(tiroID)
		cormorant, _ := reg.Parsed(cormorantID)
		if tiro != nil && cormorant != nil && tiro.Font == cormorant.Font {
			t.Error("two different faces share one font")
		}
		p, err := reg.Parsed("nope")
		if p != nil || !errors.Is(err, font.ErrUnknownFace) {
			t.Errorf("Parsed(nope) = %v, %v, want nil and font.ErrUnknownFace", p, err)
		}
	})

	t.Run("nil registry is empty", func(t *testing.T) {
		var r *font.Registry
		if f, ok := r.Face(tiroID); f != nil || ok {
			t.Errorf("Face = %v, %v, want nil, false", f, ok)
		}
		if got := r.Faces(); len(got) != 0 {
			t.Errorf("Faces() has length %d, want 0", len(got))
		}
		if got := r.ForScript("Latn"); len(got) != 0 {
			t.Errorf("ForScript(Latn) has length %d, want 0", len(got))
		}
		p, err := r.Parsed(tiroID)
		if p != nil || !errors.Is(err, font.ErrUnknownFace) {
			t.Errorf("Parsed = %v, %v, want nil and font.ErrUnknownFace", p, err)
		}
	})
}

// AC-06-12: the fields of a face equal the manifest's, with Scripts and
// ReservedNames in manifest order (B9).
func TestRegistryKeepsManifestFields(t *testing.T) {
	fx := newFixture(t)
	fx.faces[0].Scripts = []string{"Latn", "Beng"}
	fx.faces[0].ReservedNames = []string{"Zinnia", "Aster"}
	fx.addCopy("another-face")
	fx.faces[1].Style = "bold"
	fx.faces[1].Scripts = []string{"Beng"}
	fx.faces[1].ReservedNames = nil

	reg, err := fx.load(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, want := range fx.faces {
		got, ok := reg.Face(want.ID)
		if !ok || got == nil {
			t.Fatalf("Face(%q) not found", want.ID)
		}
		if got.ID != want.ID || got.Family != want.Family || got.Style != want.Style ||
			got.File != want.File || got.SHA256 != want.SHA256 || got.License != want.License ||
			got.LicenseFile != want.LicenseFile || got.Source != want.Source {
			t.Errorf("Face(%q) = %+v, want %+v", want.ID, *got, want)
		}
		if !slices.Equal(got.Scripts, want.Scripts) {
			t.Errorf("Face(%q).Scripts = %v, want %v", want.ID, got.Scripts, want.Scripts)
		}
		if !slices.Equal(got.ReservedNames, want.ReservedNames) {
			t.Errorf("Face(%q).ReservedNames = %v, want %v", want.ID, got.ReservedNames, want.ReservedNames)
		}
	}
	if got, want := ids(reg.Faces()), []string{"another-face", fx.faces[0].ID}; !slices.Equal(got, want) {
		t.Errorf("Faces() = %v, want %v", got, want)
	}
	if got, want := ids(reg.ForScript("Beng")), []string{"another-face", fx.faces[0].ID}; !slices.Equal(got, want) {
		t.Errorf("ForScript(Beng) = %v, want %v", got, want)
	}
	if got, want := ids(reg.ForScript("Latn")), []string{fx.faces[0].ID}; !slices.Equal(got, want) {
		t.Errorf("ForScript(Latn) = %v, want %v", got, want)
	}
}

// AC-06-12: every accessor is safe for concurrent use, and concurrent callers
// of Parsed each get a face of their own over the shared font (B12, B13).
func TestRegistryConcurrent(t *testing.T) {
	reg := registry(t)
	ref, err := reg.Parsed(tiroID)
	if err != nil {
		t.Fatalf("Parsed: %v", err)
	}
	wantIDs := ids(reg.Faces())

	const workers = 16
	parsed := make([]*gotext.Face, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			<-start
			for range 20 {
				if _, ok := reg.Face(tiroID); !ok {
					t.Errorf("Face(%q) not found", tiroID)
				}
				if got := ids(reg.Faces()); !slices.Equal(got, wantIDs) {
					t.Errorf("Faces() = %v, want %v", got, wantIDs)
				}
				if len(reg.ForScript("Beng")) == 0 {
					t.Error("ForScript(Beng) is empty")
				}
				p, err := reg.Parsed(tiroID)
				if err != nil || p == nil {
					t.Errorf("Parsed: %v, %v", p, err)
					return
				}
				parsed[i] = p
			}
		})
	}
	close(start)
	wg.Wait()

	seen := map[*gotext.Face]bool{ref: true}
	for _, p := range parsed {
		if p == nil {
			continue
		}
		if seen[p] {
			t.Error("two callers of Parsed received the same *Face")
		}
		seen[p] = true
		if p.Font != ref.Font {
			t.Error("a face of Parsed does not share the font parsed at Load")
		}
	}
}
