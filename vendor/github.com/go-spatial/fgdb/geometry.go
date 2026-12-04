// Geometry model and ISO WKB encoding.

package fgdb

import (
	"encoding/binary"
	"fmt"
	"math"
)

// GeomType is a geometry type, with the ISO WKB base codes.
type GeomType uint32

// Geometry types.
const (
	GeomUnknown            GeomType = 0
	GeomPoint              GeomType = 1
	GeomLineString         GeomType = 2
	GeomPolygon            GeomType = 3
	GeomMultiPoint         GeomType = 4
	GeomMultiLineString    GeomType = 5
	GeomMultiPolygon       GeomType = 6
	GeomGeometryCollection GeomType = 7
	GeomCircularString     GeomType = 8
	GeomCompoundCurve      GeomType = 9
	GeomCurvePolygon       GeomType = 10
	GeomMultiCurve         GeomType = 11
	GeomMultiSurface       GeomType = 12
	GeomPolyhedralSurface  GeomType = 15
	GeomTIN                GeomType = 16
	GeomTriangle           GeomType = 17

	// GeomNone is the layer geometry type of a table without geometry
	// (OGR's wkbNone). It never appears on a Geometry.
	GeomNone GeomType = 100
)

var geomTypeNames = map[GeomType]string{
	GeomUnknown: "Unknown", GeomPoint: "Point", GeomLineString: "LineString",
	GeomPolygon: "Polygon", GeomMultiPoint: "MultiPoint",
	GeomMultiLineString: "MultiLineString", GeomMultiPolygon: "MultiPolygon",
	GeomGeometryCollection: "GeometryCollection",
	GeomCircularString:     "CircularString", GeomCompoundCurve: "CompoundCurve",
	GeomCurvePolygon: "CurvePolygon", GeomMultiCurve: "MultiCurve",
	GeomMultiSurface: "MultiSurface", GeomPolyhedralSurface: "PolyhedralSurface",
	GeomTIN: "TIN", GeomTriangle: "Triangle", GeomNone: "None",
}

func (t GeomType) String() string {
	if s, ok := geomTypeNames[t]; ok {
		return s
	}
	return fmt.Sprintf("GeomType(%d)", uint32(t))
}

// Point is one vertex. Z and M are meaningful only when the geometry has
// them.
type Point struct{ X, Y, Z, M float64 }

// Geometry is a decoded shape.
//
// Points holds the vertices of a Point (one vertex, none when empty),
// LineString and CircularString. Parts holds the members of every other
// type: the rings of a Polygon or Triangle (LineString parts), the rings of
// a CurvePolygon (LineString, CircularString or CompoundCurve parts), the
// segments of a CompoundCurve, and the members of multi geometries,
// collections and TINs.
type Geometry struct {
	Type   GeomType
	HasZ   bool
	HasM   bool
	Points []Point
	Parts  []*Geometry
}

// Envelope is a 2D bounding box.
type Envelope struct{ MinX, MinY, MaxX, MaxY float64 }

// Intersects reports whether the boxes intersect (touching counts).
func (e Envelope) Intersects(o Envelope) bool {
	return e.MinX <= o.MaxX && e.MaxX >= o.MinX && e.MinY <= o.MaxY && e.MaxY >= o.MinY
}

// Contains reports whether o is inside e (boundaries included).
func (e Envelope) Contains(o Envelope) bool {
	return e.MinX <= o.MinX && e.MinY <= o.MinY && e.MaxX >= o.MaxX && e.MaxY >= o.MaxY
}

func emptyEnvelope() Envelope {
	return Envelope{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
}

func (e *Envelope) addPoint(x, y float64) {
	if x < e.MinX {
		e.MinX = x
	}
	if x > e.MaxX {
		e.MaxX = x
	}
	if y < e.MinY {
		e.MinY = y
	}
	if y > e.MaxY {
		e.MaxY = y
	}
}

// IsEmpty reports whether the geometry has no vertex.
func (g *Geometry) IsEmpty() bool {
	if g == nil {
		return true
	}
	if len(g.Points) > 0 {
		return false
	}
	for _, p := range g.Parts {
		if !p.IsEmpty() {
			return false
		}
	}
	return true
}

// Envelope returns the 2D extent of the vertices (for circular strings,
// of the arcs). ok is false for an empty geometry.
func (g *Geometry) Envelope() (env Envelope, ok bool) {
	env = emptyEnvelope()
	g.extend(&env)
	if env.MinX > env.MaxX {
		return env, false
	}
	return env, true
}

func (g *Geometry) extend(env *Envelope) {
	if g == nil {
		return
	}
	if g.Type == GeomCircularString {
		circularEnvelope(g.Points, env)
	} else {
		for _, p := range g.Points {
			if math.IsNaN(p.X) || math.IsNaN(p.Y) {
				continue
			}
			env.addPoint(p.X, p.Y)
		}
	}
	for _, p := range g.Parts {
		p.extend(env)
	}
}

// ToMulti applies the promotion the OGR OpenFileGDB layer applies to
// every feature: Polygon to MultiPolygon, CurvePolygon to MultiSurface,
// LineString to MultiLineString and CompoundCurve to MultiCurve. Other
// types are returned unchanged.
func (g *Geometry) ToMulti() *Geometry {
	if g == nil {
		return nil
	}
	var t GeomType
	switch g.Type {
	case GeomPolygon:
		t = GeomMultiPolygon
	case GeomCurvePolygon:
		t = GeomMultiSurface
	case GeomLineString:
		t = GeomMultiLineString
	case GeomCompoundCurve:
		t = GeomMultiCurve
	default:
		return g
	}
	return &Geometry{Type: t, HasZ: g.HasZ, HasM: g.HasM, Parts: []*Geometry{g}}
}

// WKBOptions controls WKB encoding.
type WKBOptions struct {
	// Linearize replaces curve types (CircularString, CompoundCurve,
	// CurvePolygon, MultiCurve, MultiSurface) by their linear
	// counterparts, stroking arcs with MaxAngleStepDegrees.
	Linearize bool
	// MaxAngleStepDegrees is the largest angle between two stroked
	// vertices of an arc; 0 means 4 degrees, the OGR default.
	MaxAngleStepDegrees float64
	// BigEndian selects XDR byte order; the default is NDR.
	BigEndian bool
}

// WKB encodes the geometry as ISO WKB (Z, M and ZM types use the +1000,
// +2000 and +3000 codes).
func (g *Geometry) WKB(opts WKBOptions) []byte {
	if g == nil {
		return nil
	}
	if opts.Linearize {
		g = g.Linearize(opts.MaxAngleStepDegrees)
	}
	var bo binary.AppendByteOrder = binary.LittleEndian
	if opts.BigEndian {
		bo = binary.BigEndian
	}
	return appendWKB(nil, g, bo)
}

func wkbCode(g *Geometry) uint32 {
	c := uint32(g.Type)
	if g.HasZ {
		c += 1000
	}
	if g.HasM {
		c += 2000
	}
	return c
}

func appendHeader(b []byte, g *Geometry, bo binary.AppendByteOrder) []byte {
	if bo.String() == binary.LittleEndian.String() {
		b = append(b, 1)
	} else {
		b = append(b, 0)
	}
	return bo.AppendUint32(b, wkbCode(g))
}

func appendCoord(b []byte, p Point, hasZ, hasM bool, bo binary.AppendByteOrder) []byte {
	b = bo.AppendUint64(b, math.Float64bits(p.X))
	b = bo.AppendUint64(b, math.Float64bits(p.Y))
	if hasZ {
		b = bo.AppendUint64(b, math.Float64bits(p.Z))
	}
	if hasM {
		b = bo.AppendUint64(b, math.Float64bits(p.M))
	}
	return b
}

func appendPointList(b []byte, pts []Point, hasZ, hasM bool, bo binary.AppendByteOrder) []byte {
	b = bo.AppendUint32(b, uint32(len(pts)))
	for _, p := range pts {
		b = appendCoord(b, p, hasZ, hasM, bo)
	}
	return b
}

func appendWKB(b []byte, g *Geometry, bo binary.AppendByteOrder) []byte {
	b = appendHeader(b, g, bo)
	switch g.Type {
	case GeomPoint:
		if len(g.Points) == 0 {
			nan := Point{math.NaN(), math.NaN(), math.NaN(), math.NaN()}
			return appendCoord(b, nan, g.HasZ, g.HasM, bo)
		}
		return appendCoord(b, g.Points[0], g.HasZ, g.HasM, bo)
	case GeomLineString, GeomCircularString:
		return appendPointList(b, g.Points, g.HasZ, g.HasM, bo)
	case GeomPolygon, GeomTriangle:
		b = bo.AppendUint32(b, uint32(len(g.Parts)))
		for _, r := range g.Parts {
			b = appendPointList(b, r.Points, g.HasZ, g.HasM, bo)
		}
		return b
	default:
		b = bo.AppendUint32(b, uint32(len(g.Parts)))
		for _, p := range g.Parts {
			b = appendWKB(b, p, bo)
		}
		return b
	}
}

// setDims sets HasZ/HasM on g and all its descendants.
func (g *Geometry) setDims(hasZ, hasM bool) {
	g.HasZ, g.HasM = hasZ, hasM
	for _, p := range g.Parts {
		p.setDims(hasZ, hasM)
	}
}
