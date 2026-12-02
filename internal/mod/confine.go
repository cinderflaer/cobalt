package mod

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Size caps for files read from a mod directory.
const (
	maxManifestBytes = 256 << 10
	maxScriptBytes   = 4 << 20
	maxStyleBytes    = 4 << 20
	maxFilterBytes   = 64 << 20
)

// readModFile reads name from fsys, refusing files larger than max.
func readModFile(fsys fs.FS, name string, max int64) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s: file exceeds %d bytes", name, max)
	}
	return data, nil
}

// confinedFS is a read-only fs.FS over a directory that refuses to follow
// symlinks leading outside the directory.
type confinedFS struct{ root string }

func newConfinedFS(dir string) (fs.FS, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(real)
	if err != nil {
		return nil, err
	}
	return confinedFS{root: abs}, nil
}

func (c confinedFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	full := filepath.Join(c.root, filepath.FromSlash(name))
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(c.root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errors.Join(fs.ErrPermission, errors.New("path escapes mod directory"))}
	}
	return os.Open(real)
}
