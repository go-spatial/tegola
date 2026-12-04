// Circular arc helpers and curve linearization.
//
// getCurveParameters is ported from GDAL ogr/ogrgeometryfactory.cpp
// (OGRGeometryFactory::GetCurveParameters); approximateArcAngles from the
// same file. Arc stroking follows the same principle as OGR (a maximum
// angular step, 4 degrees by default) but is not bit identical with it.
// Original authors: Frank Warmerdam, Even Rouault.
// Copyright (c) 1999, Frank Warmerdam
// Copyright (c) 2008-2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import "math"

const defaultArcStepDegrees = 4.0

// getCurveParameters returns the circle through three points and the
// angles of the points, ordered so that alpha0 -> alpha1 -> alpha2 is
// monotonic. ok is false for collinear or NaN input.
func getCurveParameters(x0, y0, x1, y1, x2, y2 float64) (r, cx, cy, a0, a1, a2 float64, ok bool) {
	if math.IsNaN(x0) || math.IsNaN(y0) || math.IsNaN(x1) || math.IsNaN(y1) || math.IsNaN(x2) || math.IsNaN(y2) {
		return
	}
	if x0 == x2 && y0 == y2 {
		if x0 != x1 || y0 != y1 {
			cx = (x0 + x1) / 2
			cy = (y0 + y1) / 2
			r = math.Hypot(cx-x0, cy-y0)
			a0 = math.Atan2(y0-cy, x0-cx)
			a1 = a0 + math.Pi
			a2 = a0 + 2*math.Pi
			ok = true
		}
		return
	}
	dx01, dy01 := x1-x0, y1-y0
	dx12, dy12 := x2-x1, y2-y1
	scale := math.Max(math.Max(math.Abs(dx01), math.Abs(dy01)), math.Max(math.Abs(dx12), math.Abs(dy12)))
	inv := 1 / scale
	dx01 *= inv
	dy01 *= inv
	dx12 *= inv
	dy12 *= inv
	det := dx01*dy12 - dx12*dy01
	if math.Abs(det) < 1e-8 || math.IsNaN(det) {
		return
	}
	x01m := (x0 + x1) * inv
	x12m := (x1 + x2) * inv
	y01m := (y0 + y1) * inv
	y12m := (y1 + y2) * inv
	c01 := dx01*x01m + dy01*y01m
	c12 := dx12*x12m + dy12*y12m
	cx = 0.5 * scale * (c01*dy12 - c12*dy01) / det
	cy = 0.5 * scale * (-c01*dx12 + c12*dx01) / det
	a0 = math.Atan2((y0-cy)*inv, (x0-cx)*inv)
	a1 = math.Atan2((y1-cy)*inv, (x1-cx)*inv)
	a2 = math.Atan2((y2-cy)*inv, (x2-cx)*inv)
	r = math.Hypot(cx-x0, cy-y0)
	if det < 0 {
		if a1 > a0 {
			a1 -= 2 * math.Pi
		}
		if a2 > a1 {
			a2 -= 2 * math.Pi
		}
	} else {
		if a1 < a0 {
			a1 += 2 * math.Pi
		}
		if a2 < a1 {
			a2 += 2 * math.Pi
		}
	}
	ok = true
	return
}

// strokeArc appends the vertices of the arc p0, p1, p2 after p0 (p0 itself
// is not appended). Z and M are interpolated linearly along the angle.
func strokeArc(out []Point, p0, p1, p2 Point, stepDeg float64) []Point {
	if stepDeg <= 0 {
		stepDeg = defaultArcStepDegrees
	}
	r, cx, cy, a0, a1, a2, ok := getCurveParameters(p0.X, p0.Y, p1.X, p1.Y, p2.X, p2.Y)
	if !ok {
		if !(p0.X == p2.X && p0.Y == p2.Y) {
			out = append(out, p1)
		}
		return append(out, p2)
	}
	step := stepDeg * math.Pi / 180
	add := func(from, to float64, pa, pb Point) {
		n := int(math.Ceil(math.Abs(to-from) / step))
		if n < 1 {
			n = 1
		}
		for i := 1; i < n; i++ {
			t := float64(i) / float64(n)
			a := from + (to-from)*t
			out = append(out, Point{
				X: cx + r*math.Cos(a), Y: cy + r*math.Sin(a),
				Z: pa.Z + (pb.Z-pa.Z)*t, M: pa.M + (pb.M-pa.M)*t,
			})
		}
		out = append(out, pb)
	}
	add(a0, a1, p0, p1)
	add(a1, a2, p1, p2)
	return out
}

// circularEnvelope extends env with the exact extent of the arcs of a
// circular string.
func circularEnvelope(pts []Point, env *Envelope) {
	for _, p := range pts {
		env.addPoint(p.X, p.Y)
	}
	for i := 0; i+2 < len(pts); i += 2 {
		p0, p1, p2 := pts[i], pts[i+1], pts[i+2]
		r, cx, cy, a0, _, a2, ok := getCurveParameters(p0.X, p0.Y, p1.X, p1.Y, p2.X, p2.Y)
		if !ok {
			continue
		}
		lo, hi := a0, a2
		if lo > hi {
			lo, hi = hi, lo
		}
		for k := math.Ceil(lo / (math.Pi / 2)); k*(math.Pi/2) <= hi; k++ {
			a := k * math.Pi / 2
			env.addPoint(cx+r*math.Cos(a), cy+r*math.Sin(a))
		}
	}
}

// approximateArcAngles strokes an elliptical arc, as
// OGRGeometryFactory::approximateArcAngles does (without max gap).
func approximateArcAngles(cx, cy, z, primary, secondary, rotation, start, end, stepDeg float64) []Point {
	if stepDeg < 1e-6 {
		stepDeg = defaultArcStepDegrees
	}
	rot := rotation * math.Pi / 180
	full := math.Abs(end-start) == 360.0
	start, end = -start, -end
	n := int(math.Ceil(math.Abs(end-start)/stepDeg) + 1)
	if n < 2 {
		n = 2
	}
	slice := (end - start) / float64(n-1)
	if full {
		n--
	}
	pts := make([]Point, 0, n+1)
	for i := 0; i < n; i++ {
		a := (start + float64(i)*slice) * math.Pi / 180
		ex := math.Cos(a) * primary
		ey := math.Sin(a) * secondary
		pts = append(pts, Point{
			X: cx + ex*math.Cos(rot) + ey*math.Sin(rot),
			Y: cy - ex*math.Sin(rot) + ey*math.Cos(rot),
			Z: z,
		})
	}
	if full && len(pts) > 0 {
		pts = append(pts, pts[0])
	}
	return pts
}

// curveVertices returns the vertices of a curve (LineString,
// CircularString or CompoundCurve) without stroking arcs, dropping the
// duplicated junction vertex between compound curve members.
func curveVertices(g *Geometry) []Point {
	if g.Type != GeomCompoundCurve {
		return g.Points
	}
	var out []Point
	for i, c := range g.Parts {
		if i == 0 {
			out = append(out, c.Points...)
		} else if len(c.Points) > 0 {
			out = append(out, c.Points[1:]...)
		}
	}
	return out
}

// strokeCurve returns the vertices of a curve with arcs stroked.
func strokeCurve(g *Geometry, stepDeg float64) []Point {
	switch g.Type {
	case GeomCircularString:
		if len(g.Points) == 0 {
			return nil
		}
		out := []Point{g.Points[0]}
		for i := 0; i+2 < len(g.Points); i += 2 {
			out = strokeArc(out, g.Points[i], g.Points[i+1], g.Points[i+2], stepDeg)
		}
		return out
	case GeomCompoundCurve:
		var out []Point
		for i, c := range g.Parts {
			pts := strokeCurve(c, stepDeg)
			if i > 0 && len(pts) > 0 {
				pts = pts[1:]
			}
			out = append(out, pts...)
		}
		return out
	}
	return g.Points
}

// HasCurves reports whether the geometry contains a curve type.
func (g *Geometry) HasCurves() bool {
	switch g.Type {
	case GeomCircularString, GeomCompoundCurve, GeomCurvePolygon, GeomMultiCurve, GeomMultiSurface:
		return true
	}
	for _, p := range g.Parts {
		if p.HasCurves() {
			return true
		}
	}
	return false
}

// Linearize returns a copy of the geometry with curve types replaced by
// linear ones (arcs stroked with stepDeg degrees, 4 when 0). Geometries
// without curves are returned as is.
func (g *Geometry) Linearize(stepDeg float64) *Geometry {
	if g == nil || !g.HasCurves() {
		return g
	}
	switch g.Type {
	case GeomCircularString, GeomCompoundCurve:
		return &Geometry{Type: GeomLineString, HasZ: g.HasZ, HasM: g.HasM, Points: strokeCurve(g, stepDeg)}
	case GeomCurvePolygon:
		p := &Geometry{Type: GeomPolygon, HasZ: g.HasZ, HasM: g.HasM}
		for _, r := range g.Parts {
			p.Parts = append(p.Parts, &Geometry{Type: GeomLineString, HasZ: g.HasZ, HasM: g.HasM, Points: strokeCurve(r, stepDeg)})
		}
		return p
	}
	out := &Geometry{Type: g.Type, HasZ: g.HasZ, HasM: g.HasM}
	switch g.Type {
	case GeomMultiCurve:
		out.Type = GeomMultiLineString
	case GeomMultiSurface:
		out.Type = GeomMultiPolygon
	}
	for _, p := range g.Parts {
		out.Parts = append(out.Parts, p.Linearize(stepDeg))
	}
	return out
}
