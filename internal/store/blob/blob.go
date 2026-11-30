// Package blob is Marigold's object store: asset files, previews, proofs and
// export bundles behind the Store interface, with Dir as the implementation for a
// directory on disk.
package blob

import (
	"context"
	"errors"
	"io"
)

// Meta describes a stored object. It is also the JSON document of the sidecar file
// that Dir keeps next to every object.
type Meta struct {
	ContentType string `json:"content_type"` // as given to Put
	Size        int64  `json:"size"`         // number of bytes of the content
	SHA256      string `json:"sha256"`       // SHA-256 of the content: 64 lower-case hexadecimal digits
}

// Store is an object store: asset files, previews, proofs and export bundles. An
// implementation is safe for concurrent use and applies the key rules of
// ErrInvalidKey.
type Store interface {
	// Put stores everything r yields under key, replacing an object that is
	// there, and returns its metadata.
	Put(ctx context.Context, key string, r io.Reader, contentType string) (Meta, error)
	// Get returns the content and the metadata of the object under key, or
	// ErrNotFound. The caller closes the reader.
	Get(ctx context.Context, key string) (io.ReadCloser, Meta, error)
	// Delete removes the object under key. A key that holds no object is not
	// an error.
	Delete(ctx context.Context, key string) error
	// DeletePrefix removes every object whose key begins with prefix, compared
	// as strings, and returns how many it removed.
	DeletePrefix(ctx context.Context, prefix string) (int, error)
}

// ErrNotFound is the error of Get for a key that holds no object.
var ErrNotFound = errors.New("blob: not found")

// ErrInvalidKey is the error of every method for a key, or a prefix, that breaks
// the key rules. A key is 1 to 1024 bytes, matches ^[a-z0-9][a-z0-9._/-]*$, and
// each of its segments between slashes is 1 to 200 bytes, does not end in a dot,
// and is not a Windows device name (con, prn, aux, nul, com0 to com9, lpt0 to
// lpt9) up to its first dot. A prefix is a key, or a key followed by one slash.
var ErrInvalidKey = errors.New("blob: invalid key")
