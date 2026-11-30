package blob_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"

	"marigold/internal/store/blob"
)

// blockContent puts a directory that is not empty where the content of the
// object under key belongs. No file can be renamed to that name, so a Put under
// the key writes both of its files and then cannot put the content in place. It
// returns the path of the regular file that this leaves under the root.
func blockContent(t *testing.T, root *os.Root, key string) string {
	t.Helper()
	name := key + "@data"
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("remove %s: %v", name, err)
	}
	if err := root.Mkdir(name, 0o755); err != nil {
		t.Fatalf("create the directory %s: %v", name, err)
	}
	inner := name + "/blocker"
	if err := root.WriteFile(inner, []byte("blocker"), 0o644); err != nil {
		t.Fatalf("write %s: %v", inner, err)
	}
	return inner
}

// AC-01-23: a Put that fails after its reader was read to the end, because the
// content cannot be put in place, changes nothing either. On a key without an
// object it leaves no sidecar and no temporary file, and the key holds no
// object.
func TestDirPutThatCannotPutTheContentInPlaceLeavesNoFile(t *testing.T) {
	d, root := newDir(t)
	const key = "blocked/object"
	put(t, d, "blocked/neighbour", []byte("neighbour"), "text/plain")
	inner := blockContent(t, root, key)

	meta, err := d.Put(t.Context(), key, bytes.NewReader(patterned(5000, 8)), "image/png")
	if err == nil {
		t.Fatalf("Put returned a nil error although its content cannot be put in place")
	}
	if meta != (blob.Meta{}) {
		t.Errorf("Put returned %+v together with its error, want the zero Meta", meta)
	}
	checkMissing(t, d, key)
	want := append(filesOf("blocked/neighbour"), inner)
	slices.Sort(want)
	if got := regularFiles(t, root); !slices.Equal(got, want) {
		t.Errorf("after the failed Put the root holds the regular files\n %q\nwant only those it held before\n %q", got, want)
	}
	checkObject(t, d, "blocked/neighbour", []byte("neighbour"), "text/plain")
}

// AC-01-23: a Put that fails because the content cannot be put in place leaves
// the sidecar of the object that was under the key as it was, byte for byte,
// and no temporary file.
func TestDirPutThatCannotPutTheContentInPlaceKeepsThePreviousSidecar(t *testing.T) {
	d, root := newDir(t)
	const key = "kept/object.bin"
	put(t, d, key, patterned(4000, 5), "image/png")
	sidecar, err := root.ReadFile(key + "@meta")
	if err != nil {
		t.Fatalf("read the sidecar of the stored object: %v", err)
	}
	inner := blockContent(t, root, key)

	for attempt := 1; attempt <= 2; attempt++ {
		meta, err := d.Put(t.Context(), key, bytes.NewReader(patterned(900, 6)), "text/plain")
		if err == nil {
			t.Fatalf("attempt %d: Put returned a nil error although its content cannot be put in place", attempt)
		}
		if meta != (blob.Meta{}) {
			t.Errorf("attempt %d: Put returned %+v together with its error, want the zero Meta", attempt, meta)
		}
		after, err := root.ReadFile(key + "@meta")
		if err != nil {
			t.Fatalf("attempt %d: read the sidecar after the failed Put: %v", attempt, err)
		}
		if !bytes.Equal(after, sidecar) {
			t.Errorf("attempt %d: after the failed Put the sidecar is\n %s\nwant that of the previous object\n %s", attempt, after, sidecar)
		}
		want := []string{inner, key + "@meta"}
		slices.Sort(want)
		if got := regularFiles(t, root); !slices.Equal(got, want) {
			t.Errorf("attempt %d: after the failed Put the root holds the regular files\n %q\nwant only those it held before\n %q", attempt, got, want)
		}
	}
}
