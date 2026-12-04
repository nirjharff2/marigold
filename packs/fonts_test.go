package packs_test

import (
	"bytes"
	"encoding/json/v2"
	"io/fs"
	"strings"
	"testing"

	"marigold/packs"
)

// manifest is the loosest shape the font manifest must decode into.
type manifest struct {
	Faces []map[string]any `json:"faces"`
}

func fontsFS(t *testing.T) fs.FS {
	t.Helper()
	fsys := packs.Fonts()
	if fsys == nil {
		t.Fatal("packs.Fonts() returned a nil file system")
	}
	return fsys
}

func readManifest(t *testing.T) manifest {
	t.Helper()
	data, err := fs.ReadFile(fontsFS(t), "MANIFEST.json")
	if err != nil {
		t.Fatalf("read MANIFEST.json from packs.Fonts(): %v", err)
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode MANIFEST.json: %v", err)
	}
	return m
}

func stringMember(t *testing.T, face map[string]any, key string) string {
	t.Helper()
	s, ok := face[key].(string)
	if !ok || s == "" {
		t.Fatalf("face %v: member %q is not a non-empty string", face["id"], key)
	}
	return s
}

// AC-06-1: the embedded fonts tree has MANIFEST.json at its root, the manifest
// lists at least three faces, and every font and licence file it names exists.
func TestFontsFS(t *testing.T) {
	m := readManifest(t)
	if len(m.Faces) < 3 {
		t.Fatalf("manifest lists %d faces, want at least 3", len(m.Faces))
	}
	fsys := fontsFS(t)
	for _, face := range m.Faces {
		for _, key := range []string{"file", "license_file"} {
			name := stringMember(t, face, key)
			info, err := fs.Stat(fsys, name)
			if err != nil {
				t.Errorf("face %v: %s %q: %v", face["id"], key, name, err)
				continue
			}
			if !info.Mode().IsRegular() || info.Size() == 0 {
				t.Errorf("face %v: %s %q is not a non-empty regular file", face["id"], key, name)
			}
		}
	}
}

// AC-06-1: Fonts returns an equivalent sub-tree on each call, and it is the
// directory fonts of FS.
func TestFontsIsSubTreeOfFS(t *testing.T) {
	first, err := fs.ReadFile(fontsFS(t), "MANIFEST.json")
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	second, err := fs.ReadFile(fontsFS(t), "MANIFEST.json")
	if err != nil {
		t.Fatalf("second read: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Error("two calls of Fonts() gave different manifests")
	}
	whole, err := fs.ReadFile(packs.FS, "fonts/MANIFEST.json")
	if err != nil {
		t.Fatalf("read fonts/MANIFEST.json from packs.FS: %v", err)
	}
	if !bytes.Equal(first, whole) {
		t.Error("Fonts() is not the fonts directory of FS")
	}
}

// AC-06-2: the three required faces are listed, each under OFL-1.1 with its
// licence text shipped next to the font.
func TestFontsLicenceTexts(t *testing.T) {
	m := readManifest(t)
	fsys := fontsFS(t)
	seen := map[string]bool{}
	for _, face := range m.Faces {
		id := stringMember(t, face, "id")
		seen[id] = true
		if got := stringMember(t, face, "license"); got != "OFL-1.1" {
			t.Errorf("face %s: license %q, want OFL-1.1", id, got)
		}
		text, err := fs.ReadFile(fsys, stringMember(t, face, "license_file"))
		if err != nil {
			t.Errorf("face %s: read licence: %v", id, err)
			continue
		}
		if !strings.Contains(string(text), "SIL OPEN FONT LICENSE") {
			t.Errorf("face %s: licence file does not hold the OFL text", id)
		}
	}
	for _, id := range []string{"tiro-bangla-regular", "cormorant-garamond-regular", "cormorant-garamond-italic"} {
		if !seen[id] {
			t.Errorf("manifest does not list the face %s", id)
		}
	}
}
