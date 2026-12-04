// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package proj

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/go-spatial/proj/core"
	"github.com/go-spatial/proj/support"
)

// Transformer converts coordinates from one CRS to another.
//
// The path is: inverse projection of the source (or the source's
// longitude and latitude), then, when the datums differ, a datum
// transformation, then the forward projection of the target.
//
// The datum transformation is chosen per point the way PROJ's
// proj_create_crs_to_crs and proj_trans choose it: the Transformer holds
// every candidate operation PROJ would consider (null transformations, 3
// and 7 parameter Helmert transformations, grid shifts when a GridSource
// provides their grids, and their combinations through WGS 84, from the
// embedded registry), and for each point it applies the one with the best
// accuracy among those whose area of use holds the point (see
// OperationAt). When a grid does not cover the point, the next best is
// tried, as proj_trans does. An explicit +towgs84 in a PROJ string, or a
// TOWGS84 in WKT, is used as the only operation for that side. Without a
// GridSource no grid shift is applied (as PROJ with no grid installed);
// Accuracy reports when PROJ would use one and which grid files it would
// read.
//
// Heights are not carried: input points are taken at height 0 on the
// source ellipsoid, as cs2cs does with two-dimensional input.
//
// A Transformer is safe for concurrent use; Transform does not allocate
// and takes no locks.
type Transformer struct {
	src, dst *CRS
	grids    *GridSource
	ops      []candidate
	ch       chooser
	identity bool         // the one operation changes nothing
	gridNote []string     // see gridNotes
	last     atomic.Int32 // operation used last, tested first
	acc      Accuracy
}

// Accuracy describes how far a Transformer is from PROJ's best
// transformation between the same two systems.
type Accuracy struct {
	// Approximate is true when the result may differ from PROJ's best
	// transformation by more than the projection arithmetic: PROJ would
	// use a grid-based transformation if its grid were installed, a datum
	// is not known in terms of WGS 84 (so no shift is applied), only a
	// ballpark offset is known, or PROJ lists a grid-free transformation
	// that is not made of Helmert steps. Without grids, the Transformer
	// chooses the operation PROJ chooses; Helmert transformations
	// themselves are typically good to a few metres.
	Approximate bool
	// DatumShift is true when a datum transformation may be applied.
	DatumShift bool
	// Metres is the worst accuracy, in metres, of the candidate
	// operations other than ballpark offsets: the accuracy the result can
	// be relied on to. It is 0 when no datum transformation is involved
	// and negative when no candidate has a known accuracy.
	Metres float64
	// Operations lists the candidate datum operations in PROJ's order.
	Operations []Operation
	// Notes say why the result is approximate.
	Notes []string
}

// Operation describes a datum operation a Transformer may apply.
type Operation struct {
	Name string
	// Code is the authority code ("EPSG:1188", "INVERSE(EPSG):1188"), or
	// "" for an operation built from others.
	Code string
	// Accuracy in metres; negative when unknown.
	Accuracy float64
	// Area of use in degrees (MinX greater than MaxX across the
	// antimeridian); HasArea is false for the whole world.
	Area    Bounds
	HasArea bool
	// Ballpark: no known transformation; coordinates are kept as they are.
	Ballpark bool
	// Grids lists the grid files the operation reads (none for a
	// grid-free operation).
	Grids []string
}

// Errors returned by Transform for individual points.
var (
	// ErrOddLength: the coordinate slice does not hold whole points.
	ErrOddLength = errors.New("proj: coordinate slice length must be even")
	// ErrLatitude: a latitude beyond the poles.
	ErrLatitude = errors.New("proj: latitude out of range")
	// ErrNoOperation: no candidate operation could transform the point
	// (it is outside the grids of every operation and no grid-free
	// operation is available).
	ErrNoOperation = errors.New("proj: no operation could transform the point")
)

// NewTransformer returns a Transformer from src to dst that uses the
// grids of DefaultGridSource (none unless SetDefaultGridSource was
// called).
func NewTransformer(src, dst *CRS) (*Transformer, error) {
	return NewTransformerWithGrids(src, dst, DefaultGridSource())
}

// NewTransformerWithGrids returns a Transformer from src to dst that uses
// the grid files grids provides; with nil it uses no grid.
func NewTransformerWithGrids(src, dst *CRS, grids *GridSource) (*Transformer, error) {
	if src == nil || dst == nil {
		return nil, errors.New("proj: nil CRS")
	}
	t := &Transformer{src: src, dst: dst, grids: grids}
	u := &gridUse{gs: grids}
	cands, known := operations(src, dst, u)
	t.gridNotes(u)
	if !known {
		sd, dd := &src.datum, &dst.datum
		if src.side().kind == sideUnknown && dst.side().kind == sideUnknown {
			if math.Abs(sd.a-dd.a) > 1e-6 || math.Abs(sd.es-dd.es) > 5e-11 || sd.grids != dd.grids {
				t.acc.Approximate = true
				t.acc.Notes = append(t.acc.Notes, "datums of both systems unknown in terms of WGS 84; no datum shift applied")
			}
			return t, nil
		}
		t.acc.Approximate = true
		for _, c := range []*CRS{src, dst} {
			if c.side().kind == sideUnknown {
				t.acc.Notes = append(t.acc.Notes, "datum of "+c.label()+" unknown in terms of WGS 84; no datum shift applied")
				t.acc.Notes = append(t.acc.Notes, c.notes...)
			}
		}
		return t, nil
	}
	if len(cands) == 0 {
		return t, nil
	}
	// a single operation that changes nothing needs no work per point
	if len(cands) == 1 && cands[0].identity() {
		t.ops, t.identity = cands, true
		t.acc.Operations = []Operation{cands[0].info()}
		t.acc.Metres = math.Max(cands[0].acc, 0)
		t.addNotes()
		return t, nil
	}
	t.ops = cands
	t.ch.lonAxis = -1
	if src.geog {
		t.ch.lonAxis = 0
		if src.axisSwap && src.axisIndex[1] == 0 {
			t.ch.lonAxis = 1
		}
	}
	if len(cands) > 1 {
		t.ch.ops = prepare(t.ops, src, dst)
		t.ch.setRivals()
		t.ch.setFallback()
		if len(t.ch.ops) == 0 {
			// no area could be expressed: PROJ falls back to the first
			t.ops = t.ops[:1]
		} else if len(t.ch.ops) == 1 {
			t.ops = []candidate{*t.ch.ops[0].c}
		}
		if len(t.ops) == 1 {
			t.ch.ops = nil
		}
	}

	t.acc.DatumShift = true
	worst, known2 := 0.0, false
	for i := range t.ops {
		c := &t.ops[i]
		t.acc.Operations = append(t.acc.Operations, c.info())
		if !c.ballpark && c.acc >= 0 {
			worst, known2 = math.Max(worst, c.acc), true
		}
	}
	t.acc.Metres = worst
	if !known2 {
		t.acc.Metres = -1
	}
	t.addNotes()
	return t, nil
}

// addNotes carries the notes of both systems, and the grid notes, into
// Accuracy.
func (t *Transformer) addNotes() {
	for _, c := range []*CRS{t.src, t.dst} {
		if len(c.notes) > 0 && c.side().kind != sideWGS84 {
			t.acc.Approximate = true
			t.acc.Notes = append(t.acc.Notes, c.notes...)
		}
	}
	if len(t.gridNote) > 0 {
		t.acc.Approximate = true
		t.acc.Notes = append(t.acc.Notes, t.gridNote...)
	}
}

// gridNotes writes what the grids available leave out: grid files PROJ
// would read that are missing, grid operations this package does not
// implement, and (for a CRS whose grid operations the registry does not
// hold) that PROJ knows one.
func (t *Transformer) gridNotes(u *gridUse) {
	if len(u.missing) > 0 {
		var names []string
		for n := range u.missing {
			names = append(names, n)
		}
		sort.Strings(names)
		list := strings.Join(names, ", ")
		if len(names) > 8 {
			list = strings.Join(names[:8], ", ") + fmt.Sprintf(" and %d more", len(names)-8)
		}
		where := "not found in the grid source"
		if u.gs == nil {
			where = "no grid source given"
		}
		t.gridNote = append(t.gridNote, "PROJ would use a grid-based transformation where these grid files cover the point: "+list+" ("+where+")")
	}
	if u.unsupported {
		t.gridNote = append(t.gridNote, "PROJ lists a grid-based transformation this package does not implement (a deformation model, a triangulation or a time-dependent grid); it is left out")
	}
	if !u.used && len(u.missing) == 0 {
		for _, c := range []*CRS{t.src, t.dst} {
			if c.gridLabel != "" && c.wgsGridOps == nil {
				t.gridNote = append(t.gridNote, c.gridLabel+": PROJ knows a grid-based transformation to WGS 84, used when its grid is installed; only the grid-free candidates are used here")
			}
		}
	}
}

func (c *CRS) label() string {
	if c.id != "" {
		return c.id
	}
	return c.name
}

// Source returns the source CRS.
func (t *Transformer) Source() *CRS { return t.src }

// Target returns the target CRS.
func (t *Transformer) Target() *CRS { return t.dst }

// Accuracy reports how the transformation relates to PROJ's best one.
func (t *Transformer) Accuracy() Accuracy {
	a := t.acc
	a.Notes = append([]string(nil), t.acc.Notes...)
	a.Operations = append([]Operation(nil), t.acc.Operations...)
	return a
}

// Approximate is Accuracy().Approximate.
func (t *Transformer) Approximate() bool { return t.acc.Approximate }

// Inverse returns the Transformer in the other direction, with the same
// grids.
func (t *Transformer) Inverse() *Transformer {
	inv, _ := NewTransformerWithGrids(t.dst, t.src, t.grids)
	return inv
}

// Grids returns the GridSource the Transformer uses, or nil.
func (t *Transformer) Grids() *GridSource { return t.grids }

// Transform converts the points in xy in place. xy holds x0, y0, x1, y1,
// ...: longitude and latitude in degrees for geographic systems, easting
// and northing in the system's unit for projected ones (see CRS for the
// axis order). A point that cannot be converted is set to NaN, NaN and the
// others are still converted; the first error is returned.
func (t *Transformer) Transform(xy []float64) error {
	if len(xy)%2 != 0 {
		return ErrOddLength
	}
	var first error
	last := t.last.Load()
	defer func() { t.last.Store(last) }()
	for i := 0; i < len(xy); i += 2 {
		x, y, err := t.point(xy[i], xy[i+1], &last)
		if err != nil {
			if first == nil {
				first = err
			}
			x, y = math.NaN(), math.NaN()
		}
		xy[i], xy[i+1] = x, y
	}
	return first
}

// TransformPoint converts one point.
func (t *Transformer) TransformPoint(x, y float64) (float64, float64, error) {
	last := t.last.Load()
	x, y, err := t.point(x, y, &last)
	t.last.Store(last)
	return x, y, err
}

func (t *Transformer) point(x, y float64, last *int32) (float64, float64, error) {
	lam, phi, err := t.src.toGeodetic(x, y)
	if err != nil {
		return 0, 0, err
	}
	switch {
	case t.identity:
	case len(t.ops) == 1:
		var ok bool
		if lam, phi, ok = t.ops[0].apply(lam, phi); !ok {
			return 0, 0, ErrNoOperation
		}
	case len(t.ops) > 1:
		var ok bool
		if lam, phi, _, ok = t.ch.run(x, y, lam, phi, last); !ok {
			return 0, 0, ErrNoOperation
		}
	}
	return t.dst.fromGeodetic(lam, phi)
}

// OperationAt returns the datum operation Transform applies to the
// source point (x, y), chosen as PROJ's proj_trans chooses among
// candidate operations. ok is false when no datum operation is involved
// (the same datum on both sides, or a datum unknown in terms of WGS 84).
// It is meant for diagnostics; Transform does not call it.
func (t *Transformer) OperationAt(x, y float64) (op Operation, ok bool) {
	switch {
	case len(t.ops) == 1:
		return t.ops[0].info(), true
	case len(t.ops) > 1:
		lam, phi, err := t.src.toGeodetic(x, y)
		if err != nil {
			return Operation{}, false
		}
		last := int32(-1)
		if _, _, i, ok := t.ch.run(x, y, lam, phi, &last); ok {
			return t.ch.ops[i].c.info(), true
		}
	}
	return Operation{}, false
}

// toGeodetic returns Greenwich longitude and latitude in radians.
func (c *CRS) toGeodetic(x, y float64) (float64, float64, error) {
	if c.conv != nil {
		lp, err := c.conv.Inv(core.CoordXY{X: x, Y: y})
		return lp.Lam, lp.Phi, err
	}
	if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) {
		return 0, 0, ErrLatitude
	}
	if c.axisSwap {
		var v [2]float64
		v[c.axisIndex[0]] = c.axisSign[0] * x
		v[c.axisIndex[1]] = c.axisSign[1] * y
		x, y = v[0], v[1]
	}
	lam := x*support.DegToRad + c.sys.FromGreenwich
	phi := y * support.DegToRad
	if math.Abs(phi) > math.Pi/2+1e-12 {
		return 0, 0, ErrLatitude
	}
	return lam, phi, nil
}

// fromGeodetic is the inverse of toGeodetic.
func (c *CRS) fromGeodetic(lam, phi float64) (float64, float64, error) {
	if c.conv != nil {
		xy, err := c.conv.Fwd(core.CoordLP{Lam: lam, Phi: phi})
		return xy.X, xy.Y, err
	}
	x := support.Adjlon(lam-c.sys.FromGreenwich) * support.RadToDeg
	y := phi * support.RadToDeg
	if c.axisSwap {
		v := [2]float64{x, y}
		x = c.axisSign[0] * v[c.axisIndex[0]]
		y = c.axisSign[1] * v[c.axisIndex[1]]
	}
	return x, y, nil
}

// ErrNoValidPoints is returned by TransformBounds when no sampled point
// of the rectangle could be transformed.
var ErrNoValidPoints = errors.New("proj: no point of the bounds could be transformed")

// TransformBounds transforms a rectangle in the source CRS into the
// smallest rectangle in the target CRS that holds it, in the manner of
// PROJ's proj_trans_bounds: each edge is densified with densify extra
// points (21 when densify is 0), every point is transformed, and points
// that fail are left out.
//
// For a geographic source, MinX greater than MaxX means the rectangle
// crosses the antimeridian. For a geographic target the result does the
// same when that gives the smaller rectangle, and a pole inside the
// source rectangle extends the result to that pole and to all
// longitudes.
func (t *Transformer) TransformBounds(b Bounds, densify int) (Bounds, error) {
	if densify < 0 {
		return Bounds{}, errors.New("proj: densify must not be negative")
	}
	if densify == 0 {
		densify = 21
	}
	if t.src.geog && b.MinX > b.MaxX {
		b.MaxX += 360
	}
	n := densify + 1 // segments per edge
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	// For a geographic target the longitudes are followed round the ring
	// and unwrapped, so that consecutive points never jump by more than
	// half a turn. The unwrapped range tells a rectangle that crosses the
	// antimeridian from one that spans most of the globe.
	var prev, lo, hi float64
	var lastB int32
	valid := 0
	add := func(x, y float64) {
		if t.src.geog && x > 180 {
			x -= 360
		}
		ox, oy, err := t.point(x, y, &lastB)
		if err != nil || math.IsNaN(ox) || math.IsNaN(oy) || math.IsInf(ox, 0) || math.IsInf(oy, 0) {
			return
		}
		minX, maxX = math.Min(minX, ox), math.Max(maxX, ox)
		minY, maxY = math.Min(minY, oy), math.Max(maxY, oy)
		if t.dst.geog {
			u := ox
			if valid > 0 {
				u = prev + math.Remainder(ox-prev, 360)
				lo, hi = math.Min(lo, u), math.Max(hi, u)
			} else {
				lo, hi = u, u
			}
			prev = u
		}
		valid++
	}
	edge := func(x0, y0, x1, y1 float64) {
		for i := 0; i < n; i++ {
			f := float64(i) / float64(n)
			add(x0+f*(x1-x0), y0+f*(y1-y0))
		}
	}
	edge(b.MinX, b.MinY, b.MaxX, b.MinY) // bottom, left to right
	edge(b.MaxX, b.MinY, b.MaxX, b.MaxY) // right, bottom to top
	edge(b.MaxX, b.MaxY, b.MinX, b.MaxY) // top, right to left
	edge(b.MinX, b.MaxY, b.MinX, b.MinY) // left, top to bottom
	if valid == 0 {
		return Bounds{}, ErrNoValidPoints
	}
	out := Bounds{minX, minY, maxX, maxY}
	if !t.dst.geog {
		return out, nil
	}
	switch {
	case hi-lo >= 360:
		out.MinX, out.MaxX = -180, 180
	case hi-lo < maxX-minX:
		// crosses the antimeridian: MinX is greater than MaxX
		out.MinX = lo - 360*math.Floor((lo+180)/360)
		out.MaxX = hi - 360*math.Ceil((hi-180)/360)
	}
	// poles inside the source rectangle
	inv := t.Inverse()
	for _, lat := range []float64{90, -90} {
		x, y, err := inv.point(0, lat, &lastB)
		if err != nil || math.IsNaN(x) {
			continue
		}
		if t.src.geog && x < b.MinX {
			x += 360
		}
		if x >= b.MinX && x <= b.MaxX && y >= b.MinY && y <= b.MaxY {
			out.MinX, out.MaxX = -180, 180
			if lat > 0 {
				out.MaxY = 90
			} else {
				out.MinY = -90
			}
		}
	}
	return out, nil
}
