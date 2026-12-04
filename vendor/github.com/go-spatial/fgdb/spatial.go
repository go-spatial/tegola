// Spatial queries: the .spx spatial index and the stored bounding box test.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/filegdbindex.cpp
// (FileGDBSpatialIndexIteratorImpl: Init, GetScaledCoord, ReadNewXRange,
// FindMinMaxIdx, FindPages, GetNextRow) and filegdbtable.cpp
// (InstallFilterEnvelope, GetMinMaxProjYForSpatialIndex,
// DoesGeometryIntersectsFilterEnvelope).
// Original author: Even Rouault.
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"
)

// spatialIndex is an opened, validated .spx file.
type spatialIndex struct {
	bt         *btree
	grid       []float64 // grid resolutions in use (leading positive values)
	yMin, yMax float64   // northing clamp of the projection
}

// maxSpatialColumns bounds the number of index columns (grid levels times
// scaled X positions) a query walks before it falls back to a scan.
const maxSpatialColumns = 1 << 16

// ErrNoSpatialIndex is returned by SpatialIndexLookup when the table has no
// usable .spx file.
var ErrNoSpatialIndex = errors.New("fgdb: no usable spatial index")

func (t *Table) spatial() (*spatialIndex, error) {
	t.spxOnce.Do(func() { t.spx, t.spxErr = t.openSpatialIndex() })
	return t.spx, t.spxErr
}

func (t *Table) openSpatialIndex() (*spatialIndex, error) {
	if t.db == nil || t.GeomField < 0 {
		return nil, fmt.Errorf("%w: no geometry column", ErrNoSpatialIndex)
	}
	if !t.t.reliableOID {
		return nil, fmt.Errorf("%w: FIDs of this table are not reliable", ErrNoSpatialIndex)
	}
	name := t.t.base + ".spx"
	t.db.mu.Lock()
	ok := t.db.src.exists(name)
	var f file
	var err error
	if ok {
		f, err = t.db.src.open(name)
	}
	t.db.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: no .spx file", ErrNoSpatialIndex)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoSpatialIndex, err)
	}
	bt, err := openBtree(f, false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoSpatialIndex, err)
	}
	if bt.valueSize != 8 {
		return nil, fmt.Errorf("%w: value size %d", ErrNoSpatialIndex, bt.valueSize)
	}
	gi := t.Fields[t.GeomField].Geom
	si := &spatialIndex{bt: bt, yMin: -math.MaxFloat64, yMax: math.MaxFloat64}
	for _, g := range gi.GridResolution {
		if !(g > 0) {
			break
		}
		si.grid = append(si.grid, g)
	}
	isPosInt := func(x float64) bool { return x >= 0 && x <= math.MaxInt32 }
	if len(si.grid) == 0 || math.IsNaN(gi.XMin) ||
		!isPosInt(si.scaled(0.5*(gi.XMin+gi.XMax), 0)) ||
		!isPosInt(si.scaled(0.5*(gi.YMin+gi.YMax), 0)) {
		return nil, fmt.Errorf("%w: invalid grid resolution", ErrNoSpatialIndex)
	}
	if err := bt.checkDepth1(t.t.totalCount); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoSpatialIndex, err)
	}
	si.yMin, si.yMax = projYClamp(gi.WKT)
	return si, nil
}

// scaled is GetScaledCoord.
func (si *spatialIndex) scaled(c float64, grid int) float64 {
	return (c/si.grid[0] + (1 << 29)) / (si.grid[grid] / si.grid[0])
}

func clampInt32(v float64) int64 {
	if !(v > 0) {
		return 0
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int64(v)
}

// findMinMaxIdx is FindMinMaxIdx: the range of values in [minVal, maxVal]
// among n sorted int64 values starting at b.
func findMinMaxIdx(b []byte, n int, minVal, maxVal int64) (int, int, bool) {
	get := func(i int) int64 { return i64(b[8*i:]) }
	lo, hi := 0, n-1
	for hi-lo >= 2 {
		m := (lo + hi) / 2
		if get(m) <= maxVal {
			lo = m
		} else {
			hi = m
		}
	}
	for get(hi) > maxVal {
		hi--
		if hi < 0 {
			return 0, 0, false
		}
	}
	maxIdx := hi
	lo = 0
	for hi-lo >= 2 {
		m := (lo + hi) / 2
		if get(m) >= minVal {
			hi = m
		} else {
			lo = m
		}
	}
	for get(lo) < minVal {
		lo++
		if lo == n {
			return 0, 0, false
		}
	}
	return lo, maxIdx, true
}

// lookup returns the sorted, distinct FIDs the index gives for env, or ok
// false when the query would walk too many columns.
func (si *spatialIndex) lookup(env Envelope, total int64) (fids []int64, ok bool, err error) {
	env.MinY = math.Min(math.Max(env.MinY, si.yMin), si.yMax)
	env.MaxY = math.Min(math.Max(env.MaxY, si.yMin), si.yMax)
	cols := 0
	for g := range si.grid {
		cols += int(clampInt32(si.scaled(env.MaxX, g))-clampInt32(si.scaled(env.MinX, g))) + 1
		if cols > maxSpatialColumns {
			return nil, false, nil
		}
	}
	bt := si.bt
	if bt.valueCount == 0 {
		return nil, true, nil
	}
	cache := map[uint64][]byte{}
	cached := bt.withCache(cache)
	for g := range si.grid {
		x0 := clampInt32(si.scaled(env.MinX, g))
		x1 := clampInt32(si.scaled(env.MaxX, g))
		y0 := uint64(clampInt32(si.scaled(env.MinY, g)))
		y1 := uint64(clampInt32(si.scaled(env.MaxY, g)))
		for x := x0; x <= x1; x++ {
			v1 := uint64(g)<<62 | uint64(x)<<31 | y0
			v2 := uint64(g)<<62 | uint64(x)<<31 | y1
			// GDAL swaps the two bounds for grid levels 2 and 3 ("reverse
			// order due to negative sign"). Keys are written and sorted as
			// signed int64 with the same layout at every level, so within
			// one level v1 <= v2 as int64 too, and the swap makes any query
			// spanning more than one Y cell at those levels find nothing
			// (seen on a test suite fixture: GDAL 3.13 misses a polygon
			// with its spatial index that it finds without). Not swapped.
			minVal, maxVal := int64(v1), int64(v2)
			find := func(level int, pg []byte, nSub int) (int, int) {
				if bt.depth == 1 {
					return 0, 0
				}
				if i64(pg[bt.offsetFirstVal:]) > maxVal {
					var p0 uint64
					if bt.version == 1 {
						p0 = uint64(u32(pg[bt.leafHdr:]))
					} else {
						p0 = u64(pg[bt.leafHdr:])
					}
					if nSub == 1 && p0 == 0 {
						return 0, 0
					}
					return 0, 1
				}
				first, last, ok := findMinMaxIdx(pg[bt.offsetFirstVal:], nSub, minVal, maxVal)
				if !ok {
					return nSub, nSub
				}
				if last < nSub {
					last++
				}
				return first, last
			}
			leaf := func(pg []byte, n int) (bool, error) {
				lo, hi, ok := findMinMaxIdx(pg[bt.offsetFirstVal:], n, minVal, maxVal)
				if !ok || lo > hi {
					// The C++ moves to the next column here.
					return false, nil
				}
				for i := lo; i <= hi; i++ {
					fid := bt.leafOID(pg, i)
					if fid < 1 || fid > uint64(total) {
						return false, corruptf("spatial index references FID %d beyond %d", fid, total)
					}
					fids = append(fids, int64(fid))
				}
				return true, nil
			}
			if err := cached.walk(find, leaf); err != nil {
				return nil, false, err
			}
		}
	}
	slices.Sort(fids)
	return slices.Compact(fids), true, nil
}

// withCache returns a copy of the B-tree whose page reads go through a
// bounded per query cache.
func (bt *btree) withCache(cache map[uint64][]byte) *btree {
	c := *bt
	c.cache = cache
	return &c
}

// bboxFilter is the filter envelope in the integer units of the stored
// geometry bounding boxes (InstallFilterEnvelope).
type bboxFilter struct {
	xmin, xmax, ymin, ymax uint64
	none                   bool // the envelope lies wholly below the origin, or is inverted
}

func newBBoxFilter(env Envelope, gi *GeomInfo) bboxFilter {
	var f bboxFilter
	// GDAL converts a negative double to an unsigned integer here, which
	// is undefined in C++ (it saturates to 0 on arm64 and makes a box
	// below the origin match geometries touching the origin row).
	f.none = env.MaxX < gi.XOrigin || env.MaxY < gi.YOrigin || env.MinX > env.MaxX || env.MinY > env.MaxY || math.IsNaN(env.MinX+env.MinY+env.MaxX+env.MaxY)
	conv := func(v, origin float64) uint64 {
		r := 0.5 + (v-origin)*gi.XYScale
		if !(r < math.MaxUint64) {
			return math.MaxUint64
		}
		if !(r > 0) {
			return 0
		}
		return uint64(r)
	}
	if env.MinX >= gi.XOrigin {
		f.xmin = conv(env.MinX, gi.XOrigin)
	}
	if env.MaxX-gi.XOrigin < math.MaxUint64/gi.XYScale {
		f.xmax = conv(env.MaxX, gi.XOrigin)
	} else {
		f.xmax = math.MaxUint64
	}
	if env.MinY >= gi.YOrigin {
		f.ymin = conv(env.MinY, gi.YOrigin)
	}
	if env.MaxY-gi.YOrigin < math.MaxUint64/gi.XYScale {
		f.ymax = conv(env.MaxY, gi.YOrigin)
	} else {
		f.ymax = math.MaxUint64
	}
	return f
}

// intersects is DoesGeometryIntersectsFilterEnvelope, except that empty
// geometries (and the NULL shape type) do not match: OGR drops them in
// its own geometry filter afterwards.
func (f bboxFilter) intersects(b []byte) bool {
	if f.none {
		return false
	}
	p := 0
	gt, ok := readVarUint32(b, &p)
	if !ok {
		return false
	}
	toSkip := 0
	switch gt & 0xff {
	case shptNull:
		return false
	case shptPoint, shptPointM, shptPointZ, shptPointZM, shptGeneralPoint:
		x, ok := readVarUint64(b, &p)
		if !ok || x == 0 {
			return false
		}
		x--
		if x < f.xmin || x > f.xmax {
			return false
		}
		y, ok := readVarUint64(b, &p)
		if !ok {
			return false
		}
		y--
		return y >= f.ymin && y <= f.ymax
	case shptMultiPoint, shptMultiPointM, shptMultiPointZ, shptMultiPointZM, shptGeneralMultiPoint:
		// GDAL lets general multipoints through to its exact test; the
		// bounding box is read like any multipoint's here.
	case shptArc, shptArcM, shptArcZ, shptArcZM, shptPolygon, shptPolygonM, shptPolygonZ, shptPolygonZM:
		toSkip = 1
	case shptGeneralPolyline, shptGeneralPolygon:
		toSkip = 1
		if gt&extShapeCurveFlag != 0 {
			toSkip = 2
		}
	case shptGeneralMultiPatch, shptMultiPatch, shptMultiPatchM:
		toSkip = 2
	default:
		return true
	}
	n, ok := readVarUint32(b, &p)
	if !ok || n == 0 {
		return false
	}
	if !skipVarUint(b, &p, toSkip) {
		return true
	}
	var v [4]uint64
	for i := range v {
		if v[i], ok = readVarUint64(b, &p); !ok {
			return true
		}
	}
	if v[0] > f.xmax || v[1] > f.ymax || v[0]+v[2] < f.xmin || v[1]+v[3] < f.ymin {
		return false
	}
	return true
}

// SpatialIndexLookup returns, sorted and distinct, the FIDs the .spx
// spatial index gives as candidates for env, without reading the table.
// Candidates are by index cell, so they include rows whose geometry does
// not reach env. It returns an error wrapping ErrNoSpatialIndex when the
// table has no usable index or the query would walk too many index cells.
func (t *Table) SpatialIndexLookup(env Envelope) ([]int64, error) {
	si, err := t.spatial()
	if err != nil {
		return nil, err
	}
	fids, ok, err := si.lookup(env, t.t.totalCount)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoSpatialIndex, err)
	}
	if !ok {
		return nil, fmt.Errorf("%w: query covers too many index cells", ErrNoSpatialIndex)
	}
	return fids, nil
}

// HasSpatialIndex reports whether the table has a .spx file that Query
// can use.
func (t *Table) HasSpatialIndex() bool {
	_, err := t.spatial()
	return err == nil
}

// Query iterates, in FID order, over the rows whose stored geometry
// bounding box intersects env (bounds included). Rows with a NULL or empty
// geometry never match. It uses the .spx spatial index when the table has
// a usable one and scans the table otherwise; either way the test is made
// on the bounding box stored with each geometry, in the integer units of
// the geometry column, as OGR does before its own exact test. This is an
// envelope test: a polygon whose bounding box meets env matches even if
// the polygon itself does not.
func (t *Table) Query(env Envelope) iter.Seq2[*Row, error] {
	return t.query(env, nil)
}

// QueryFields is Query for a reader that needs only some fields: the rows
// it yields have the geometry and the fields listed (indexes into Fields),
// and nil for every other value. On a wide table this is much the cheaper.
func (t *Table) QueryFields(env Envelope, fields []int) iter.Seq2[*Row, error] {
	want := make([]bool, len(t.Fields))
	for _, i := range fields {
		if i >= 0 && i < len(want) {
			want[i] = true
		}
	}
	if t.GeomField >= 0 {
		want[t.GeomField] = true
	}
	return t.query(env, want)
}

func (t *Table) query(env Envelope, want []bool) iter.Seq2[*Row, error] {
	return func(yield func(*Row, error) bool) {
		if t.GeomField < 0 {
			yield(nil, errors.New("fgdb: table has no geometry column"))
			return
		}
		filt := newBBoxFilter(env, t.Fields[t.GeomField].Geom)
		test := func(blob []byte) (bool, error) {
			g, ok, err := t.rawGeometry(blob)
			if err != nil || !ok {
				return false, err
			}
			return filt.intersects(g), nil
		}
		emit := func(fid int64, blob []byte) bool {
			ok, err := test(blob)
			if err != nil {
				yield(nil, err)
				return false
			}
			if !ok {
				return true
			}
			row, err := t.decodeRowFields(fid, blob, want)
			if err != nil {
				yield(nil, err)
				return false
			}
			return yield(row, nil)
		}
		if si, err := t.spatial(); err == nil {
			if fids, ok, err := si.lookup(env, t.t.totalCount); err == nil && ok {
				for _, fid := range fids {
					blob, err := t.t.readRowBlob(fid - 1)
					if err != nil {
						yield(nil, err)
						return
					}
					if blob == nil {
						continue
					}
					if !emit(fid, blob) {
						return
					}
				}
				return
			}
		}
		for iRow := int64(0); iRow < t.t.totalCount; iRow++ {
			iRow = t.t.nextBlockRow(iRow)
			if iRow >= t.t.totalCount {
				return
			}
			blob, err := t.t.readRowBlob(iRow)
			if err != nil {
				yield(nil, err)
				return
			}
			if blob == nil {
				continue
			}
			if !emit(iRow+1, blob) {
				return
			}
		}
	}
}

// wktNode is a node of a WKT1 tree.
type wktNode struct {
	name string
	args []string // quoted strings unquoted, numbers as text
	kids []*wktNode
}

func parseWKT1(s string) *wktNode {
	p := 0
	var node func(depth int) *wktNode
	node = func(depth int) *wktNode {
		if depth > 32 {
			return nil
		}
		st := p
		for p < len(s) && s[p] != '[' && s[p] != '(' && s[p] != ',' && s[p] != ']' && s[p] != ')' {
			p++
		}
		n := &wktNode{name: strings.TrimSpace(s[st:p])}
		if p >= len(s) || (s[p] != '[' && s[p] != '(') {
			return n
		}
		p++
		for p < len(s) {
			for p < len(s) && s[p] == ' ' {
				p++
			}
			if p >= len(s) {
				return n
			}
			switch {
			case s[p] == '"':
				e := strings.IndexByte(s[p+1:], '"')
				if e < 0 {
					return n
				}
				n.args = append(n.args, s[p+1:p+1+e])
				p += e + 2
			default:
				st := p
				for p < len(s) && s[p] != '[' && s[p] != '(' && s[p] != ',' && s[p] != ']' && s[p] != ')' {
					p++
				}
				if p < len(s) && (s[p] == '[' || s[p] == '(') {
					p = st
					k := node(depth + 1)
					if k == nil {
						return n
					}
					n.kids = append(n.kids, k)
				} else {
					n.args = append(n.args, strings.TrimSpace(s[st:p]))
				}
			}
			if p >= len(s) {
				return n
			}
			if s[p] == ',' {
				p++
				continue
			}
			if s[p] == ']' || s[p] == ')' {
				p++
				return n
			}
		}
		return n
	}
	return node(0)
}

func (n *wktNode) kid(name string) *wktNode {
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if strings.EqualFold(k.name, name) {
			return k
		}
	}
	return nil
}

func (n *wktNode) find(name string) *wktNode {
	if n == nil {
		return nil
	}
	if strings.EqualFold(n.name, name) {
		return n
	}
	for _, k := range n.kids {
		if f := k.find(name); f != nil {
			return f
		}
	}
	return nil
}

func (n *wktNode) num(i int) float64 {
	if n == nil || i >= len(n.args) {
		return math.NaN()
	}
	v, err := strconv.ParseFloat(n.args[i], 64)
	if err != nil {
		return math.NaN()
	}
	return v
}

// projYClamp is GetMinMaxProjYForSpatialIndex: the northing range Esri
// software clamps geometries to when it builds the .spx, for Transverse
// Mercator (the poles) and Mercator (latitude 89.9) projections. Other
// projections are not clamped.
func projYClamp(wkt string) (float64, float64) {
	lo, hi := -math.MaxFloat64, math.MaxFloat64
	if wkt == "" || wkt[0] == '{' || !strings.HasPrefix(strings.ToUpper(wkt), "PROJCS[") {
		return lo, hi
	}
	root := parseWKT1(wkt)
	proj := root.kid("PROJECTION")
	if proj == nil || len(proj.args) == 0 {
		return lo, hi
	}
	param := func(name string, def float64) float64 {
		for _, k := range root.kids {
			if strings.EqualFold(k.name, "PARAMETER") && len(k.args) == 2 && strings.EqualFold(k.args[0], name) {
				return k.num(1)
			}
		}
		return def
	}
	sph := root.find("SPHEROID")
	a, invf := sph.num(1), sph.num(2)
	if math.IsNaN(a) || a <= 0 {
		return lo, hi
	}
	var e2 float64
	if invf > 0 {
		f := 1 / invf
		e2 = 2*f - f*f
	}
	unit := 1.0
	if u := root.kid("UNIT"); u != nil {
		if v := u.num(1); v > 0 {
			unit = v
		}
	}
	fn := param("False_Northing", 0)
	switch strings.ToLower(proj.args[0]) {
	case "transverse_mercator", "gauss_kruger":
		k0 := param("Scale_Factor", 1)
		lat0 := param("Latitude_Of_Origin", 0) * math.Pi / 180
		m0 := meridianArc(a, e2, lat0)
		mp := meridianArc(a, e2, math.Pi/2)
		lo = fn + k0*(-mp-m0)/unit
		hi = fn + k0*(mp-m0)/unit
	case "mercator", "mercator_auxiliary_sphere", "mercator_1sp", "mercator_2sp":
		name := strings.ToLower(proj.args[0])
		e := math.Sqrt(e2)
		k0 := 1.0
		switch name {
		case "mercator_auxiliary_sphere":
			// Imported as the spherical Popular Visualisation Pseudo
			// Mercator on the semi-major axis.
			e = 0
		case "mercator_1sp":
			k0 = param("Scale_Factor", 1)
		default:
			sp := param("Standard_Parallel_1", 0) * math.Pi / 180
			k0 = math.Cos(sp) / math.Sqrt(1-e2*math.Sin(sp)*math.Sin(sp))
		}
		y := func(latDeg float64) float64 {
			phi := latDeg * math.Pi / 180
			s := math.Sin(phi)
			v := math.Atanh(s)
			if e > 0 {
				v -= e * math.Atanh(e*s)
			}
			return fn + a*k0*v/unit
		}
		lo, hi = y(-89.9), y(89.9)
	}
	return lo, hi
}

// meridianArc is the distance along the meridian from the equator to
// latitude phi (radians).
func meridianArc(a, e2, phi float64) float64 {
	e4 := e2 * e2
	e6 := e4 * e2
	return a * ((1-e2/4-3*e4/64-5*e6/256)*phi -
		(3*e2/8+3*e4/32+45*e6/1024)*math.Sin(2*phi) +
		(15*e4/256+45*e6/1024)*math.Sin(4*phi) -
		(35*e6/3072)*math.Sin(6*phi))
}
