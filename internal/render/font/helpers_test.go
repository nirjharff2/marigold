package font_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"marigold/internal/render/font"
	"marigold/packs"
)

// The faces every build of the packs must carry.
const (
	tiroID            = "tiro-bangla-regular"
	cormorantID       = "cormorant-garamond-regular"
	cormorantItalicID = "cormorant-garamond-italic"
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

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fixture is an in-memory fonts tree with one valid face, built from a real
// embedded face. A test mutates it and then calls load.
type fixture struct {
	fsys       fstest.MapFS
	faces      []font.Face
	raw        []byte // when not nil, the manifest bytes, written as they are
	noManifest bool

	fontBytes    []byte
	licenceBytes []byte
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	real, ok := registry(t).Face(tiroID)
	if !ok || real == nil {
		t.Fatalf("embedded registry has no face %s", tiroID)
	}
	fontBytes, err := fs.ReadFile(packs.Fonts(), real.File)
	if err != nil {
		t.Fatalf("read %s: %v", real.File, err)
	}
	licenceBytes, err := fs.ReadFile(packs.Fonts(), real.LicenseFile)
	if err != nil {
		t.Fatalf("read %s: %v", real.LicenseFile, err)
	}
	face := *real
	face.Scripts = slices.Clone(real.Scripts)
	face.ReservedNames = slices.Clone(real.ReservedNames)
	face.SHA256 = sha256Hex(fontBytes)
	return &fixture{
		fsys: fstest.MapFS{
			face.File:        {Data: fontBytes},
			face.LicenseFile: {Data: licenceBytes},
		},
		faces:        []font.Face{face},
		fontBytes:    fontBytes,
		licenceBytes: licenceBytes,
	}
}

// addCopy adds a second valid entry: the same font bytes under another path,
// sharing the licence file of the first entry.
func (fx *fixture) addCopy(id string) {
	c := fx.faces[0]
	c.ID = id
	c.File = "copy/Copy-Regular.ttf"
	c.Scripts = slices.Clone(c.Scripts)
	c.ReservedNames = slices.Clone(c.ReservedNames)
	fx.fsys[c.File] = &fstest.MapFile{Data: fx.fontBytes}
	fx.faces = append(fx.faces, c)
}

// manifest returns the manifest bytes of the fixture's faces.
func (fx *fixture) manifest(t *testing.T) []byte {
	t.Helper()
	data, err := json.Marshal(struct {
		Faces []font.Face `json:"faces"`
	}{fx.faces})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return data
}

// build writes the manifest into the tree and returns the tree.
func (fx *fixture) build(t *testing.T) fstest.MapFS {
	t.Helper()
	if fx.noManifest {
		delete(fx.fsys, font.ManifestName)
		return fx.fsys
	}
	data := fx.raw
	if data == nil {
		data = fx.manifest(t)
	}
	fx.fsys[font.ManifestName] = &fstest.MapFile{Data: data}
	return fx.fsys
}

func (fx *fixture) load(t *testing.T) (*font.Registry, error) {
	t.Helper()
	return font.Load(fx.build(t))
}

// faceJSON returns one face as a JSON object.
func faceJSON(t *testing.T, face font.Face) []byte {
	t.Helper()
	data, err := json.Marshal(face)
	if err != nil {
		t.Fatalf("marshal face: %v", err)
	}
	return data
}

// withMember returns the face as a JSON object with one member set to value,
// whatever its type.
func withMember(t *testing.T, face font.Face, key string, value any) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(faceJSON(t, face), &m); err != nil {
		t.Fatalf("decode face: %v", err)
	}
	m[key] = value
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal face: %v", err)
	}
	return data
}

// manifestOf wraps face objects into a manifest.
func manifestOf(faces ...[]byte) []byte {
	return slices.Concat([]byte(`{"faces":[`), bytes.Join(faces, []byte(",")), []byte(`]}`))
}

func ids(faces []*font.Face) []string {
	out := make([]string, 0, len(faces))
	for _, f := range faces {
		if f == nil {
			out = append(out, "<nil>")
			continue
		}
		out = append(out, f.ID)
	}
	return out
}
