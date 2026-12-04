// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package grid

import (
	"errors"
	"math"
)

// XYZShift is one +proj=xyzgridshift step: earth-centred translations
// interpolated in a grid of GEOCENTRIC_TRANSLATION values
// (transformations/xyzgridshift.cpp).
type XYZShift struct {
	sets      []*GSet
	outputRef bool    // +grid_ref=output_crs
	mult      float64 // +multiplier
	// ToGeodetic converts earth-centred coordinates to geodetic ones
	// (radians) on the step's ellipsoid.
	ToGeodetic func(x, y, z float64) (lam, phi float64)
}

// NewXYZShift prepares an xyzgridshift step over the grid files.
func NewXYZShift(sets []*GSet, outputRef bool, mult float64, toGeodetic func(x, y, z float64) (float64, float64)) (*XYZShift, error) {
	for _, s := range sets {
		for _, g := range s.grids {
			if !g.Ext.Geographic {
				return nil, errors.New("xyzgridshift: grids in projected coordinates are not supported")
			}
		}
	}
	return &XYZShift{sets: sets, outputRef: outputRef, mult: mult, ToGeodetic: toGeodetic}, nil
}

// gridAt is GenericShiftGridSet::gridAt without a type.
func (s *GSet) gridAtAny(x, y float64) *GGrid {
	for _, g := range s.grids {
		if isPointInExtent(x, y, &g.Ext, 0) {
			return g.gridAt(x, y)
		}
	}
	return nil
}

// values is get_grid_values with pj_bilinear_interpolation_three_samples.
func (q *XYZShift) values(lam, phi float64) (dx, dy, dz float64, ok bool) {
	var g *GGrid
	for _, s := range q.sets {
		if g = s.gridAtAny(lam, phi); g != nil {
			break
		}
	}
	if g == nil {
		return 0, 0, 0, false
	}
	spp := len(g.vals)
	if spp < 3 {
		return 0, 0, 0, false
	}
	sx, sy, sz := 0, 1, 2
	for i := 0; i < spp; i++ {
		switch g.metadataItem("DESCRIPTION", i) {
		case "x_translation":
			sx = i
		case "y_translation":
			sy = i
		case "z_translation":
			sz = i
		}
	}
	if u := g.metadataItem("UNITTYPE", sx); u != "" && u != "metre" {
		return 0, 0, 0, false
	}
	e := &g.Ext
	invX, invY := 1.0/e.ResX, 1.0/e.ResY
	gx := (lam - e.West) * invX
	if lam < e.West {
		gx = (lam + 2*math.Pi - e.West) * invX
	} else if lam > e.East {
		gx = (lam - 2*math.Pi - e.West) * invX
	}
	gy := (phi - e.South) * invY
	ix, iy := int(gx), int(gy)
	ix2, iy2 := ix+1, iy+1
	if ix2 > g.width-1 {
		ix2 = g.width - 1
	}
	if iy2 > g.height-1 {
		iy2 = g.height - 1
	}
	if ix < 0 || iy < 0 || ix >= g.width || iy >= g.height {
		return 0, 0, 0, false
	}
	at := func(s, x, y int) float64 { return float64(g.vals[s][y*g.width+x]) }
	fl := gx - float64(ix)
	fp := gy - float64(iy)
	m10 := fl
	m11 := m10
	m01 := 1 - fl
	m00 := m01
	m11 *= fp
	m01 *= fp
	fp = 1 - fp
	m00 *= fp
	m10 *= fp
	bil := func(s int) float64 {
		return m00*at(s, ix, iy) + m10*at(s, ix2, iy) + m01*at(s, ix, iy2) + m11*at(s, ix2, iy2)
	}
	return bil(sx) * q.mult, bil(sy) * q.mult, bil(sz) * q.mult, true
}

func (q *XYZShift) direct(x, y, z, factor float64) (float64, float64, float64, bool) {
	lam, phi := q.ToGeodetic(x, y, z)
	dx, dy, dz, ok := q.values(lam, phi)
	if !ok {
		return 0, 0, 0, false
	}
	return x + factor*dx, y + factor*dy, z + factor*dz, true
}

func (q *XYZShift) iterative(x0, y0, z0, factor float64) (float64, float64, float64, bool) {
	x, y, z := x0, y0, z0
	for i := 0; i < 10; i++ {
		lam, phi := q.ToGeodetic(x, y, z)
		dx, dy, dz, ok := q.values(lam, phi)
		if !ok {
			return 0, 0, 0, false
		}
		dx *= factor
		dy *= factor
		dz *= factor
		sq := func(v float64) float64 { return v * v }
		err := sq((x-x0)-dx) + sq((y-y0)-dy) + sq((z-z0)-dz)
		x, y, z = x0+dx, y0+dy, z0+dz
		if err < 1e-10 {
			break
		}
	}
	return x, y, z, true
}

// Apply runs the step on earth-centred coordinates, forward or inverse.
func (q *XYZShift) Apply(x, y, z float64, inverse bool) (float64, float64, float64, bool) {
	switch {
	case !inverse && !q.outputRef:
		return q.direct(x, y, z, 1)
	case !inverse:
		return q.iterative(x, y, z, 1)
	case !q.outputRef:
		return q.iterative(x, y, z, -1)
	default:
		return q.direct(x, y, z, -1)
	}
}
