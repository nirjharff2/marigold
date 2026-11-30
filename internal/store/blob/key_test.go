package blob_test

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"testing"

	"marigold/internal/store/blob"
)

// keyPattern is rule 2 of the contract. In Go's regexp syntax $ is the end of
// the text, not the place before a final newline.
var keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*$`)

// deviceNames are the Windows device names of rule 5.
var deviceNames = func() map[string]bool {
	names := map[string]bool{"con": true, "prn": true, "aux": true, "nul": true}
	for digit := '0'; digit <= '9'; digit++ {
		names["com"+string(digit)] = true
		names["lpt"+string(digit)] = true
	}
	return names
}()

// validKey restates the five rules of the contract for a key.
func validKey(key string) bool {
	// 1. Its length is 1 to 1024 bytes.
	if len(key) < 1 || len(key) > 1024 {
		return false
	}
	// 2. The whole key matches the pattern.
	if !keyPattern.MatchString(key) {
		return false
	}
	for segment := range strings.SplitSeq(key, "/") {
		// 3. Every segment is 1 to 200 bytes long.
		if len(segment) < 1 || len(segment) > 200 {
			return false
		}
		// 4. No segment ends in a dot.
		if strings.HasSuffix(segment, ".") {
			return false
		}
		// 5. No segment is a device name up to its first dot.
		stem, _, _ := strings.Cut(segment, ".")
		if deviceNames[stem] {
			return false
		}
	}
	return true
}

// validPrefix restates the rule for a prefix: a valid key, or a valid key
// followed by exactly one slash.
func validPrefix(prefix string) bool {
	if validKey(prefix) {
		return true
	}
	key, ok := strings.CutSuffix(prefix, "/")
	return ok && validKey(key)
}

// The longest valid key and the longest valid segment, and their neighbours
// that are one byte too long.
var (
	longestKey     = strings.Repeat("a/", 511) + "ab" // 1024 bytes
	tooLongKey     = strings.Repeat("a/", 512) + "a"  // 1025 bytes
	longestSegment = strings.Repeat("s", 200)
	tooLongSegment = strings.Repeat("s", 201)
)

// namedKey is one key of a table.
type namedKey struct {
	name string
	key  string
}

// validKeys lists keys that every rule accepts.
func validKeys() []namedKey {
	return []namedKey{
		{"one letter", "a"},
		{"one digit", "0"},
		{"a dot inside", "a.b"},
		{"two dots inside", "a..b"},
		{"a segment that begins with a dot", "a/.b"},
		{"a segment that begins with a hyphen", "a/-b"},
		{"a segment that begins with an underscore", "a/_b"},
		{"every punctuation mark", "a/b-c_d.e"},
		{"a device name followed by a digit", "con1"},
		{"a device name followed by a letter", "conx"},
		{"a device name after the first dot", "x.con"},
		{"a word that begins with a device name", "nulls"},
		{"com with two digits", "com10"},
		{"lpt without a digit", "lpt"},
		{"com without a digit", "com"},
		{"a final hyphen", "a-"},
		{"a final underscore", "a_"},
		{"a segment of 200 bytes", longestSegment},
		{"a segment of 200 bytes below another", "d/" + longestSegment},
		{"the worked example of the contract", "projects/0192f3a1/proof-0003.svg"},
		{"a key of 1024 bytes", longestKey},
	}
}

// invalidKeys lists keys that at least one rule refuses.
func invalidKeys() []namedKey {
	keys := []namedKey{
		{"the empty key", ""},
		{"an absolute path", "/abs/key"},
		{"a drive letter", "c:/x"},
		{"a drive letter in upper case", "C:/x"},
		{"a backslash", `a\b`},
		{"an upper-case first letter", "Upper"},
		{"an upper-case segment", "Upper/case"},
		{"an upper-case letter in the last segment", "a/B"},
		{"an upper-case letter before an extension", "a/B.png"},
		{"a space", "a b"},
		{"a plus sign", "a+b"},
		{"the suffix of a data file", "a@data"},
		{"the suffix of a meta file", "a@meta"},
		{"a percent escape", "a%20b"},
		{"a NUL byte", "a\x00b"},
		{"a newline inside", "a\nb"},
		{"a newline at its end", "a\n"},
		{"a carriage return and newline at its end", "a\r\n"},
		{"a tab", "a\tb"},
		{"a non-ASCII letter", "caf\u00e9"},
		{"a Bangla word", "\u0995\u09be\u09b0\u09cd\u09a1"},
		{"a non-ASCII digit", "a/\u0967"},
		{"an invalid UTF-8 byte", "a\xffb"},
		{"a colon", "a:b"},
		{"an asterisk", "a*b"},
		{"a question mark", "a?b"},
		{"a tilde first", "~a"},
		{"a dot first", ".hidden"},
		{"a hyphen first", "-a"},
		{"an underscore first", "_a"},
		{"an empty segment", "a//b"},
		{"a final slash", "a/"},
		{"a single dot", "."},
		{"two dots", ".."},
		{"the parent directory first", "../up"},
		{"a dot segment", "a/./b"},
		{"a parent segment", "a/../b"},
		{"a final parent segment", "a/.."},
		{"a final dot", "a."},
		{"a segment with a final dot", "a./b"},
		{"two final dots", "a/b.."},
		{"a device name", "con"},
		{"a device name with an extension", "nul.png"},
		{"a device name as a directory", "x/aux/y"},
		{"a device name with two extensions", "prn.a.b"},
		{"com0", "com0"},
		{"com1", "com1"},
		{"lpt9 with an extension", "lpt9.txt"},
		{"a segment of 201 bytes", tooLongSegment},
		{"a segment of 201 bytes below another", "d/" + tooLongSegment},
		{"a key of 1025 bytes", tooLongKey},
	}
	// Every device name, alone, with an extension and as a directory.
	for name := range deviceNames {
		keys = append(keys,
			namedKey{"the device name " + name, name},
			namedKey{"the device name " + name + " with an extension", name + ".bin"},
			namedKey{"the device name " + name + " as a directory", "d/" + name + "/f"},
		)
	}
	return keys
}

// AC-01-24: a key that satisfies the five rules is storable: Put stores it,
// Get reads it back, and Delete removes it again.
func TestDirStoresEveryValidKey(t *testing.T) {
	ctx := t.Context()
	// Each key has a Dir of its own, so that the directories of one do not
	// reach into the next.
	for _, tc := range validKeys() {
		t.Run(tc.name, func(t *testing.T) {
			if !validKey(tc.key) {
				t.Fatalf("test table error: the rules refuse %q", shorten(tc.key))
			}
			d, root := newDir(t)
			checkMissing(t, d, tc.key)

			content := []byte("content of " + tc.name)
			put(t, d, tc.key, content, "text/plain")
			checkObject(t, d, tc.key, content, "text/plain")
			for _, suffix := range []string{"@data", "@meta"} {
				info, err := root.Stat(tc.key + suffix)
				if err != nil {
					t.Fatalf("the file <key>%s does not exist under the root: %v", suffix, err)
				}
				if !info.Mode().IsRegular() {
					t.Errorf("<key>%s is not a regular file", suffix)
				}
			}
			if n, err := d.DeletePrefix(ctx, tc.key+"/"); n != 0 || err != nil {
				t.Errorf("DeletePrefix of the key and a slash returned %d and the error %v, want 0 and nil: it is a valid prefix that no key begins with", n, err)
			}

			if err := d.Delete(ctx, tc.key); err != nil {
				t.Fatalf("Delete(%q) returned the error %v, want nil", shorten(tc.key), err)
			}
			checkMissing(t, d, tc.key)
			if files := regularFilesIn(t, root, path.Dir(tc.key)); len(files) != 0 {
				t.Errorf("after Delete the directory of the key holds the regular files %q, want none", files)
			}
		})
	}
}

// AC-01-24: the valid keys of the table are distinct objects that exist side
// by side in one Dir, each in its own two files.
func TestDirKeepsValidKeysApart(t *testing.T) {
	d, root := newDir(t)
	var keys []string
	for _, tc := range validKeys() {
		// The key of 1024 bytes has a tree of its own in the test above:
		// walking 512 nested directories here would only cost time.
		if tc.key == longestKey {
			continue
		}
		keys = append(keys, tc.key)
		put(t, d, tc.key, []byte("content of "+tc.key), "text/x-"+fmt.Sprint(len(keys)))
	}
	for i, key := range keys {
		checkObject(t, d, key, []byte("content of "+key), "text/x-"+fmt.Sprint(i+1))
	}
	checkFiles(t, root, keys...)
}

// AC-01-24: a key that breaks one of the five rules is ErrInvalidKey from Put,
// which does not read its reader, from Get, from Delete and, unless it is a
// valid key followed by one slash, from DeletePrefix; and no file is touched.
func TestDirRejectsEveryInvalidKey(t *testing.T) {
	d, root := newDir(t)
	ctx := t.Context()
	put(t, d, "kept/object", []byte("kept"), "text/plain")

	for _, tc := range invalidKeys() {
		t.Run(tc.name, func(t *testing.T) {
			if validKey(tc.key) {
				t.Fatalf("test table error: the rules accept %q", shorten(tc.key))
			}
			checkPutFails(ctx, t, d, tc.key, blob.ErrInvalidKey)
			checkGetFails(ctx, t, d, tc.key, blob.ErrInvalidKey)
			if err := d.Delete(ctx, tc.key); !errors.Is(err, blob.ErrInvalidKey) {
				t.Errorf("Delete(%q) returned the error %v, want one that is ErrInvalidKey", shorten(tc.key), err)
			}

			n, err := d.DeletePrefix(ctx, tc.key)
			if n != 0 {
				t.Errorf("DeletePrefix(%q) returned %d, want 0", shorten(tc.key), n)
			}
			if validPrefix(tc.key) {
				if err != nil {
					t.Errorf("DeletePrefix(%q) returned the error %v, want nil: a valid key followed by one slash is a prefix", shorten(tc.key), err)
				}
			} else if !errors.Is(err, blob.ErrInvalidKey) {
				t.Errorf("DeletePrefix(%q) returned the error %v, want one that is ErrInvalidKey", shorten(tc.key), err)
			}
		})
	}

	checkObject(t, d, "kept/object", []byte("kept"), "text/plain")
	checkFiles(t, root, "kept/object")
}

// AC-01-24: a prefix is valid when it is a valid key or a valid key followed
// by exactly one slash. A valid prefix that no key begins with removes
// nothing and is no error; any other prefix, the empty one included, is
// ErrInvalidKey and removes nothing.
func TestDirDeletePrefixAcceptsAKeyOrAKeyAndOneSlash(t *testing.T) {
	d, root := newDir(t)
	ctx := t.Context()
	// Objects that an invalid prefix must never remove.
	kept := []string{"kept/object", "q/1/a", "x"}
	for _, key := range kept {
		put(t, d, key, []byte("kept under "+key), "text/plain")
	}

	valid := []namedKey{
		{"a key and a slash", "p/1/"},
		{"a key of two segments", "p/1"},
		{"a key of one segment", "p"},
		{"a key that ends in a hyphen", "p/1-"},
		{"the longest key", longestKey},
		{"the longest key and a slash", longestKey + "/"},
		{"the longest segment and a slash", longestSegment + "/"},
	}
	for _, tc := range valid {
		t.Run("valid: "+tc.name, func(t *testing.T) {
			if !validPrefix(tc.key) {
				t.Fatalf("test table error: the rules refuse the prefix %q", shorten(tc.key))
			}
			n, err := d.DeletePrefix(ctx, tc.key)
			if err != nil {
				t.Errorf("DeletePrefix(%q) returned the error %v, want nil", shorten(tc.key), err)
			}
			if n != 0 {
				t.Errorf("DeletePrefix(%q) removed %d objects, want 0: no key begins with it", shorten(tc.key), n)
			}
		})
	}

	invalid := []namedKey{
		{"the empty prefix", ""},
		{"a slash", "/"},
		{"two final slashes", "p//"},
		{"an upper-case letter", "P/"},
		{"a parent segment and a slash", "p/../"},
		{"the parent directory and a slash", "../"},
		{"a dot", "."},
		{"an absolute path", "/kept"},
		{"a backslash", `kept\`},
		{"a wildcard", "kept/*"},
		{"a device name and a slash", "nul/"},
		{"a final dot and a slash", "kept./"},
		{"a segment of 201 bytes and a slash", tooLongSegment + "/"},
		{"a key of 1025 bytes", tooLongKey},
		{"a key of 1025 bytes and a slash", tooLongKey + "/"},
	}
	for _, tc := range invalid {
		t.Run("invalid: "+tc.name, func(t *testing.T) {
			if validPrefix(tc.key) {
				t.Fatalf("test table error: the rules accept the prefix %q", shorten(tc.key))
			}
			n, err := d.DeletePrefix(ctx, tc.key)
			if !errors.Is(err, blob.ErrInvalidKey) {
				t.Errorf("DeletePrefix(%q) returned the error %v, want one that is ErrInvalidKey", shorten(tc.key), err)
			}
			if n != 0 {
				t.Errorf("DeletePrefix(%q) returned %d, want 0", shorten(tc.key), n)
			}
		})
	}

	for _, key := range kept {
		checkObject(t, d, key, []byte("kept under "+key), "text/plain")
	}
	checkFiles(t, root, kept...)
}

// AC-01-24: FuzzDirKey checks one Dir against the five rules for any string.
// Get returns ErrInvalidKey exactly when the rules refuse the string and
// ErrNotFound otherwise. An accepted string is storable: Put, Get and Delete
// succeed, the content round-trips and the run leaves the Dir as empty as it
// found it. A refused string is ErrInvalidKey from Put, which does not read
// its reader, and from Delete.
func FuzzDirKey(f *testing.F) {
	for _, tc := range validKeys() {
		f.Add(tc.key)
	}
	for _, tc := range invalidKeys() {
		f.Add(tc.key)
	}
	for _, prefix := range []string{"p/1/", "p/1", "p", "/", "p//", "P/", "p/../", "../"} {
		f.Add(prefix)
	}
	d, root := newDir(f)

	f.Fuzz(func(t *testing.T, key string) {
		ctx := t.Context()
		if !validKey(key) {
			checkGetFails(ctx, t, d, key, blob.ErrInvalidKey)
			checkPutFails(ctx, t, d, key, blob.ErrInvalidKey)
			if err := d.Delete(ctx, key); !errors.Is(err, blob.ErrInvalidKey) {
				t.Errorf("Delete(%q) returned the error %v, want one that is ErrInvalidKey", shorten(key), err)
			}
			return
		}

		checkGetFails(ctx, t, d, key, blob.ErrNotFound)

		content := []byte("fuzz content of " + key)
		meta, err := d.Put(ctx, key, bytes.NewReader(content), "application/x-fuzz")
		if err != nil {
			t.Fatalf("Put(%q) returned the error %v for a key that the rules accept", shorten(key), err)
		}
		if want := metaOf(content, "application/x-fuzz"); meta != want {
			t.Errorf("Put(%q) returned %+v, want %+v", shorten(key), meta, want)
		}
		checkObject(t, d, key, content, "application/x-fuzz")

		if err := d.Delete(ctx, key); err != nil {
			t.Fatalf("Delete(%q) returned the error %v, want nil", shorten(key), err)
		}
		checkGetFails(ctx, t, d, key, blob.ErrNotFound)
		// As empty as before: neither the directory of the key nor the root
		// holds a regular file. Directories may stay.
		for _, dir := range []string{path.Dir(key), "."} {
			if files := regularFilesIn(t, root, dir); len(files) != 0 {
				t.Errorf("after Put and Delete of %q the directory %q holds the regular files %q, want none", shorten(key), shorten(dir), files)
			}
		}
	})
}
