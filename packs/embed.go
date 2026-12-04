// Package packs holds the embedded content of the studio: fonts in this phase;
// motifs, licences, ICC profiles and press profiles are added later. It has no
// logic.
package packs

import (
	"embed"
	"io/fs"
)

// FS is the embedded content of the packs. It holds the tree fonts/, whose root
// file is fonts/MANIFEST.json.
var FS embed.FS

// Fonts returns the fonts sub-tree of FS: a file system whose root holds
// MANIFEST.json, the font files and their licence texts. It never panics.
func Fonts() fs.FS {
	panic("harness:stub phase-06")
}
