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
}

// NewDirSource opens dir as the confinement root.
func NewDirSource(dir string) (*DirSource, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("mediavariant: open root: %w", err)
	}
	return &DirSource{root: r}, nil
}

// Close releases the root handle.
func (d *DirSource) Close() error { return d.root.Close() }

// Open implements Source.
func (d *DirSource) Open(rel string) (io.ReadSeekCloser, int64, time.Time, error) {
	if rel == "" || strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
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
