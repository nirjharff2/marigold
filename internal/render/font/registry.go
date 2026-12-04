// Package font is the registry of the faces that ship in the repository: it
// verifies the manifest, the hashes and the licences, and parses each font once.
package font

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"slices"
	"strings"

	gotext "github.com/go-text/typesetting/font"
)

// ManifestName is the path of the manifest inside the file system given to Load.
const ManifestName = "MANIFEST.json"

// LicenseOFL is the only licence a face may carry: the SPDX identifier of the
// SIL Open Font License 1.1.
const LicenseOFL = "OFL-1.1"

var (
	// ErrManifest is returned by Load for a missing or malformed manifest, an
	// invalid entry, a hash mismatch, a missing font or licence file, a font that
	// does not parse, or a font file the manifest does not list.
	ErrManifest = errors.New("font: invalid manifest")
	// ErrUnknownFace is returned when a face id is not in the registry.
	ErrUnknownFace = errors.New("font: unknown face")
)

// Face is one entry of the manifest. Paths are slash-separated and relative to
// the directory of the manifest. A Face returned by a Registry is shared and
// must not be modified.
type Face struct {
	ID            string   `json:"id"` // e.g. "tiro-bangla-regular"
	Family        string   `json:"family"`
	Style         string   `json:"style"` // regular | italic | bold
	File          string   `json:"file"`
	SHA256        string   `json:"sha256"`
	Scripts       []string `json:"scripts"` // ISO 15924
	License       string   `json:"license"` // SPDX identifier, OFL-1.1
	LicenseFile   string   `json:"license_file"`
	Source        string   `json:"source"` // where the file was obtained
	ReservedNames []string `json:"reserved_names,omitzero"`
}

// Registry is the verified, parsed set of faces of one manifest. It is immutable
// after Load and safe for concurrent use. Every method of a nil *Registry
// behaves as on an empty registry.
type Registry struct {
	faces  []*Face                 // ascending byte order of ID
	byID   map[string]*Face        // the same pointers as faces
	parsed map[string]*gotext.Font // the font of each face, parsed once by Load
}

// manifest is the document stored under ManifestName.
type manifest struct {
	Faces []Face `json:"faces"`
}

// Load reads ManifestName at the root of fsys, verifies every entry (identifier,
// style, scripts, SHA-256 of the file, OFL-1.1 licence and a non-empty licence
// file, https source), parses each font exactly once and returns the registry.
// Any failure, a nil fsys included, gives a nil registry and an error that
// satisfies errors.Is(err, ErrManifest).
func Load(fsys fs.FS) (*Registry, error) {
	if fsys == nil {
		return nil, fmt.Errorf("%w: no file system", ErrManifest)
	}
	data, err := fs.ReadFile(fsys, ManifestName)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrManifest, ManifestName, err)
	}
	var m manifest
	if err := json.Unmarshal(data, &m, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %w", ErrManifest, ManifestName, err)
	}
	if len(m.Faces) == 0 {
		return nil, fmt.Errorf("%w: %s lists no face", ErrManifest, ManifestName)
	}

	reg := &Registry{
		faces:  make([]*Face, 0, len(m.Faces)),
		byID:   make(map[string]*Face, len(m.Faces)),
		parsed: make(map[string]*gotext.Font, len(m.Faces)),
	}
	listed := make(map[string]bool, len(m.Faces))
	for i := range m.Faces {
		f := &m.Faces[i]
		if err := checkEntry(f); err != nil {
			return nil, fmt.Errorf("%w: face %d: %w", ErrManifest, i, err)
		}
		if _, dup := reg.byID[f.ID]; dup {
			return nil, fmt.Errorf("%w: face %d: the id %s is used twice", ErrManifest, i, f.ID)
		}
		if listed[f.File] {
			return nil, fmt.Errorf("%w: face %s: its file is listed twice", ErrManifest, f.ID)
		}
		parsed, err := loadFont(fsys, f)
		if err != nil {
			return nil, fmt.Errorf("%w: face %s: %w", ErrManifest, f.ID, err)
		}
		listed[f.File] = true
		reg.faces = append(reg.faces, f)
		reg.byID[f.ID] = f
		reg.parsed[f.ID] = parsed
	}
	if err := checkAllListed(fsys, listed); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrManifest, err)
	}
	slices.SortFunc(reg.faces, func(a, b *Face) int { return strings.Compare(a.ID, b.ID) })
	return reg, nil
}

// checkEntry validates the members of one entry that need no file.
func checkEntry(f *Face) error {
	switch {
	case !validID(f.ID):
		return errors.New("id is not lower-case words joined by single hyphens")
	case f.Family == "":
		return errors.New("family is empty")
	case f.Style != "regular" && f.Style != "italic" && f.Style != "bold":
		return errors.New("style is not regular, italic or bold")
	case !validPath(f.File):
		return errors.New("file is not a valid path")
	case !validPath(f.LicenseFile):
		return errors.New("license_file is not a valid path")
	case !validHash(f.SHA256):
		return errors.New("sha256 is not 64 lower-case hexadecimal digits")
	case len(f.Scripts) == 0:
		return errors.New("scripts is empty")
	case f.License != LicenseOFL:
		return errors.New("license is not " + LicenseOFL)
	case !validSource(f.Source):
		return errors.New("source is not an absolute https URL")
	case slices.Contains(f.ReservedNames, ""):
		return errors.New("reserved_names holds an empty name")
	}
	for i, s := range f.Scripts {
		if !validScript(s) {
			return errors.New("scripts holds an entry that is not an ISO 15924 code")
		}
		if slices.Contains(f.Scripts[:i], s) {
			return errors.New("scripts holds an entry twice")
		}
	}
	return nil
}

// loadFont reads the licence and the font of an entry, verifies the hash and
// parses the font.
func loadFont(fsys fs.FS, f *Face) (*gotext.Font, error) {
	licence, err := fs.ReadFile(fsys, f.LicenseFile)
	if err != nil {
		return nil, fmt.Errorf("read the licence file: %w", err)
	}
	if len(licence) == 0 {
		return nil, errors.New("the licence file is empty")
	}
	data, err := fs.ReadFile(fsys, f.File)
	if err != nil {
		return nil, fmt.Errorf("read the font file: %w", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != f.SHA256 {
		return nil, errors.New("sha256 differs from the hash of the font file")
	}
	face, err := gotext.ParseTTF(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("parse the font file: %w", err)
	}
	if face == nil || face.Font == nil {
		return nil, errors.New("parse the font file: no font")
	}
	return face.Font, nil
}

// checkAllListed fails when fsys holds a font file that no entry names.
func checkAllListed(fsys fs.FS, listed map[string]bool) error {
	return fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk the fonts tree: %w", err)
		}
		if !d.Type().IsRegular() || listed[name] {
			return nil
		}
		if lower := strings.ToLower(name); strings.HasSuffix(lower, ".ttf") || strings.HasSuffix(lower, ".otf") {
			return fmt.Errorf("the font file %s is not listed", name)
		}
		return nil
	})
}

// validID reports whether id matches ^[a-z0-9]+(-[a-z0-9]+)*$.
func validID(id string) bool {
	for word := range strings.SplitSeq(id, "-") {
		if word == "" {
			return false
		}
		for i := range len(word) {
			if c := word[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') {
				return false
			}
		}
	}
	return true
}

// validPath reports whether name is an io/fs path other than the root.
func validPath(name string) bool {
	return name != "." && fs.ValidPath(name)
}

// validHash reports whether h matches ^[0-9a-f]{64}$.
func validHash(h string) bool {
	if len(h) != sha256.Size*2 {
		return false
	}
	for i := range len(h) {
		if c := h[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// validScript reports whether s matches ^[A-Z][a-z]{3}$.
func validScript(s string) bool {
	if len(s) != 4 || s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

// validSource reports whether s is an absolute https URL with a host.
func validSource(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// Face returns the manifest entry with the given id and true, or nil and false.
// Two calls with one id return the same pointer.
func (r *Registry) Face(id string) (*Face, bool) {
	if r == nil {
		return nil, false
	}
	f, ok := r.byID[id]
	return f, ok
}

// Faces returns every face in ascending byte order of ID, in a new slice.
func (r *Registry) Faces() []*Face {
	if r == nil {
		return nil
	}
	return slices.Clone(r.faces)
}

// ForScript returns, in ascending byte order of ID and in a new slice, the faces
// whose Scripts contains the ISO 15924 code script exactly. The length is 0 when
// there is none.
func (r *Registry) ForScript(script string) []*Face {
	if r == nil {
		return nil
	}
	var out []*Face
	for _, f := range r.faces {
		if slices.Contains(f.Scripts, script) {
			out = append(out, f)
		}
	}
	return out
}

// Parsed returns a go-text face over the font parsed by Load, or an error that
// satisfies errors.Is(err, ErrUnknownFace). A go-text Face is not safe for
// concurrent use: every call returns a distinct *Face owned by the caller, and
// all of them share the one immutable *Font parsed at Load.
func (r *Registry) Parsed(id string) (*gotext.Face, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: %q", ErrUnknownFace, id)
	}
	parsed, ok := r.parsed[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownFace, id)
	}
	return gotext.NewFace(parsed), nil
}
