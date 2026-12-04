// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

// Package registry holds the embedded tables of coordinate reference
// systems of the EPSG and ESRI authorities and of the coordinate
// operations between their datums.
//
// The tables are generated from the PROJ database by
// internal/cmd/genregistry (run go generate in this directory with PROJ
// installed, no grid files visible to it, and PROJ_GRIDS naming the
// directory of the proj-data grid files; see that command) so that they
// can be used without the PROJ database or any grid file. The
// version of the database they came from is reported by Metadata. The
// EPSG data is used under the EPSG terms of use (see EPSG-TERMS.md in
// the repository root).
//
// For every geographic and projected CRS the CRS table holds a PROJ
// string, its datum (DatumKey) and a reference to the list of
// operations PROJ chooses from to transform it to WGS 84 when no grid is
// available (Entry.ToWGS84): every candidate transformation in PROJ's
// order, each with its area of use, accuracy, name and code. A candidate
// is a sequence of Helmert steps (3 or 7 parameters, or
// Molodensky-Badekas), possibly empty (a null transformation), or a
// ballpark offset. Grid-based operations are left out, as PROJ leaves
// them out when their grids are missing; Flags records that one exists.
// Operations PROJ could use without grids that are not Helmert steps
// (geographic offsets, time-dependent Helmert transformations) are left
// out too and flagged. Lists are shared: a projected CRS refers to the
// same operations as its base geographic CRS, filtered and ordered by
// PROJ for the projected CRS's area of use.
//
// DatumPair gives the same for pairs of datums the database links by a
// direct operation (ED50 and ETRS89, NAD83 and NAD83(2011), ...), where
// PROJ uses those operations instead of going through WGS 84.
//
// Entry.ToWGS84Grids and DatumPairGrids give the lists PROJ chooses from
// with every grid file of proj-data installed, where they differ from the
// grid-free ones: the same kinds of operations plus those that read
// horizontal grids (hgridshift, gridshift, xyzgridshift), each recorded
// as the explicit steps of PROJ's pipeline (Operation.Explicit) with the
// grid files it needs (Operation.Grids). A user of the lists drops the
// operations whose grids are missing, as PROJ does. Operations with
// vertical grids, deformation models, triangulations or time-dependent
// steps are left out and flagged (NotHelmert). Operations that PROJ
// chains with another are named from their parts (Operation.Parts) when
// they are concatenated operations of the database.
//
// The PROJ string of an entry carries, as +towgs84, the first candidate
// when it is a single Helmert step, as PROJ itself writes it; the
// candidates, not those terms, are what the transformation uses.
package registry

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed" // for the registry table
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

//go:generate go run ../cmd/genregistry "-grids=$PROJ_GRIDS" -o .

//go:embed registry.tsv.gz
var data []byte

// Kind tells what sort of CRS an entry is.
type Kind int

// The kinds of CRS in the registry.
const (
	Geographic   Kind = iota // geographic 2D
	Geographic3D             // geographic 3D (used here as 2D)
	Projected
)

// Flags record what the registry's datum terms leave out.
type Flags uint8

// The flags of an entry.
const (
	// GridNeeded: PROJ knows a grid-based transformation to WGS 84 for
	// this CRS, which it uses when the grid is installed; it is not in
	// the grid-free list (ToWGS84) but in ToWGS84Grids when the
	// operation is supported.
	GridNeeded Flags = 1 << iota
	// NotHelmert: PROJ lists a grid-free transformation to WGS 84 that is
	// not made of Helmert steps (a geographic offset or a time-dependent
	// Helmert transformation); it is left out of the candidate list.
	NotHelmert
	// BallparkOnly: PROJ knows no transformation to WGS 84 for this CRS.
	BallparkOnly
)

// Entry is one CRS of the registry.
type Entry struct {
	Auth       string // "EPSG" or "ESRI"
	Code       string
	Kind       Kind
	Deprecated bool
	// UnitDeg is the size of the angular unit of a geographic CRS in
	// degrees (0.9 for grads); 1 for projected CRSs.
	UnitDeg float64
	// Area of use in degrees (West may be greater than East when the area
	// crosses the antimeridian); HasArea is false when there is none.
	West, South, East, North float64
	HasArea                  bool
	Flags                    Flags
	// Transform names the first candidate operation to WGS 84.
	Transform  string
	Name       string
	Alias      string // Esri name of an EPSG CRS, when there is one
	Datum      string // datum name
	DatumAlias string // Esri name of the datum, when there is one
	// Proj is the PROJ string; it is empty when PROJ itself cannot
	// express the CRS as one, and Err then says why.
	Proj string
	Err  string
	// DatumKey is the datum's "AUTH:CODE" ("EPSG:6269"), when known.
	DatumKey string

	opList int // index of the list to WGS 84; -1 none, -2 WGS 84 itself
	// index of the list to WGS 84 with every grid installed; -1 when it
	// is the grid-free list
	gridList int
}

// ID returns "AUTH:CODE".
func (e *Entry) ID() string { return e.Auth + ":" + e.Code }

type table struct {
	meta    map[string]string
	entries []*Entry
	byID    map[string]*Entry
	byName  map[string][]*Entry
	byDatum map[string][]*Entry
	ot      opTable
	err     error
}

var (
	once sync.Once
	tbl  table
)

func load() *table {
	once.Do(func() {
		if tbl.err = tbl.parseOps(opsData); tbl.err == nil {
			tbl.err = tbl.parse(data)
		}
	})
	return &tbl
}

// Err reports a failure to read the embedded table (which would be a
// build problem).
func Err() error { return load().err }

// Lookup returns the entry for an authority ("EPSG", "ESRI", any case)
// and code.
func Lookup(auth string, code string) (*Entry, bool) {
	e, ok := load().byID[strings.ToUpper(auth)+":"+code]
	return e, ok
}

// LookupInt is Lookup with a numeric code.
func LookupInt(auth string, code int) (*Entry, bool) {
	return Lookup(auth, strconv.Itoa(code))
}

// ByName returns the entries whose name or Esri alias matches name,
// ignoring case and punctuation. Non-deprecated EPSG entries come
// first.
func ByName(name string) []*Entry {
	return load().byName[NormalizeName(name)]
}

// ByDatum returns the geographic entries whose datum name or Esri datum
// alias matches name, ignoring case and punctuation, in the same order
// as ByName.
func ByDatum(name string) []*Entry {
	return load().byDatum[NormalizeName(name)]
}

// All returns every entry, ordered by authority and code. The slice is
// shared and must not be modified.
func All() []*Entry { return load().entries }

// Metadata returns the versions recorded by the generator, such as
// "EPSG.VERSION", "EPSG.DATE", "ESRI.VERSION" and "PROJ.VERSION".
func Metadata() map[string]string {
	m := map[string]string{}
	for k, v := range load().meta {
		m[k] = v
	}
	return m
}

// NormalizeName folds a CRS or datum name for matching: lower case, with
// every run of characters other than letters and digits turned into one
// underscore, and a leading "gcs_" or "d_" (Esri prefixes) removed.
func NormalizeName(s string) string {
	var b strings.Builder
	sep := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
			if sep && b.Len() > 0 {
				b.WriteByte('_')
			}
			sep = false
			b.WriteRune(r)
		} else {
			sep = true
		}
	}
	n := b.String()
	for _, p := range []string{"gcs_", "d_"} {
		n = strings.TrimPrefix(n, p)
	}
	return n
}

func (t *table) parse(gz []byte) error {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return fmt.Errorf("registry: %v", err)
	}
	t.meta = map[string]string{}
	t.byID = map[string]*Entry{}
	t.byName = map[string][]*Entry{}
	t.byDatum = map[string][]*Entry{}

	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	line := 0
	for sc.Scan() {
		line++
		s := sc.Text()
		if strings.HasPrefix(s, "#") {
			if kv := strings.SplitN(strings.TrimSpace(s[1:]), "=", 2); len(kv) == 2 && !strings.Contains(kv[0], " ") {
				t.meta[kv[0]] = kv[1]
			}
			continue
		}
		f := strings.Split(s, "\t")
		if len(f) != 19 {
			return fmt.Errorf("registry: line %d: %d fields", line, len(f))
		}
		e := &Entry{Auth: f[0], Code: f[1], Deprecated: f[3] == "1",
			Transform: f[10], Name: f[11], Alias: f[12], Datum: f[13], DatumAlias: f[14]}
		switch f[2] {
		case "G":
			e.Kind = Geographic
		case "G3":
			e.Kind = Geographic3D
		case "P":
			e.Kind = Projected
		default:
			return fmt.Errorf("registry: line %d: kind %q", line, f[2])
		}
		if e.UnitDeg, err = strconv.ParseFloat(f[4], 64); err != nil {
			return fmt.Errorf("registry: line %d: %v", line, err)
		}
		if f[5] != "" {
			var v [4]float64
			for i := range v {
				if v[i], err = strconv.ParseFloat(f[5+i], 64); err != nil {
					return fmt.Errorf("registry: line %d: %v", line, err)
				}
			}
			e.West, e.South, e.East, e.North, e.HasArea = v[0], v[1], v[2], v[3], true
		}
		e.Flags = parseFlags(f[9])
		e.DatumKey = f[15]
		switch f[16] {
		case "":
			e.opList = -1
		case "=":
			e.opList = -2
		default:
			i, err := strconv.Atoi(f[16])
			if err != nil || i < 0 || i >= len(t.ot.lists) {
				return fmt.Errorf("registry: line %d: operation list %q", line, f[16])
			}
			e.opList = i
		}
		e.gridList = -1
		if f[17] != "" {
			i, err := strconv.Atoi(f[17])
			if err != nil || i < 0 || i >= len(t.ot.lists) {
				return fmt.Errorf("registry: line %d: grid operation list %q", line, f[17])
			}
			e.gridList = i
		}
		if strings.HasPrefix(f[18], "!") {
			e.Err = f[18][1:]
		} else {
			e.Proj = f[18]
		}
		t.entries = append(t.entries, e)
		t.byID[e.ID()] = e
		addName(t.byName, e.Name, e)
		addName(t.byName, e.Alias, e)
		if e.Kind != Projected {
			addName(t.byDatum, e.Datum, e)
			addName(t.byDatum, e.DatumAlias, e)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("registry: %v", err)
	}
	for _, m := range []map[string][]*Entry{t.byName, t.byDatum} {
		for _, list := range m {
			sort.SliceStable(list, func(i, j int) bool { return rank(list[i]) < rank(list[j]) })
		}
	}
	return nil
}

func parseFlags(s string) Flags {
	var f Flags
	for _, c := range s {
		switch c {
		case 'g':
			f |= GridNeeded
		case 'x':
			f |= NotHelmert
		case 'b':
			f |= BallparkOnly
		}
	}
	return f
}

func addName(m map[string][]*Entry, name string, e *Entry) {
	if name == "" {
		return
	}
	k := NormalizeName(name)
	for _, x := range m[k] {
		if x == e {
			return
		}
	}
	m[k] = append(m[k], e)
}

// rank orders matches: usable before unusable, current before
// deprecated, EPSG before ESRI, 2D before 3D, then by number.
func rank(e *Entry) int {
	r := 0
	if e.Proj == "" {
		r += 8
	}
	if e.Deprecated {
		r += 4
	}
	if e.Auth != "EPSG" {
		r += 2
	}
	if e.Kind == Geographic3D {
		r++
	}
	return r
}
