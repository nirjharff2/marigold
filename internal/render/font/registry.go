// Package font is the registry of the faces that ship in the repository: it
// verifies the manifest, the hashes and the licences, and parses each font once.
package font

import (
	"errors"
	"io/fs"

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
	_ struct{}
}

// Load reads ManifestName at the root of fsys, verifies every entry (identifier,
// style, scripts, SHA-256 of the file, OFL-1.1 licence and a non-empty licence
// file, https source), parses each font exactly once and returns the registry.
// Any failure, a nil fsys included, gives a nil registry and an error that
// satisfies errors.Is(err, ErrManifest).
func Load(fsys fs.FS) (*Registry, error) {
	panic("harness:stub phase-06")
}

// Face returns the manifest entry with the given id and true, or nil and false.
// Two calls with one id return the same pointer.
func (r *Registry) Face(id string) (*Face, bool) {
	panic("harness:stub phase-06")
}

// Faces returns every face in ascending byte order of ID, in a new slice.
func (r *Registry) Faces() []*Face {
	panic("harness:stub phase-06")
}

// ForScript returns, in ascending byte order of ID and in a new slice, the faces
// whose Scripts contains the ISO 15924 code script exactly. The length is 0 when
// there is none.
func (r *Registry) ForScript(script string) []*Face {
	panic("harness:stub phase-06")
}

// Parsed returns a go-text face over the font parsed by Load, or an error that
// satisfies errors.Is(err, ErrUnknownFace). A go-text Face is not safe for
// concurrent use: every call returns a distinct *Face owned by the caller, and
// all of them share the one immutable *Font parsed at Load.
func (r *Registry) Parsed(id string) (*gotext.Face, error) {
	panic("harness:stub phase-06")
}
