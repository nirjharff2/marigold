package font_test

import (
	"bytes"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"marigold/internal/render/font"
	"marigold/packs"
)

// rejectRow is one mutation of the valid one-face fixture that Load must refuse.
type rejectRow struct {
	name string
	edit func(t *testing.T, fx *fixture)
}

func runRejects(t *testing.T, rows []rejectRow) {
	t.Helper()
	// The control: the fixture the rows mutate is valid as it stands.
	if reg, err := newFixture(t).load(t); err != nil || reg == nil {
		t.Fatalf("control: the unmutated fixture must load, got registry %v, error %v", reg, err)
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			fx := newFixture(t)
			row.edit(t, fx)
			reg, err := fx.load(t)
			if !errors.Is(err, font.ErrManifest) {
				t.Errorf("error = %v, want one matching font.ErrManifest", err)
			}
			if reg != nil {
				t.Error("registry is not nil")
			}
		})
	}
}

// AC-06-1: font.Load succeeds on the embedded fonts.
func TestLoadEmbedded(t *testing.T) {
	reg, err := font.Load(packs.Fonts())
	if err != nil {
		t.Fatalf("font.Load(packs.Fonts()): %v", err)
	}
	if reg == nil {
		t.Fatal("nil registry with a nil error")
	}
	if n := len(reg.Faces()); n < 3 {
		t.Errorf("registry holds %d faces, want at least 3", n)
	}
}

// AC-06-1: an entry whose hash does not match its file, whose file is missing,
// or whose licence file is missing fails with ErrManifest and a nil registry.
func TestLoadRejects(t *testing.T) {
	runRejects(t, []rejectRow{
		{"one flipped hash digit", func(t *testing.T, fx *fixture) {
			h := []byte(fx.faces[0].SHA256)
			if h[0] == '0' {
				h[0] = '1'
			} else {
				h[0] = '0'
			}
			fx.faces[0].SHA256 = string(h)
		}},
		{"hash of other bytes", func(t *testing.T, fx *fixture) {
			fx.faces[0].SHA256 = sha256Hex(fx.licenceBytes)
		}},
		{"font file missing", func(t *testing.T, fx *fixture) {
			delete(fx.fsys, fx.faces[0].File)
		}},
		{"licence file missing", func(t *testing.T, fx *fixture) {
			delete(fx.fsys, fx.faces[0].LicenseFile)
		}},
	})
}

// AC-06-11: every malformed manifest of B4, every invalid entry of B5 and an
// unlisted font file (B6) is refused with ErrManifest and a nil registry.
func TestLoadManifestRules(t *testing.T) {
	setRaw := func(raw string) func(*testing.T, *fixture) {
		return func(_ *testing.T, fx *fixture) { fx.raw = []byte(raw) }
	}
	face := func(edit func(f *font.Face)) func(*testing.T, *fixture) {
		return func(_ *testing.T, fx *fixture) { edit(&fx.faces[0]) }
	}

	rows := []rejectRow{
		// B4: the manifest as a whole.
		{"no manifest", func(_ *testing.T, fx *fixture) { fx.noManifest = true }},
		{"manifest is a directory", func(_ *testing.T, fx *fixture) {
			fx.noManifest = true
			fx.fsys[font.ManifestName+"/inner.json"] = &fstest.MapFile{Data: []byte(`{}`)}
		}},
		{"empty manifest file", setRaw("")},
		{"malformed JSON", setRaw(`{"faces":[`)},
		{"top-level array", setRaw(`[]`)},
		{"top-level string", setRaw(`"faces"`)},
		{"top-level null", setRaw(`null`)},
		{"faces absent", setRaw(`{}`)},
		{"faces null", setRaw(`{"faces":null}`)},
		{"faces empty", setRaw(`{"faces":[]}`)},
		{"faces of the wrong type", setRaw(`{"faces":{}}`)},
		{"unknown top-level member", func(t *testing.T, fx *fixture) {
			m := fx.manifest(t)
			fx.raw = slices.Concat(m[:len(m)-1], []byte(`,"version":1}`))
		}},
		{"duplicate top-level member", func(t *testing.T, fx *fixture) {
			m := fx.manifest(t)
			fx.raw = slices.Concat(m[:len(m)-1], []byte(`,`), m[1:])
		}},
		{"unknown member in a face", func(t *testing.T, fx *fixture) {
			fx.raw = manifestOf(withMember(t, fx.faces[0], "weight", 400))
		}},
		{"duplicate member in a face", func(t *testing.T, fx *fixture) {
			obj := faceJSON(t, fx.faces[0])
			fx.raw = manifestOf(slices.Concat([]byte(`{"family":"Twice",`), obj[1:]))
		}},
		{"id of the wrong type", func(t *testing.T, fx *fixture) {
			fx.raw = manifestOf(withMember(t, fx.faces[0], "id", 7))
		}},
		{"scripts of the wrong type", func(t *testing.T, fx *fixture) {
			fx.raw = manifestOf(withMember(t, fx.faces[0], "scripts", "Beng"))
		}},
		{"invalid UTF-8", func(t *testing.T, fx *fixture) {
			m := fx.manifest(t)
			quoted := []byte(`"` + fx.faces[0].Family + `"`)
			bad := bytes.Replace(m, quoted, []byte("\"\xff\""), 1)
			if bytes.Equal(m, bad) {
				t.Fatal("fixture: the family was not found in the manifest")
			}
			fx.raw = bad
		}},
		{"trailing data", func(t *testing.T, fx *fixture) {
			fx.raw = slices.Concat(fx.manifest(t), []byte(` {}`))
		}},
		{"trailing garbage", func(t *testing.T, fx *fixture) {
			fx.raw = slices.Concat(fx.manifest(t), []byte("\nx"))
		}},

		// B5.1: id.
		{"id with an upper-case letter", face(func(f *font.Face) { f.ID = "Tiro" })},
		{"id with a double hyphen", face(func(f *font.Face) { f.ID = "a--b" })},
		{"id with a leading hyphen", face(func(f *font.Face) { f.ID = "-a" })},
		{"id with a trailing hyphen", face(func(f *font.Face) { f.ID = "a-" })},
		{"id with an underscore", face(func(f *font.Face) { f.ID = "tiro_bangla" })},
		{"empty id", face(func(f *font.Face) { f.ID = "" })},
		{"duplicate id", func(_ *testing.T, fx *fixture) { fx.addCopy(fx.faces[0].ID) }},
		// B5.2: family.
		{"empty family", face(func(f *font.Face) { f.Family = "" })},
		// B5.3: style.
		{"style oblique", face(func(f *font.Face) { f.Style = "oblique" })},
		{"style in upper case", face(func(f *font.Face) { f.Style = "Regular" })},
		{"empty style", face(func(f *font.Face) { f.Style = "" })},
		// B5.4: paths.
		{"file climbs out", face(func(f *font.Face) { f.File = "../x.ttf" })},
		{"file is rooted", face(func(f *font.Face) { f.File = "/x.ttf" })},
		{"file is dot", face(func(f *font.Face) { f.File = "." })},
		{"empty file", face(func(f *font.Face) { f.File = "" })},
		{"licence file climbs out", face(func(f *font.Face) { f.LicenseFile = "../OFL.txt" })},
		{"licence file is rooted", face(func(f *font.Face) { f.LicenseFile = "/OFL.txt" })},
		{"licence file is dot", face(func(f *font.Face) { f.LicenseFile = "." })},
		// B5.5: the font file.
		{"file not in the tree", face(func(f *font.Face) { f.File = "tiro-bangla/Absent.ttf" })},
		// B5.6: sha256.
		{"hash in upper case", func(t *testing.T, fx *fixture) {
			up := strings.ToUpper(fx.faces[0].SHA256)
			if up == fx.faces[0].SHA256 {
				// A digest without a letter has no upper-case form.
				up = "G" + up[1:]
			}
			fx.faces[0].SHA256 = up
		}},
		{"hash of 63 digits", face(func(f *font.Face) { f.SHA256 = f.SHA256[:63] })},
		{"hash of 65 digits", face(func(f *font.Face) { f.SHA256 += "0" })},
		{"empty hash", face(func(f *font.Face) { f.SHA256 = "" })},
		// B5.7: scripts.
		{"empty scripts", face(func(f *font.Face) { f.Scripts = []string{} })},
		{"script in lower case", face(func(f *font.Face) { f.Scripts = []string{"beng"} })},
		{"script in upper case", face(func(f *font.Face) { f.Scripts = []string{"BENG"} })},
		{"script of three letters", face(func(f *font.Face) { f.Scripts = []string{"Ben"} })},
		{"repeated script", face(func(f *font.Face) { f.Scripts = []string{"Beng", "Latn", "Beng"} })},
		// B5.8: licence.
		{"licence MIT", face(func(f *font.Face) { f.License = "MIT" })},
		{"empty licence", face(func(f *font.Face) { f.License = "" })},
		// B5.9: the licence file.
		{"empty licence file", func(_ *testing.T, fx *fixture) {
			fx.fsys[fx.faces[0].LicenseFile] = &fstest.MapFile{}
		}},
		{"licence file not in the tree", face(func(f *font.Face) { f.LicenseFile = "tiro-bangla/ABSENT.txt" })},
		// B5.10: source.
		{"source over http", face(func(f *font.Face) { f.Source = "http://github.com/google/fonts/x.ttf" })},
		{"source is a bare word", face(func(f *font.Face) { f.Source = "fonts" })},
		{"source without a scheme", face(func(f *font.Face) { f.Source = "//github.com/google/fonts/x.ttf" })},
		{"source without a host", face(func(f *font.Face) { f.Source = "https:///google/fonts/x.ttf" })},
		{"empty source", face(func(f *font.Face) { f.Source = "" })},
		// B5.11: reserved names.
		{"empty reserved name", face(func(f *font.Face) { f.ReservedNames = []string{"Tiro", ""} })},
		// B5.12: the font does not parse.
		{"font of 100 zero bytes with its correct hash", func(_ *testing.T, fx *fixture) {
			junk := make([]byte, 100)
			fx.fsys[fx.faces[0].File] = &fstest.MapFile{Data: junk}
			fx.faces[0].SHA256 = sha256Hex(junk)
		}},
		{"font of text bytes with its correct hash", func(_ *testing.T, fx *fixture) {
			junk := []byte("this is not a font file")
			fx.fsys[fx.faces[0].File] = &fstest.MapFile{Data: junk}
			fx.faces[0].SHA256 = sha256Hex(junk)
		}},

		// B6: every font file is listed, and listed once.
		{"unlisted Stray.TTF", func(_ *testing.T, fx *fixture) {
			fx.fsys["tiro-bangla/Stray.TTF"] = &fstest.MapFile{Data: fx.fontBytes}
		}},
		{"unlisted stray.ttf in another directory", func(_ *testing.T, fx *fixture) {
			fx.fsys["extra/deep/stray.ttf"] = &fstest.MapFile{Data: fx.fontBytes}
		}},
		{"unlisted Stray.Otf at the root", func(_ *testing.T, fx *fixture) {
			fx.fsys["Stray.Otf"] = &fstest.MapFile{Data: fx.fontBytes}
		}},
		{"two entries naming one file", func(_ *testing.T, fx *fixture) {
			second := fx.faces[0]
			second.ID = "second-face"
			fx.faces = append(fx.faces, second)
		}},
	}
	runRejects(t, rows)

	t.Run("nil file system", func(t *testing.T) {
		reg, err := font.Load(nil)
		if !errors.Is(err, font.ErrManifest) {
			t.Errorf("error = %v, want one matching font.ErrManifest", err)
		}
		if reg != nil {
			t.Error("registry is not nil")
		}
	})
}

// AC-06-11: what the rules do not forbid loads: whitespace after the object,
// two entries sharing one licence file, and a file that is not a font.
func TestLoadAccepts(t *testing.T) {
	tests := []struct {
		name      string
		edit      func(t *testing.T, fx *fixture)
		wantFaces int
	}{
		{"whitespace after the object", func(t *testing.T, fx *fixture) {
			fx.raw = slices.Concat([]byte(" \n"), fx.manifest(t), []byte("\n \t\r\n"))
		}, 1},
		{"two entries share a licence file", func(_ *testing.T, fx *fixture) { fx.addCopy("second-face") }, 2},
		{"an unlisted file that is not a font", func(_ *testing.T, fx *fixture) {
			fx.fsys["extra/notes.txt"] = &fstest.MapFile{Data: []byte("notes")}
		}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFixture(t)
			tt.edit(t, fx)
			reg, err := fx.load(t)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if reg == nil {
				t.Fatal("nil registry with a nil error")
			}
			if got := len(reg.Faces()); got != tt.wantFaces {
				t.Errorf("registry holds %d faces, want %d", got, tt.wantFaces)
			}
		})
	}
}

// countingFS counts every Open. It hides the optional interfaces of the tree
// it wraps, so every access goes through Open.
type countingFS struct {
	inner fs.FS
	opens *atomic.Int64
}

func (c countingFS) Open(name string) (fs.File, error) {
	c.opens.Add(1)
	return c.inner.Open(name)
}

// AC-06-12: the registry is complete after Load: no accessor goes back to the
// file system (B7).
func TestRegistryDoesNotReadAfterLoad(t *testing.T) {
	fx := newFixture(t)
	var opens atomic.Int64
	reg, err := font.Load(countingFS{inner: fx.build(t), opens: &opens})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if opens.Load() == 0 {
		t.Fatal("Load did not read the file system it was given")
	}
	before := opens.Load()

	id := fx.faces[0].ID
	if _, ok := reg.Face(id); !ok {
		t.Errorf("Face(%q) not found", id)
	}
	_ = reg.Faces()
	_ = reg.ForScript("Beng")
	for range 3 {
		if _, err := reg.Parsed(id); err != nil {
			t.Errorf("Parsed(%q): %v", id, err)
		}
	}
	if after := opens.Load(); after != before {
		t.Errorf("the accessors opened %d files after Load", after-before)
	}
}
