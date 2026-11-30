package blob_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"marigold/internal/store/blob"
)

// The worked example of the contract.
const (
	exampleKey         = "projects/0192f3a1/proof-0003.svg"
	exampleContent     = "hello"
	exampleContentType = "image/svg+xml"
	exampleSHA256      = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	emptySHA256        = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// escapingKeys are the keys of the contract that name a place outside the
// directory or a file that another platform would spell differently.
var escapingKeys = []string{"/abs/key", "../up", "a/../b", "a/..", "..", `a\b`, "C:/x", "Upper/case", "a/B.png"}

// AC-01-8: Put returns the Meta of what it stored: the content type as given,
// the number of bytes and their SHA-256 in lower-case hexadecimal digits; Get
// returns the same bytes and an equal Meta.
func TestDirPutAndGetRoundTripContentWithItsSizeAndSHA256(t *testing.T) {
	tests := []struct {
		name        string
		key         string
		content     []byte
		contentType string
	}{
		{"the worked example", exampleKey, []byte(exampleContent), exampleContentType},
		{"no content", "empty/object", nil, "application/octet-stream"},
		{"one megabyte and a little", "large/object.bin", patterned(1<<20+123, 7), "application/octet-stream"},
		{"an empty content type", "untyped", []byte("untyped"), ""},
		{"a content type that is not validated", "odd/type", []byte("odd"), "not a media type; \u09ac\u09be\u0982\u09b2\u09be"},
		{"a content type with a parameter", "text/plain.txt", []byte("plain"), "text/plain; charset=utf-8"},
		{"content that looks like a sidecar", "json/object", []byte(`{"content_type":"x","size":1,"sha256":"y"}`), "application/json"},
	}
	d, root := newDir(t)
	ctx := t.Context()
	var keys []string
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			keys = append(keys, tc.key)
			sum := sha256.Sum256(tc.content)
			want := blob.Meta{ContentType: tc.contentType, Size: int64(len(tc.content)), SHA256: hex.EncodeToString(sum[:])}

			meta, err := d.Put(ctx, tc.key, bytes.NewReader(tc.content), tc.contentType)
			if err != nil {
				t.Fatalf("Put returned the error %v, want nil", err)
			}
			if meta != want {
				t.Errorf("Put returned %+v, want %+v", meta, want)
			}

			rc, got, err := d.Get(ctx, tc.key)
			if err != nil {
				t.Fatalf("Get returned the error %v, want the object", err)
			}
			if rc == nil {
				t.Fatalf("Get returned a nil reader and a nil error")
			}
			content, readErr := io.ReadAll(rc)
			if err := rc.Close(); err != nil {
				t.Errorf("closing the reader returned the error %v", err)
			}
			if readErr != nil {
				t.Fatalf("reading the object returned the error %v", readErr)
			}
			if !bytes.Equal(content, tc.content) {
				t.Errorf("Get yields %d bytes that are not the %d bytes stored", len(content), len(tc.content))
			}
			if got != want {
				t.Errorf("Get returned %+v, want the Meta of Put, %+v", got, want)
			}
		})
	}
	checkFiles(t, root, keys...)

	// The two digests the contract spells out.
	if m := metaOf([]byte(exampleContent), exampleContentType); m.SHA256 != exampleSHA256 || m.Size != 5 {
		t.Fatalf("test error: the Meta of the worked example is %+v", m)
	}
	if _, m := get(t, d, exampleKey); m.SHA256 != exampleSHA256 {
		t.Errorf("the SHA256 of %q is %q, want %q", exampleContent, m.SHA256, exampleSHA256)
	}
	if _, m := get(t, d, "empty/object"); m.SHA256 != emptySHA256 || m.Size != 0 {
		t.Errorf("an object without content has the size %d and the SHA256 %q, want 0 and %q", m.Size, m.SHA256, emptySHA256)
	}
}

// AC-01-8: Put reads its reader until io.EOF, however the reader hands out
// its bytes, and stores all of them.
func TestDirPutReadsItsReaderToTheEnd(t *testing.T) {
	content := patterned(70000, 3)
	readers := []struct {
		name string
		wrap func(io.Reader) io.Reader
	}{
		{"one byte at a time", iotest.OneByteReader},
		{"half of what is asked", iotest.HalfReader},
		{"the last bytes together with io.EOF", iotest.DataErrReader},
		{"without WriteTo and ReadFrom", func(r io.Reader) io.Reader { return struct{ io.Reader }{r} }},
	}
	d, _ := newDir(t)
	for i, tc := range readers {
		t.Run(tc.name, func(t *testing.T) {
			key := fmt.Sprintf("readers/object-%d", i)
			meta, err := d.Put(t.Context(), key, tc.wrap(bytes.NewReader(content)), "application/octet-stream")
			if err != nil {
				t.Fatalf("Put returned the error %v, want nil", err)
			}
			if want := metaOf(content, "application/octet-stream"); meta != want {
				t.Errorf("Put returned %+v, want %+v", meta, want)
			}
			checkObject(t, d, key, content, "application/octet-stream")
		})
	}
}

// AC-01-8: keys that are absolute, contain "..", a backslash or an upper-case
// letter are ErrInvalidKey from Put, Get and Delete.
func TestDirRejectsKeysThatAreAbsoluteOrLeaveTheDirectory(t *testing.T) {
	d, root := newDir(t)
	ctx := t.Context()
	for _, key := range escapingKeys {
		t.Run(key, func(t *testing.T) {
			checkPutFails(ctx, t, d, key, blob.ErrInvalidKey)
			checkGetFails(ctx, t, d, key, blob.ErrInvalidKey)
			if err := d.Delete(ctx, key); !errors.Is(err, blob.ErrInvalidKey) {
				t.Errorf("Delete(%q) returned the error %v, want one that is ErrInvalidKey", key, err)
			}
		})
	}
	checkFiles(t, root)
}

// AC-01-8: Get of a valid key that holds no object, because nothing was stored
// there or because it was deleted, returns a nil reader, the zero Meta and
// ErrNotFound.
func TestDirGetOfAMissingKeyReturnsErrNotFound(t *testing.T) {
	d, _ := newDir(t)
	ctx := t.Context()

	checkMissing(t, d, "never/stored")
	checkMissing(t, d, "a")

	put(t, d, "stored/object", []byte("stored"), "text/plain")
	checkMissing(t, d, "stored")            // a directory of an object is no object
	checkMissing(t, d, "stored/object.bak") // a longer key is another key
	checkMissing(t, d, "stored/objec")      // and so is a shorter one
	checkMissing(t, d, "stored/object/x")   // an object is no directory

	if err := d.Delete(ctx, "stored/object"); err != nil {
		t.Fatalf("Delete returned the error %v, want nil", err)
	}
	checkMissing(t, d, "stored/object")
}

// AC-01-8: DeletePrefix removes every object whose key begins with the prefix,
// compared as strings and not as segments, and returns their number.
func TestDirDeletePrefixRemovesTheKeysThatBeginWithThePrefix(t *testing.T) {
	t.Run("the example of the contract", func(t *testing.T) {
		d, root := newDir(t)
		ctx := t.Context()
		for _, key := range []string{"p/1/a", "p/1/b", "p/10/c", "q/1/a"} {
			put(t, d, key, []byte("object "+key), "text/plain")
		}
		steps := []struct {
			prefix string
			want   int
			left   []string
		}{
			{"p/1/", 2, []string{"p/10/c", "q/1/a"}},
			{"p/1", 1, []string{"q/1/a"}}, // p/10/c begins with it
			{"zz", 0, []string{"q/1/a"}},
		}
		for _, step := range steps {
			n, err := d.DeletePrefix(ctx, step.prefix)
			if err != nil {
				t.Fatalf("DeletePrefix(%q) returned the error %v, want nil", step.prefix, err)
			}
			if n != step.want {
				t.Errorf("DeletePrefix(%q) removed %d objects, want %d", step.prefix, n, step.want)
			}
			checkFiles(t, root, step.left...)
		}
		for _, key := range []string{"p/1/a", "p/1/b", "p/10/c"} {
			checkMissing(t, d, key)
		}
		checkObject(t, d, "q/1/a", []byte("object q/1/a"), "text/plain")
	})

	t.Run("a prefix that is a key", func(t *testing.T) {
		d, root := newDir(t)
		ctx := t.Context()
		for _, key := range []string{"a", "a/b", "a/b/c", "ab", "b", "b/a"} {
			put(t, d, key, []byte("object "+key), "text/plain")
		}
		// With a slash only the keys below the key go.
		n, err := d.DeletePrefix(ctx, "a/")
		if n != 2 || err != nil {
			t.Errorf(`DeletePrefix("a/") returned %d and the error %v, want 2 and nil`, n, err)
		}
		checkFiles(t, root, "a", "ab", "b", "b/a")
		// Without it the key itself and every key that continues it go.
		n, err = d.DeletePrefix(ctx, "a")
		if n != 2 || err != nil {
			t.Errorf(`DeletePrefix("a") returned %d and the error %v, want 2 and nil`, n, err)
		}
		checkFiles(t, root, "b", "b/a")
		// A second call finds nothing.
		n, err = d.DeletePrefix(ctx, "a")
		if n != 0 || err != nil {
			t.Errorf(`a second DeletePrefix("a") returned %d and the error %v, want 0 and nil`, n, err)
		}
		checkObject(t, d, "b", []byte("object b"), "text/plain")
		checkObject(t, d, "b/a", []byte("object b/a"), "text/plain")
	})

	t.Run("a prefix that ends inside a segment", func(t *testing.T) {
		d, root := newDir(t)
		ctx := t.Context()
		for _, key := range []string{"img/logo-1.png", "img/logo-2.png", "img/logo/3.png", "img/lost.png", "imgs/logo-1.png"} {
			put(t, d, key, []byte("object "+key), "image/png")
		}
		n, err := d.DeletePrefix(ctx, "img/logo-")
		if n != 2 || err != nil {
			t.Errorf(`DeletePrefix("img/logo-") returned %d and the error %v, want 2 and nil`, n, err)
		}
		checkFiles(t, root, "img/logo/3.png", "img/lost.png", "imgs/logo-1.png")
		n, err = d.DeletePrefix(ctx, "img")
		if n != 3 || err != nil {
			t.Errorf(`DeletePrefix("img") returned %d and the error %v, want 3 and nil`, n, err)
		}
		checkFiles(t, root)
	})
}

// AC-01-23: Dir keeps an object in two files under its root: <key>@data holds
// the content and <key>@meta the sidecar, one JSON object with exactly the
// members content_type, size and sha256 that decodes to the Meta of Put.
func TestDirKeepsAnObjectAsADataFileAndAMetaSidecar(t *testing.T) {
	d, root := newDir(t)
	meta := put(t, d, exampleKey, []byte(exampleContent), exampleContentType)
	want := blob.Meta{ContentType: exampleContentType, Size: 5, SHA256: exampleSHA256}
	if meta != want {
		t.Errorf("Put of the worked example returned %+v, want %+v", meta, want)
	}

	data, err := root.ReadFile(exampleKey + "@data")
	if err != nil {
		t.Fatalf("read <key>@data under the root: %v", err)
	}
	if string(data) != exampleContent {
		t.Errorf("<key>@data holds %q, want %q", data, exampleContent)
	}

	sidecar, err := root.ReadFile(exampleKey + "@meta")
	if err != nil {
		t.Fatalf("read <key>@meta under the root: %v", err)
	}
	var decoded blob.Meta
	if err := json.Unmarshal(sidecar, &decoded, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("<key>@meta does not decode into a Meta: %v\n%s", err, sidecar)
	}
	if decoded != meta {
		t.Errorf("<key>@meta decodes to %+v, want the Meta of Put, %+v", decoded, meta)
	}
	var members map[string]jsontext.Value
	if err := json.Unmarshal(sidecar, &members); err != nil {
		t.Fatalf("<key>@meta is not one JSON object: %v\n%s", err, sidecar)
	}
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	slices.Sort(names)
	if wantNames := []string{"content_type", "sha256", "size"}; !slices.Equal(names, wantNames) {
		t.Errorf("<key>@meta has the members %q, want exactly %q", names, wantNames)
	}
	if members["size"].Kind() != '0' || members["content_type"].Kind() != '"' || members["sha256"].Kind() != '"' {
		t.Errorf("<key>@meta is %s, want content_type and sha256 as strings and size as a number", sidecar)
	}

	checkFiles(t, root, exampleKey)

	// An object without content and without a content type has all three
	// members too.
	put(t, d, "empty", nil, "")
	sidecar, err = root.ReadFile("empty@meta")
	if err != nil {
		t.Fatalf("read empty@meta under the root: %v", err)
	}
	clear(members)
	if err := json.Unmarshal(sidecar, &members); err != nil {
		t.Fatalf("empty@meta is not one JSON object: %v\n%s", err, sidecar)
	}
	if len(members) != 3 {
		t.Errorf("the sidecar of an object without content is %s, want the three members", sidecar)
	}
	if err := json.Unmarshal(sidecar, &decoded, json.RejectUnknownMembers(true)); err != nil || decoded != (blob.Meta{Size: 0, SHA256: emptySHA256}) {
		t.Errorf("the sidecar of an object without content decodes to %+v with the error %v, want the size 0 and the SHA256 of nothing", decoded, err)
	}
	data, err = root.ReadFile("empty@data")
	if err != nil || len(data) != 0 {
		t.Errorf("empty@data holds %d bytes, error %v; want an empty file", len(data), err)
	}
}

// AC-01-23: a Put under a key that holds an object replaces it as a whole,
// content and metadata, and leaves exactly the two files of the object.
func TestDirPutReplacesContentAndMetadata(t *testing.T) {
	d, root := newDir(t)
	const key = "replace/object"
	versions := []struct {
		content     []byte
		contentType string
	}{
		{patterned(5000, 1), "image/png"},
		{[]byte("shorter"), "text/plain"},
		{patterned(300000, 2), "application/pdf"},
		{nil, ""},
		{[]byte("last"), "text/markdown"},
	}
	for i, v := range versions {
		put(t, d, key, v.content, v.contentType)
		checkObject(t, d, key, v.content, v.contentType)
		checkFiles(t, root, key)
		data, err := root.ReadFile(key + "@data")
		if err != nil {
			t.Fatalf("version %d: read <key>@data: %v", i, err)
		}
		if !bytes.Equal(data, v.content) {
			t.Errorf("version %d: <key>@data holds %d bytes that are not the %d bytes of the last Put", i, len(data), len(v.content))
		}
	}
}

// AC-01-23: a Put whose reader fails returns that error and the zero Meta,
// leaves an object that was under the key unchanged, and leaves no other
// file: on an empty Dir it leaves no regular file at all.
func TestDirPutWhoseReaderFailsLeavesThePreviousObjectAndNoOtherFile(t *testing.T) {
	errRead := errors.New("blob_test: the reader failed")
	failing := func(prefix []byte) io.Reader {
		return io.MultiReader(bytes.NewReader(prefix), iotest.ErrReader(errRead))
	}
	prefixes := []struct {
		name   string
		prefix []byte
	}{
		{"after three bytes", []byte("abc")},
		{"at once", nil},
		{"after a megabyte", patterned(1<<20, 9)},
	}

	t.Run("over an object", func(t *testing.T) {
		d, root := newDir(t)
		const key = "kept/object.bin"
		previous := patterned(4000, 5)
		put(t, d, key, previous, "image/png")
		for _, p := range prefixes {
			meta, err := d.Put(t.Context(), key, failing(p.prefix), "text/plain")
			if !errors.Is(err, errRead) {
				t.Errorf("%s: Put returned the error %v, want one that is the reader's", p.name, err)
			}
			if meta != (blob.Meta{}) {
				t.Errorf("%s: Put returned %+v together with its error, want the zero Meta", p.name, meta)
			}
			checkObject(t, d, key, previous, "image/png")
			checkFiles(t, root, key)
		}
	})

	t.Run("on an empty Dir", func(t *testing.T) {
		d, root := newDir(t)
		for i, p := range prefixes {
			for _, key := range []string{"fresh", fmt.Sprintf("fresh/dir-%d/object", i)} {
				meta, err := d.Put(t.Context(), key, failing(p.prefix), "text/plain")
				if !errors.Is(err, errRead) {
					t.Errorf("%s: Put(%q) returned the error %v, want one that is the reader's", p.name, key, err)
				}
				if meta != (blob.Meta{}) {
					t.Errorf("%s: Put(%q) returned %+v together with its error, want the zero Meta", p.name, key, meta)
				}
				checkMissing(t, d, key)
				checkFiles(t, root)
			}
		}
	})
}

// AC-01-23: Delete removes both files of the object and returns nil; Delete of
// a valid key that holds no object returns nil as well and changes nothing.
func TestDirDeleteRemovesBothFilesAndSucceedsForAMissingKey(t *testing.T) {
	d, root := newDir(t)
	ctx := t.Context()
	put(t, d, "kept/object", []byte("kept"), "text/plain")
	put(t, d, "gone/object", []byte("gone"), "text/plain")
	checkFiles(t, root, "gone/object", "kept/object")

	if err := d.Delete(ctx, "gone/object"); err != nil {
		t.Fatalf("Delete of a stored key returned the error %v, want nil", err)
	}
	checkFiles(t, root, "kept/object")
	checkMissing(t, d, "gone/object")

	for _, key := range []string{"gone/object", "never/stored", "kept", "kept/object/below", "kept/objec"} {
		if err := d.Delete(ctx, key); err != nil {
			t.Errorf("Delete(%q) of a key that holds no object returned the error %v, want nil", key, err)
		}
	}
	checkFiles(t, root, "kept/object")
	checkObject(t, d, "kept/object", []byte("kept"), "text/plain")

	// The key is free again.
	put(t, d, "gone/object", []byte("back"), "text/html")
	checkObject(t, d, "gone/object", []byte("back"), "text/html")
}

// AC-01-23: no file of one object is a file or a directory of another: the
// objects a and a/b exist side by side, in whichever order they are stored and
// deleted.
func TestDirKeepsAnObjectAndAnObjectBelowItSideBySide(t *testing.T) {
	orders := []struct {
		name   string
		first  string
		second string
	}{
		{"a before a/b", "a", "a/b"},
		{"a/b before a", "a/b", "a"},
	}
	for _, o := range orders {
		t.Run(o.name, func(t *testing.T) {
			d, root := newDir(t)
			ctx := t.Context()
			put(t, d, o.first, []byte("first: "+o.first), "text/plain")
			put(t, d, o.second, []byte("second: "+o.second), "text/html")
			checkObject(t, d, o.first, []byte("first: "+o.first), "text/plain")
			checkObject(t, d, o.second, []byte("second: "+o.second), "text/html")
			checkFiles(t, root, "a", "a/b")

			if err := d.Delete(ctx, o.first); err != nil {
				t.Fatalf("Delete(%q) returned the error %v, want nil", o.first, err)
			}
			checkMissing(t, d, o.first)
			checkObject(t, d, o.second, []byte("second: "+o.second), "text/html")
			checkFiles(t, root, o.second)
		})
	}
}

// AC-01-23: NewDir performs no I/O, Dir reaches the file system only through
// its root and never closes it: nothing is created, changed or removed outside
// the root directory, whatever the key.
func TestDirWritesNothingOutsideItsRoot(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "blobs")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatalf("create the root directory: %v", err)
	}
	d, root := newDirAt(t, dir)
	ctx := t.Context()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read the root directory: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("NewDir created %d entries in the root directory, want none: it performs no I/O", len(entries))
	}

	// Everything a Dir does to valid keys.
	put(t, d, "a/deep/key/object.bin", patterned(2000, 4), "application/octet-stream")
	put(t, d, "top", []byte("top"), "text/plain")
	checkObject(t, d, "top", []byte("top"), "text/plain")
	if err := d.Delete(ctx, "top"); err != nil {
		t.Errorf("Delete returned the error %v, want nil", err)
	}
	if _, err := d.Put(ctx, "failed/object", iotest.ErrReader(errors.New("blob_test: the reader failed")), "text/plain"); err == nil {
		t.Errorf("Put with a failing reader returned a nil error")
	}
	if n, err := d.DeletePrefix(ctx, "a/"); n != 1 || err != nil {
		t.Errorf("DeletePrefix returned %d and the error %v, want 1 and nil", n, err)
	}
	// And everything it refuses.
	for _, key := range escapingKeys {
		checkPutFails(ctx, t, d, key, blob.ErrInvalidKey)
		checkGetFails(ctx, t, d, key, blob.ErrInvalidKey)
		if err := d.Delete(ctx, key); !errors.Is(err, blob.ErrInvalidKey) {
			t.Errorf("Delete(%q) returned the error %v, want one that is ErrInvalidKey", key, err)
		}
		if _, err := d.DeletePrefix(ctx, key); !errors.Is(err, blob.ErrInvalidKey) {
			t.Errorf("DeletePrefix(%q) returned the error %v, want one that is ErrInvalidKey", key, err)
		}
	}

	entries, err = os.ReadDir(parent)
	if err != nil {
		t.Fatalf("read the parent of the root directory: %v", err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{"blobs"}) {
		t.Errorf("the parent of the root directory holds %q, want nothing but the root directory", names)
	}
	checkFiles(t, root)

	// The root is still open: Dir never closes it.
	if _, err := root.Stat("."); err != nil {
		t.Errorf("the root is not usable after the calls: %v; Dir must not close it", err)
	}
	put(t, d, "after", []byte("after"), "text/plain")
	checkFiles(t, root, "after")
}

// AC-01-25: a reader from Get yields the content as it was when Get returned,
// until it is closed, also when the key is overwritten by Put or removed by
// Delete or DeletePrefix in the meantime; and those calls succeed while the
// reader is open.
func TestDirReaderYieldsTheContentAsItWasWhenGetReturned(t *testing.T) {
	d, root := newDir(t)
	ctx := t.Context()
	const key = "stable/object.bin"
	first := patterned(300000, 1)
	second := patterned(180000, 2)
	third := patterned(90000, 3)

	// open returns a reader of which the first bytes are already read.
	open := func(want []byte, contentType string) (io.ReadCloser, []byte) {
		t.Helper()
		rc, meta, err := d.Get(ctx, key)
		if err != nil {
			t.Fatalf("Get returned the error %v, want the object", err)
		}
		t.Cleanup(func() { _ = rc.Close() }) // closed below; this only covers a failing test
		if meta != metaOf(want, contentType) {
			t.Errorf("Get returned %+v, want %+v", meta, metaOf(want, contentType))
		}
		head := make([]byte, 1000)
		if _, err := io.ReadFull(rc, head); err != nil {
			t.Fatalf("read the first bytes of the object: %v", err)
		}
		return rc, head
	}
	// finish reads the rest and asserts that the reader yielded want.
	finish := func(what string, rc io.ReadCloser, head, want []byte) {
		t.Helper()
		rest, err := io.ReadAll(rc)
		if err != nil {
			t.Fatalf("%s: reading the rest of the object returned the error %v", what, err)
		}
		if got := append(head, rest...); !bytes.Equal(got, want) {
			t.Errorf("%s: the reader yields %d bytes that are not the %d bytes the object held when Get returned", what, len(got), len(want))
		}
		if err := rc.Close(); err != nil {
			t.Errorf("%s: closing the reader returned the error %v", what, err)
		}
	}

	put(t, d, key, first, "image/png")
	rc, head := open(first, "image/png")
	put(t, d, key, second, "image/jpeg") // succeeds while the reader is open
	checkObject(t, d, key, second, "image/jpeg")
	finish("after the key was overwritten", rc, head, first)

	rc, head = open(second, "image/jpeg")
	if err := d.Delete(ctx, key); err != nil {
		t.Fatalf("Delete returned the error %v while a reader was open, want nil", err)
	}
	checkMissing(t, d, key)
	finish("after the key was deleted", rc, head, second)
	checkMissing(t, d, key)

	put(t, d, key, third, "image/webp")
	rc, head = open(third, "image/webp")
	if n, err := d.DeletePrefix(ctx, "stable/"); n != 1 || err != nil {
		t.Fatalf("DeletePrefix returned %d and the error %v while a reader was open, want 1 and nil", n, err)
	}
	checkMissing(t, d, key)
	finish("after the key was deleted by its prefix", rc, head, third)

	// Two readers of two versions at the same time.
	put(t, d, key, first, "image/png")
	rcFirst, headFirst := open(first, "image/png")
	put(t, d, key, second, "image/jpeg")
	rcSecond, headSecond := open(second, "image/jpeg")
	put(t, d, key, third, "image/webp")
	finish("the reader of the first version", rcFirst, headFirst, first)
	finish("the reader of the second version", rcSecond, headSecond, second)
	checkObject(t, d, key, third, "image/webp")

	// With every reader closed, the files are those of the one object.
	checkFiles(t, root, key)
}

// AC-01-25: with concurrent writers on one key every Get returns the content
// and the Meta of one single Put, whole: the bytes have the length Meta.Size
// and the SHA-256 Meta.SHA256. It returns ErrNotFound only when no Put had
// finished. Afterwards the object is that of one writer and the Dir holds its
// two files and no other.
func TestDirConcurrentPutsAndGetsSeeWholeObjects(t *testing.T) {
	const key = "shared/object.bin"
	type variant struct {
		content     []byte
		contentType string
		meta        blob.Meta
	}
	variants := make([]variant, 4)
	for i, size := range []int{1 << 10, 8 << 10, 64 << 10, 200 << 10} {
		content := patterned(size, byte(20+i))
		contentType := fmt.Sprintf("application/x-writer-%d", i)
		variants[i] = variant{content: content, contentType: contentType, meta: metaOf(content, contentType)}
	}
	// whole reports which writer's object content and meta are, or an error.
	whole := func(content []byte, meta blob.Meta) error {
		sum := sha256.Sum256(content)
		if int64(len(content)) != meta.Size || hex.EncodeToString(sum[:]) != meta.SHA256 {
			return fmt.Errorf("%d bytes with the SHA-256 %x do not match the Meta %+v", len(content), sum, meta)
		}
		for _, v := range variants {
			if meta == v.meta {
				if !bytes.Equal(content, v.content) {
					return fmt.Errorf("the content is not that of the Put whose Meta it has")
				}
				return nil
			}
		}
		return fmt.Errorf("the Meta %+v is that of no Put", meta)
	}

	scenarios := []struct {
		name   string
		seeded bool // an object is stored before the goroutines start
	}{
		{"onto an object", true},
		{"onto an empty key", false},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			d, root := newDir(t)
			ctx := t.Context()
			var putFinished atomic.Bool
			if sc.seeded {
				put(t, d, key, variants[0].content, variants[0].contentType)
				putFinished.Store(true)
			}

			const gets = 200
			start := make(chan struct{})
			stop := make(chan struct{})
			writerErrs := make([]error, len(variants))
			readerErrs := make([]error, 4)
			var writers, readers sync.WaitGroup
			for i, v := range variants {
				writers.Go(func() {
					<-start
					for {
						select {
						case <-stop:
							return
						default:
						}
						meta, err := d.Put(ctx, key, bytes.NewReader(v.content), v.contentType)
						if err != nil {
							writerErrs[i] = fmt.Errorf("Put returned the error %w", err)
							return
						}
						if meta != v.meta {
							writerErrs[i] = fmt.Errorf("Put returned %+v, want %+v", meta, v.meta)
							return
						}
						putFinished.Store(true)
					}
				})
			}
			for i := range readerErrs {
				readers.Go(func() {
					<-start
					for n := range gets {
						finished := putFinished.Load()
						rc, meta, err := d.Get(ctx, key)
						if errors.Is(err, blob.ErrNotFound) {
							if finished {
								readerErrs[i] = fmt.Errorf("Get %d returned ErrNotFound although a Put had finished before it started", n)
								return
							}
							continue
						}
						if err != nil {
							readerErrs[i] = fmt.Errorf("Get %d returned the error %w", n, err)
							return
						}
						content, readErr := io.ReadAll(rc)
						if err := errors.Join(readErr, rc.Close()); err != nil {
							readerErrs[i] = fmt.Errorf("Get %d: reading and closing the reader returned the error %w", n, err)
							return
						}
						if err := whole(content, meta); err != nil {
							readerErrs[i] = fmt.Errorf("Get %d returned no whole object of one Put: %w", n, err)
							return
						}
					}
				})
			}
			close(start)
			readers.Wait()
			close(stop)
			writers.Wait()

			for i, err := range writerErrs {
				if err != nil {
					t.Errorf("writer %d: %v", i, err)
				}
			}
			for i, err := range readerErrs {
				if err != nil {
					t.Errorf("reader %d: %v", i, err)
				}
			}
			if !putFinished.Load() {
				// The readers were done before the first Put returned: store
				// one object so that the final state can be checked.
				put(t, d, key, variants[0].content, variants[0].contentType)
			}
			content, meta := get(t, d, key)
			if err := whole(content, meta); err != nil {
				t.Errorf("after the concurrent Put calls the object is not that of one of them: %v", err)
			}
			checkFiles(t, root, key)
		})
	}
}

// AC-01-25: a call whose context has ended when it starts returns the
// context's error and changes nothing: Put does not read its reader and an
// object stored before is unchanged. An invalid key is still ErrInvalidKey:
// the key is checked before the context.
func TestDirCallWithAnEndedContextChangesNothing(t *testing.T) {
	contexts := []struct {
		name string
		ctx  func(t *testing.T) context.Context
		want error
	}{
		{"cancelled", func(t *testing.T) context.Context {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return ctx
		}, context.Canceled},
		{"past its deadline", func(t *testing.T) context.Context {
			ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
			t.Cleanup(cancel)
			return ctx
		}, context.DeadlineExceeded},
	}
	for _, tc := range contexts {
		t.Run(tc.name, func(t *testing.T) {
			d, root := newDir(t)
			const key = "kept/object"
			content := patterned(3000, 6)
			put(t, d, key, content, "image/png")
			ended := tc.ctx(t)
			if !errors.Is(ended.Err(), tc.want) {
				t.Fatalf("test error: the context has the error %v, want %v", ended.Err(), tc.want)
			}

			checkPutFails(ended, t, d, key, tc.want)
			checkPutFails(ended, t, d, "new/object", tc.want)
			checkGetFails(ended, t, d, key, tc.want)
			checkGetFails(ended, t, d, "missing/object", tc.want)
			if err := d.Delete(ended, key); !errors.Is(err, tc.want) {
				t.Errorf("Delete with an ended context returned the error %v, want one that is %v", err, tc.want)
			}
			if err := d.Delete(ended, "missing/object"); !errors.Is(err, tc.want) {
				t.Errorf("Delete of a missing key with an ended context returned the error %v, want one that is %v", err, tc.want)
			}
			for _, prefix := range []string{"kept/", "kept", "missing/"} {
				n, err := d.DeletePrefix(ended, prefix)
				if !errors.Is(err, tc.want) {
					t.Errorf("DeletePrefix(%q) with an ended context returned the error %v, want one that is %v", prefix, err, tc.want)
				}
				if n != 0 {
					t.Errorf("DeletePrefix(%q) with an ended context returned %d, want 0", prefix, n)
				}
			}

			// The key is checked before the context.
			for _, invalid := range []string{"", "Upper", "../up", "a//b", strings.Repeat("k", 201)} {
				checkPutFails(ended, t, d, invalid, blob.ErrInvalidKey)
				checkGetFails(ended, t, d, invalid, blob.ErrInvalidKey)
				if err := d.Delete(ended, invalid); !errors.Is(err, blob.ErrInvalidKey) {
					t.Errorf("Delete(%q) with an ended context returned the error %v, want one that is ErrInvalidKey", shorten(invalid), err)
				}
			}
			for _, invalid := range []string{"", "Upper/", "../", "p//"} {
				n, err := d.DeletePrefix(ended, invalid)
				if !errors.Is(err, blob.ErrInvalidKey) || n != 0 {
					t.Errorf("DeletePrefix(%q) with an ended context returned %d and the error %v, want 0 and ErrInvalidKey", invalid, n, err)
				}
			}

			checkObject(t, d, key, content, "image/png")
			checkFiles(t, root, key)
		})
	}
}
