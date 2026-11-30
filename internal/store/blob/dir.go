package blob

import (
	"context"
	"io"
	"os"
)

// Dir is a Store on a directory: the object store of a development machine. Every
// file it touches lies under its os.Root, so no key can leave the directory. It is
// safe for concurrent use.
type Dir struct{}

// NewDir returns a Dir that stores objects under root. It performs no I/O and
// never closes root: the caller keeps root open as long as the Dir is used.
func NewDir(root *os.Root) *Dir {
	panic("harness:stub phase-01")
}

// Put writes the content to a temporary file, renames it to <key>@data and writes
// the metadata to the sidecar <key>@meta. When it fails, an object that was there
// is unchanged and no file is left behind.
func (d *Dir) Put(ctx context.Context, key string, r io.Reader, contentType string) (Meta, error) {
	panic("harness:stub phase-01")
}

// Get opens the object under key. The reader yields the content as it was when Get
// returned, also when the key is overwritten or deleted before it is closed.
func (d *Dir) Get(ctx context.Context, key string) (io.ReadCloser, Meta, error) {
	panic("harness:stub phase-01")
}

// Delete removes <key>@meta and <key>@data. A key that holds no object is not an
// error.
func (d *Dir) Delete(ctx context.Context, key string) error {
	panic("harness:stub phase-01")
}

// DeletePrefix removes every object whose key begins with prefix and returns how
// many it removed. An empty prefix is ErrInvalidKey: it never deletes everything.
func (d *Dir) DeletePrefix(ctx context.Context, prefix string) (int, error) {
	panic("harness:stub phase-01")
}
