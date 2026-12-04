// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package proj

import (
	"math"

	"github.com/go-spatial/proj/core"
	"github.com/go-spatial/proj/support"
)

// datumKind says how a CRS's datum relates to WGS 84.
type datumKind int

const (
	// datumUnknown: no +towgs84 and no usable grid; no shift is possible.
	datumUnknown datumKind = iota
	// datumHelmert: +towgs84 with 3 or 7 parameters (all zero for the
	// WGS 84 and NAD83 families).
	datumHelmert
)

// WGS 84 ellipsoid
const (
	wgs84A  = 6378137.0
	wgs84Es = 0.0066943799901413165
)

// datum is the part of a CRS that matters for a datum shift.
type datum struct {
	kind  datumKind
	a, es float64 // ellipsoid before any spherification (+R_A and so on)
	// p holds dx, dy, dz in metres, rx, ry, rz in radians and the scale
	// factor (1 + ppm/1e6), position vector convention.
	p      [7]float64
	sevenP bool
	// +nadgrids=@null: geographic coordinates are taken as WGS 84
	// coordinates without change (Web Mercator and relatives)
	nullGrid bool
	gridSet  bool   // +nadgrids other than @null were given and skipped
	grids    string // their value
}

func newDatum(sys *core.System) datum {
	d := datum{a: sys.Ellipsoid.AOrig, es: sys.Ellipsoid.EsOrig}
	if d.a == 0 {
		d.a, d.es = sys.Ellipsoid.A, sys.Ellipsoid.Es
	}
	grids, hasGrids := sys.ProjString.GetAsString("nadgrids")
	switch {
	case hasGrids && grids == "@null":
		// The null grid passes geographic coordinates through as WGS 84
		// ones: that is a zero shift with the WGS 84 ellipsoid in place
		// of the CRS's own.
		d.kind = datumHelmert
		d.nullGrid = true
		d.a, d.es = wgs84A, wgs84Es
		d.p = [7]float64{0, 0, 0, 0, 0, 0, 1}
	case sys.DatumType == core.DatumType3Param || sys.DatumType == core.DatumType7Param ||
		sys.DatumType == core.DatumTypeWGS84:
		d.kind = datumHelmert
		d.p = sys.DatumParams
		d.sevenP = sys.DatumType == core.DatumType7Param
		if !d.sevenP {
			d.p[3], d.p[4], d.p[5], d.p[6] = 0, 0, 0, 1
		}
	}
	if hasGrids && grids != "@null" {
		d.gridSet = true
		d.grids = grids
	}
	// A +towgs84 next to real grids (only possible in a hand-written
	// string) is used as the fallback.
	if hasGrids && grids != "@null" {
		if v, ok := sys.ProjString.GetAsFloats("towgs84"); ok && (len(v) == 3 || len(v) == 7) {
			d.kind = datumHelmert
			d.p = [7]float64{v[0], v[1], v[2], 0, 0, 0, 1}
			if len(v) == 7 {
				d.sevenP = true
				d.p[3] = support.ConvertArcsecondsToRadians(v[3])
				d.p[4] = support.ConvertArcsecondsToRadians(v[4])
				d.p[5] = support.ConvertArcsecondsToRadians(v[5])
				d.p[6] = 1 + v[6]/1e6
			}
		}
	}
	return d
}

// sameAs reports whether two datums need no shift between them, in the
// manner of PROJ's pj_compare_datums.
func (d *datum) sameAs(o *datum) bool {
	if d.kind != o.kind || d.kind == datumUnknown {
		return false
	}
	if math.Abs(d.a-o.a) > 0.000001 || math.Abs(d.es-o.es) > 0.000000000050 {
		return false
	}
	return d.p == o.p
}
