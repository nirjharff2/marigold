package blob_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"sync/atomic"
	"testing"

	"marigold/internal/store/blob"
)

// Dir is the Store of this package.
var _ blob.Store = (*blob.Dir)(nil)

// newDir returns a Dir on a new, empty temporary directory, and the root it
// was given. The root is closed when the test ends, before the directory is
// removed.
func newDir(tb testing.TB) (*blob.Dir, *os.Root) {
	tb.Helper()
	return newDirAt(tb, tb.TempDir())
}

// newDirAt returns a Dir on the directory dir, which exists, and its root.
func newDirAt(tb testing.TB, dir string) (*blob.Dir, *os.Root) {
	tb.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		tb.Fatalf("open the root directory: %v", err)
	}
	tb.Cleanup(func() { _ = root.Close() }) // the directory is removed next; an error here changes nothing
	d := blob.NewDir(root)
	if d == nil {
		tb.Fatal("NewDir returned nil")
	}
	return d, root
}

// regularFiles returns the paths of the regular files under root, with
// slashes, sorted.
func regularFiles(tb testing.TB, root *os.Root) []string {
	tb.Helper()
	files := []string{}
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			files = append(files, name)
		}
		return nil
	})
	if err != nil {
		tb.Fatalf("walk the root directory: %v", err)
	}
	slices.Sort(files)
	return files
}

// regularFilesIn returns the names of the regular files directly in the
// directory name under root.
func regularFilesIn(tb testing.TB, root *os.Root, name string) []string {
	tb.Helper()
	entries, err := fs.ReadDir(root.FS(), name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		tb.Fatalf("read the directory %q under the root: %v", name, err)
	}
	var files []string
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			files = append(files, entry.Name())
		}
	}
	return files
}

// filesOf returns the two files that hold the objects under keys, sorted.
func filesOf(keys ...string) []string {
	files := []string{}
	for _, key := range keys {
		files = append(files, key+"@data", key+"@meta")
	}
	slices.Sort(files)
	return files
}

// checkFiles asserts that the regular files under root are exactly the data
// and meta files of the objects under keys.
func checkFiles(tb testing.TB, root *os.Root, keys ...string) {
	tb.Helper()
	if got, want := regularFiles(tb, root), filesOf(keys...); !slices.Equal(got, want) {
		tb.Errorf("the root directory holds the regular files\n %q\nwant exactly the files of the stored objects\n %q", got, want)
	}
}

// metaOf returns the Meta of the contract for content stored with contentType.
func metaOf(content []byte, contentType string) blob.Meta {
	sum := sha256.Sum256(content)
	return blob.Meta{ContentType: contentType, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
}

// patterned returns n bytes that depend on seed and are not periodic in a
// small block.
func patterned(n int, seed byte) []byte {
	out := make([]byte, n)
	x := uint32(seed)*2654435761 + 1
	for i := range out {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		out[i] = byte(x)
	}
	return out
}

// put stores content under key and asserts that Put returns the Meta of the
// contract.
func put(tb testing.TB, d *blob.Dir, key string, content []byte, contentType string) blob.Meta {
	tb.Helper()
	meta, err := d.Put(tb.Context(), key, bytes.NewReader(content), contentType)
	if err != nil {
		tb.Fatalf("Put(%q) returned the error %v, want nil", shorten(key), err)
	}
	if want := metaOf(content, contentType); meta != want {
		tb.Fatalf("Put(%q) returned %+v, want %+v", shorten(key), meta, want)
	}
	return meta
}

// get reads the object under key to its end and closes the reader.
func get(tb testing.TB, d *blob.Dir, key string) ([]byte, blob.Meta) {
	tb.Helper()
	rc, meta, err := d.Get(tb.Context(), key)
	if err != nil {
		tb.Fatalf("Get(%q) returned the error %v, want the object", shorten(key), err)
	}
	if rc == nil {
		tb.Fatalf("Get(%q) returned a nil reader and a nil error", shorten(key))
	}
	content, err := io.ReadAll(rc)
	if err != nil {
		_ = rc.Close() // the read error is the failure to report
		tb.Fatalf("read the object under %q: %v", shorten(key), err)
	}
	if err := rc.Close(); err != nil {
		tb.Fatalf("close the reader of %q: %v", shorten(key), err)
	}
	return content, meta
}

// checkObject asserts that the object under key holds content and the Meta of
// content and contentType.
func checkObject(tb testing.TB, d *blob.Dir, key string, content []byte, contentType string) {
	tb.Helper()
	got, meta := get(tb, d, key)
	if !bytes.Equal(got, content) {
		tb.Errorf("Get(%q) yields %d bytes that are not the stored content of %d bytes", shorten(key), len(got), len(content))
	}
	if want := metaOf(content, contentType); meta != want {
		tb.Errorf("Get(%q) returned %+v, want %+v", shorten(key), meta, want)
	}
}

// checkGetFails asserts that Get refused: a nil reader, the zero Meta and an
// error that is want.
func checkGetFails(ctx context.Context, tb testing.TB, d *blob.Dir, key string, want error) {
	tb.Helper()
	rc, meta, err := d.Get(ctx, key)
	if rc != nil {
		_ = rc.Close() // the reader must not exist; closing it only tidies up
		tb.Errorf("Get(%q) returned a reader, want nil", shorten(key))
	}
	if meta != (blob.Meta{}) {
		tb.Errorf("Get(%q) returned %+v, want the zero Meta", shorten(key), meta)
	}
	if !errors.Is(err, want) {
		tb.Errorf("Get(%q) returned the error %v, want one that is %q", shorten(key), err, want)
	}
}

// checkMissing asserts that the valid key holds no object.
func checkMissing(tb testing.TB, d *blob.Dir, key string) {
	tb.Helper()
	checkGetFails(tb.Context(), tb, d, key, blob.ErrNotFound)
}

// checkPutFails asserts that Put refused without reading its reader: the zero
// Meta and an error that is want.
func checkPutFails(ctx context.Context, tb testing.TB, d *blob.Dir, key string, want error) {
	tb.Helper()
	r := &recordingReader{r: bytes.NewReader([]byte("must not be read"))}
	meta, err := d.Put(ctx, key, r, "text/plain")
	if meta != (blob.Meta{}) {
		tb.Errorf("Put(%q) returned %+v, want the zero Meta", shorten(key), meta)
	}
	if !errors.Is(err, want) {
		tb.Errorf("Put(%q) returned the error %v, want one that is %q", shorten(key), err, want)
	}
	if n := r.reads.Load(); n != 0 {
		tb.Errorf("Put(%q) read from its reader %d times, want not at all", shorten(key), n)
	}
}

// recordingReader counts the calls of Read.
type recordingReader struct {
	r     io.Reader
	reads atomic.Int64
}

func (r *recordingReader) Read(p []byte) (int, error) {
	r.reads.Add(1)
	return r.r.Read(p)
}

// shorten keeps the message of a failing test readable for a very long key.
func shorten(key string) string {
	if len(key) <= 80 {
		return key
	}
	return key[:40] + "…" + key[len(key)-20:]
}
