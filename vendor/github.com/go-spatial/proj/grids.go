// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package proj

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/go-spatial/proj/internal/grid"
)

// GridSource finds PROJ's grid files (the GeoTIFF files of the proj-data
// package, such as us_noaa_conus.tif) by name in local directories. A
// Transformer built with a GridSource uses the grid-based datum
// operations PROJ would use with the same files installed; without one
// it uses the grid-free operations only, as PROJ does with no grid.
//
// Files are read on first use and kept in memory; a GridSource is safe
// for concurrent use. Nothing is ever fetched over the network, and no
// environment variable is read unless the caller asks for it with
// GridSourceFromEnv.
type GridSource struct {
	dirs  []string
	mu    sync.Mutex
	files map[string]*gridFile
}

// NewGridSource returns a GridSource that looks for grid files in the
// directories, in order.
func NewGridSource(dirs ...string) *GridSource {
	return &GridSource{dirs: append([]string(nil), dirs...), files: map[string]*gridFile{}}
}

// GridSourceFromEnv returns a GridSource over the directories of the
// PROJ_DATA environment variable (or, when it is not set, PROJ_LIB), as
// PROJ reads them: a list separated by the system's path list separator.
// It returns nil when neither is set.
func GridSourceFromEnv() *GridSource {
	v := os.Getenv("PROJ_DATA")
	if v == "" {
		v = os.Getenv("PROJ_LIB")
	}
	if v == "" {
		return nil
	}
	return NewGridSource(filepath.SplitList(v)...)
}

var defaultGrids atomic.Pointer[GridSource]

// SetDefaultGridSource sets the GridSource that NewTransformer uses; nil
// (the initial value) means no grids.
func SetDefaultGridSource(g *GridSource) { defaultGrids.Store(g) }

// DefaultGridSource returns the GridSource NewTransformer uses, or nil.
func DefaultGridSource() *GridSource { return defaultGrids.Load() }

// Dirs returns the directories searched, in order.
func (g *GridSource) Dirs() []string { return append([]string(nil), g.dirs...) }

// Has reports whether a grid file of that name exists in one of the
// directories.
func (g *GridSource) Has(name string) bool {
	if g == nil {
		return false
	}
	return g.file(name) != nil
}

// file returns the grid file of that name, or nil when it is not found.
func (g *GridSource) file(name string) *gridFile {
	name = strings.TrimPrefix(name, "@")
	g.mu.Lock()
	defer g.mu.Unlock()
	if f, ok := g.files[name]; ok {
		return f
	}
	var f *gridFile
	if name != "" && !strings.ContainsAny(name, `/\`) {
		for _, d := range g.dirs {
			p := filepath.Join(d, name)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				f = &gridFile{name: name, path: p}
				break
			}
		}
	}
	g.files[name] = f
	return f
}

// gridFile is one grid file, read on first use in each of the two
// forms PROJ reads grids in.
type gridFile struct {
	name, path string

	hOnce sync.Once
	hSet  *grid.Set
	hErr  error

	gOnce sync.Once
	gSet  *grid.GSet
	gErr  error
}

// hgrid returns the file as a horizontal shift grid (hgridshift).
func (f *gridFile) hgrid() (*grid.Set, error) {
	f.hOnce.Do(func() {
		data, err := os.ReadFile(f.path)
		if err != nil {
			f.hErr = err
			return
		}
		f.hSet, f.hErr = grid.Open(f.name, data)
	})
	return f.hSet, f.hErr
}

// generic returns the file as a generic grid (gridshift, xyzgridshift).
func (f *gridFile) generic() (*grid.GSet, error) {
	f.gOnce.Do(func() {
		data, err := os.ReadFile(f.path)
		if err != nil {
			f.gErr = err
			return
		}
		f.gSet, f.gErr = grid.OpenGeneric(f.name, data)
	})
	return f.gSet, f.gErr
}
