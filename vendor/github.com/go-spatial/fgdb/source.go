package fgdb

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// file is a random access, read only file. Every read goes through ReadAt,
// so a file can be shared by concurrent readers.
type file interface {
	io.ReaderAt
	Size() int64
}

type fsFile struct {
	r    io.ReaderAt
	size int64
	c    io.Closer
}

func (f *fsFile) ReadAt(p []byte, off int64) (int, error) { return f.r.ReadAt(p, off) }
func (f *fsFile) Size() int64                             { return f.size }

// source opens the files of one .gdb directory.
type source struct {
	fsys   fs.FS
	dir    string
	closer io.Closer
	opened []io.Closer
}

// maxInMemoryFile bounds the size of a file that has to be read into memory
// because its fs.File has no ReadAt (for example a deflated zip member).
const maxInMemoryFile = 4 << 30

func (s *source) name(n string) string {
	if s.dir == "." || s.dir == "" {
		return n
	}
	return path.Join(s.dir, n)
}

func (s *source) exists(n string) bool {
	_, err := fs.Stat(s.fsys, s.name(n))
	return err == nil
}

func (s *source) open(n string) (file, error) {
	f, err := s.fsys.Open(s.name(n))
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if ra, ok := f.(io.ReaderAt); ok {
		s.opened = append(s.opened, f)
		return &fsFile{r: ra, size: st.Size(), c: f}, nil
	}
	defer f.Close()
	if st.Size() > maxInMemoryFile {
		return nil, fmt.Errorf("fgdb: %s: too large to buffer (%d bytes)", n, st.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxInMemoryFile))
	if err != nil {
		return nil, err
	}
	return &fsFile{r: bytes.NewReader(data), size: int64(len(data))}, nil
}

func (s *source) close() error {
	var errs []error
	for _, c := range s.opened {
		errs = append(errs, c.Close())
	}
	s.opened = nil
	if s.closer != nil {
		errs = append(errs, s.closer.Close())
		s.closer = nil
	}
	return errors.Join(errs...)
}

// findGDBDir locates the directory holding a00000001.gdbtable: the root, or
// a directory below it (a .gdb directory inside a zip, for example).
func findGDBDir(fsys fs.FS) (string, error) {
	const sys = "a00000001.gdbtable"
	if _, err := fs.Stat(fsys, sys); err == nil {
		return ".", nil
	}
	found := ""
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && strings.Count(p, "/") > 3 {
			return fs.SkipDir
		}
		if !d.IsDir() && path.Base(p) == sys {
			found = path.Dir(p)
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("fgdb: no %s found: not a file geodatabase", sys)
	}
	return found, nil
}

func newSource(fsys fs.FS, closer io.Closer) (*source, error) {
	dir, err := findGDBDir(fsys)
	if err != nil {
		if closer != nil {
			closer.Close()
		}
		return nil, err
	}
	return &source{fsys: fsys, dir: dir, closer: closer}, nil
}

func openPath(p string) (*source, error) {
	st, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		if strings.HasSuffix(strings.ToLower(p), ".zip") {
			zr, err := zip.OpenReader(p)
			if err != nil {
				return nil, err
			}
			return newSource(zr, zr)
		}
		// A path to a .gdbtable inside a .gdb directory.
		return newSource(os.DirFS(path.Dir(p)), nil)
	}
	return newSource(os.DirFS(p), nil)
}
