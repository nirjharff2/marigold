package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// The names of the files of a Dir. A key cannot hold an @, so the two files of an
// object and the temporary files are never a file or a directory of another
// object, and never each other.
const (
	dataSuffix = "@data" // <key>@data holds the content
	metaSuffix = "@meta" // <key>@meta holds the sidecar
	tempPrefix = "@tmp-" // @tmp-<n> is a file that a Put is still writing
)

// The permissions of what a Dir creates.
const (
	dirPerm  = 0o755
	filePerm = 0o644
)

// Dir is a Store on a directory: the object store of a development machine. Every
// file it touches lies under its os.Root, so no key can leave the directory. It is
// safe for concurrent use.
type Dir struct {
	root *os.Root

	// mu makes the two files of an object one unit. Whoever replaces or
	// removes an object holds it for writing, and whoever opens one holds it
	// for reading, so nobody meets the content of one Put next to the sidecar
	// of another. It is held for renaming, removing and opening files only,
	// never while content is copied.
	mu sync.RWMutex

	// temps numbers the temporary files of this Dir.
	temps atomic.Uint64
}

// NewDir returns a Dir that stores objects under root. It performs no I/O and
// never closes root: the caller keeps root open as long as the Dir is used.
func NewDir(root *os.Root) *Dir {
	return &Dir{root: root}
}

// Put writes the content to a temporary file, renames it to <key>@data and writes
// the metadata to the sidecar <key>@meta. When it fails, an object that was there
// is unchanged and no file is left behind.
func (d *Dir) Put(ctx context.Context, key string, r io.Reader, contentType string) (Meta, error) {
	if !validKey(key) {
		return Meta{}, ErrInvalidKey
	}
	if err := ctx.Err(); err != nil {
		return Meta{}, err
	}

	// Both temporary files lie in the directory of the object, so that each
	// rename stays inside one directory.
	dir := path.Dir(key)
	if dir != "." {
		if err := d.root.MkdirAll(dir, dirPerm); err != nil {
			return Meta{}, fmt.Errorf("create the directory of the object: %w", err)
		}
	}

	meta := Meta{ContentType: contentType}
	dataTemp, err := d.writeTemp(dir, func(w io.Writer) error {
		sum := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, sum), contextReader{ctx: ctx, r: r})
		meta.Size, meta.SHA256 = n, hex.EncodeToString(sum.Sum(nil))
		return err
	})
	if err != nil {
		return Meta{}, fmt.Errorf("write the content: %w", err)
	}

	sidecar, err := json.Marshal(meta, json.Deterministic(true))
	if err != nil {
		return Meta{}, errors.Join(fmt.Errorf("encode the sidecar: %w", err), d.removeFile(dataTemp))
	}
	metaTemp, err := d.writeTemp(dir, func(w io.Writer) error {
		_, err := w.Write(sidecar)
		return err
	})
	if err != nil {
		return Meta{}, errors.Join(fmt.Errorf("write the sidecar: %w", err), d.removeFile(dataTemp))
	}

	if err := d.commit(key, dataTemp, metaTemp); err != nil {
		return Meta{}, errors.Join(fmt.Errorf("put the object in place: %w", err),
			d.removeFile(dataTemp), d.removeFile(metaTemp))
	}
	return meta, nil
}

// writeTemp creates a temporary file in dir, lets write fill it and closes it. It
// returns the name of the file under the root. When it fails, the file is gone.
func (d *Dir) writeTemp(dir string, write func(w io.Writer) error) (name string, err error) {
	var f *os.File
	for {
		name = path.Join(dir, tempPrefix+strconv.FormatUint(d.temps.Add(1), 10))
		f, err = d.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePerm)
		if !errors.Is(err, fs.ErrExist) {
			break
		}
		// The number is taken by a file that an earlier process left
		// behind. That file is not this Dir's to overwrite: the next number.
	}
	if err != nil {
		return "", err
	}
	err = write(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", errors.Join(err, d.removeFile(name))
	}
	return name, nil
}

// commit makes the two temporary files the object under key, in place of an
// object that is there. When it fails, that object is as it was.
func (d *Dir) commit(key, dataTemp, metaTemp string) error {
	dataName, metaName := key+dataSuffix, key+metaSuffix
	d.mu.Lock()
	defer d.mu.Unlock()

	// Two files cannot be replaced in one step. The sidecar goes first because
	// the one it replaces is small enough to keep: when the content cannot
	// follow, the previous sidecar is put back and the object is whole again.
	previous, err := d.root.ReadFile(metaName)
	replaces := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := d.root.Rename(metaTemp, metaName); err != nil {
		return err
	}
	if err := d.root.Rename(dataTemp, dataName); err != nil {
		if replaces {
			return errors.Join(err, d.root.WriteFile(metaName, previous, filePerm))
		}
		return errors.Join(err, d.removeFile(metaName))
	}
	return nil
}

// Get opens the object under key. The reader yields the content as it was when Get
// returned, also when the key is overwritten or deleted before it is closed.
func (d *Dir) Get(ctx context.Context, key string) (io.ReadCloser, Meta, error) {
	if !validKey(key) {
		return nil, Meta{}, ErrInvalidKey
	}
	if err := ctx.Err(); err != nil {
		return nil, Meta{}, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()

	sidecar, err := d.root.ReadFile(key + metaSuffix)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Meta{}, ErrNotFound
	}
	if err != nil {
		return nil, Meta{}, fmt.Errorf("read the sidecar: %w", err)
	}
	var meta Meta
	if err := json.Unmarshal(sidecar, &meta, json.RejectUnknownMembers(true)); err != nil {
		return nil, Meta{}, fmt.Errorf("decode the sidecar: %w", err)
	}
	// The open file is the content of this moment: a later Put renames another
	// file to its name and a later Delete removes the name, and neither changes
	// the file that is open here.
	content, err := d.root.Open(key + dataSuffix)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Meta{}, ErrNotFound
	}
	if err != nil {
		return nil, Meta{}, fmt.Errorf("open the content: %w", err)
	}
	return content, meta, nil
}

// Delete removes <key>@meta and <key>@data. A key that holds no object is not an
// error.
func (d *Dir) Delete(ctx context.Context, key string) error {
	if !validKey(key) {
		return ErrInvalidKey
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := d.remove(key)
	return err
}

// DeletePrefix removes every object whose key begins with prefix and returns how
// many it removed. An empty prefix is ErrInvalidKey: it never deletes everything.
func (d *Dir) DeletePrefix(ctx context.Context, prefix string) (int, error) {
	if !validPrefix(prefix) {
		return 0, ErrInvalidKey
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	keys, err := d.find(ctx, prefix)
	if err != nil {
		return 0, fmt.Errorf("list the objects: %w", err)
	}
	removed := 0
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		held, err := d.remove(key)
		if held {
			removed++
		}
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// find returns, in ascending order, the keys that begin with prefix and under
// which the Dir holds a file: a sidecar, or content that an interrupted Delete
// left without one. It reads directories only and holds no lock: what it finds
// is removed key by key, each under mu.
func (d *Dir) find(ctx context.Context, prefix string) ([]string, error) {
	// Every such key lies in or below the directory that the prefix names up
	// to its last slash.
	start := "."
	if i := strings.LastIndexByte(prefix, '/'); i >= 0 {
		start = prefix[:i]
	}
	found := make(map[string]struct{})
	err := fs.WalkDir(d.root.FS(), start, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if name == start && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll // no directory, so no key
			}
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			// The keys below a directory begin with its name and a slash.
			// They can begin with the prefix only when one of the two
			// begins with the other.
			below := name + "/"
			if name != "." && !strings.HasPrefix(below, prefix) && !strings.HasPrefix(prefix, below) {
				return fs.SkipDir
			}
			return nil
		}
		for _, suffix := range [...]string{metaSuffix, dataSuffix} {
			if key, ok := strings.CutSuffix(name, suffix); ok && strings.HasPrefix(key, prefix) {
				found[key] = struct{}{}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(found)), nil
}

// remove removes the two files of the object under key and reports whether the
// key held an object, that is, whether there was a sidecar to remove. The sidecar
// goes first, and the content only once the sidecar is gone: content without its
// sidecar is no object, and an object whose sidecar cannot be removed stays whole.
func (d *Dir) remove(key string) (held bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	err = d.root.Remove(key + metaSuffix)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	held = err == nil
	return held, d.removeFile(key + dataSuffix)
}

// removeFile removes the file name under the root. A file that is not there is
// not an error.
func (d *Dir) removeFile(name string) error {
	if err := d.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// contextReader reads from r as long as ctx has not ended, so that a Put stops
// reading when its caller gives up.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// The limits of the key rules, in bytes.
const (
	maxKeyLen     = 1024
	maxSegmentLen = 200
)

// validKey reports whether key satisfies the key rules of ErrInvalidKey. They are
// the same on every platform: a key is valid everywhere or nowhere.
func validKey(key string) bool {
	if len(key) < 1 || len(key) > maxKeyLen {
		return false
	}
	// The pattern ^[a-z0-9][a-z0-9._/-]*$.
	if !isLowerAlnum(key[0]) {
		return false
	}
	for i := 1; i < len(key); i++ {
		if c := key[i]; !isLowerAlnum(c) && c != '.' && c != '_' && c != '/' && c != '-' {
			return false
		}
	}
	for segment := range strings.SplitSeq(key, "/") {
		if len(segment) < 1 || len(segment) > maxSegmentLen {
			return false
		}
		// Windows drops a final dot of a name and reserves the device names,
		// with any extension.
		if segment[len(segment)-1] == '.' {
			return false
		}
		if stem, _, _ := strings.Cut(segment, "."); isDeviceName(stem) {
			return false
		}
	}
	return true
}

// validPrefix reports whether prefix is a valid key, or a valid key followed by
// one slash.
func validPrefix(prefix string) bool {
	if validKey(prefix) {
		return true
	}
	key, ok := strings.CutSuffix(prefix, "/")
	return ok && validKey(key)
}

// isLowerAlnum reports whether c is a lower-case ASCII letter or a digit.
func isLowerAlnum(c byte) bool {
	return 'a' <= c && c <= 'z' || '0' <= c && c <= '9'
}

// isDeviceName reports whether stem is a Windows device name: con, prn, aux, nul,
// com0 to com9 or lpt0 to lpt9.
func isDeviceName(stem string) bool {
	switch stem {
	case "con", "prn", "aux", "nul":
		return true
	}
	if len(stem) != 4 {
		return false
	}
	return (stem[:3] == "com" || stem[:3] == "lpt") && '0' <= stem[3] && stem[3] <= '9'
}
