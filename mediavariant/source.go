package mediavariant

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Source opens the ORIGINAL file for a relative, already-validated slash path
// (e.g. "products/ab/<sha256>.png"). It must never read from the network.
// The returned reader is positioned at 0.
type Source interface {
	Open(rel string) (rc io.ReadSeekCloser, size int64, mtime time.Time, err error)
}

// ErrNotRegular is returned by sources for directories and other non-files.
var ErrNotRegular = errors.New("mediavariant: not a regular file")

// DirSource serves files below a directory. Resolution goes through os.Root
// (Go 1.24+): a `..` or a symlink that leaves the directory is refused by the
// operating-system-level checks of os.Root, not by string inspection alone.
type DirSource struct {
	root *os.Root
	deny []string
}

// NewDirSource opens dir as the confinement root. `deny` lists directory names
// that must stay unreachable even through a symlink inside the root (default:
// "private"); the handler already refuses them by name, this is the second layer.
func NewDirSource(dir string, deny ...string) (*DirSource, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("mediavariant: open root: %w", err)
	}
	if len(deny) == 0 {
		deny = []string{"private"}
	}
	return &DirSource{root: r, deny: deny}, nil
}

// Close releases the root handle.
func (d *DirSource) Close() error { return d.root.Close() }

// Open implements Source.
func (d *DirSource) Open(rel string) (io.ReadSeekCloser, int64, time.Time, error) {
	if rel == "" || strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
		return nil, 0, time.Time{}, fs.ErrNotExist
	}
	if d.viaDenied(rel) {
		return nil, 0, time.Time{}, fs.ErrNotExist
	}
	f, err := d.root.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, time.Time{}, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, 0, time.Time{}, ErrNotRegular
	}
	return f, st.Size(), st.ModTime(), nil
}

// viaDenied reports whether any component of rel is a symlink whose target
// passes through a denied directory (os.Root already keeps links inside the
// root; this stops an internal link from reaching public/private).
func (d *DirSource) viaDenied(rel string) bool {
	segs := strings.Split(rel, "/")
	for i := range segs {
		prefix := filepath.FromSlash(strings.Join(segs[:i+1], "/"))
		st, err := d.root.Lstat(prefix)
		if err != nil || st.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		target, err := d.root.Readlink(prefix)
		if err != nil {
			return true
		}
		for _, ts := range strings.FieldsFunc(target, func(r rune) bool { return r == '/' || r == '\\' }) {
			ts = strings.ToLower(strings.TrimRight(ts, ". "))
			for _, dn := range d.deny {
				if ts == strings.ToLower(dn) {
					return true
				}
			}
		}
	}
	return false
}
