// Decoding of the compressed geometry blobs of .gdbtable files.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/filegdbtable.cpp
// (FileGDBOGRGeometryConverterImpl: GetAsGeometry, ReadPartDefs,
// ReadXYArray, ReadZArray, ReadMArray, CreateCurveGeometry) and
// ogr/ogrpgeogeometry.cpp (OGRCreateFromShapeBin curve handling,
// OGRShapeCreateCompoundCurve, GetAngleOnEllipse,
// OGRCreateFromMultiPatch, OGRCreateFromMultiPatchPart).
// Original authors: Even Rouault (filegdbtable.cpp); Frank Warmerdam,
// Paul Ramsey, Even Rouault (ogrpgeogeometry.cpp).
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Copyright (c) 2005, Frank Warmerdam <warmerdam@pobox.com>
// Copyright (c) 2011, Paul Ramsey <pramsey at cleverelephant.ca>
// Copyright (c) 2011-2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"math"
)

// Shape types.
const (
	shptNull              = 0
	shptPoint             = 1
	shptPointM            = 21
	shptPointZM           = 11
	shptPointZ            = 9
	shptMultiPoint        = 8
	shptMultiPointM       = 28
	shptMultiPointZM      = 18
	shptMultiPointZ       = 20
	shptArc               = 3
	shptArcM              = 23
	shptArcZM             = 13
	shptArcZ              = 10
	shptPolygon           = 5
	shptPolygonM          = 25
	shptPolygonZM         = 15
	shptPolygonZ          = 19
	shptMultiPatchM       = 31
	shptMultiPatch        = 32
	shptGeneralPolyline   = 50
	shptGeneralPolygon    = 51
	shptGeneralPoint      = 52
	shptGeneralMultiPoint = 53
	shptGeneralMultiPatch = 54

	extShapeZFlag     = 0x80000000
	extShapeMFlag     = 0x40000000
	extShapeCurveFlag = 0x20000000

	segArc     = 1
	segBezier  = 4
	segEllipse = 5

	arcEmpty = 0x1
	arcCCW   = 0x8
	arcLine  = 0x20
	arcPoint = 0x40
	arcIP    = 0x80

	ellipseCenterTo   = 0x200
	ellipseCenterFrom = 0x400
	ellipseMinor      = 0x1000
	ellipseComplete   = 0x2000

	shppTriStrip  = 0
	shppTriFan    = 1
	shppOuterRing = 2
	shppInnerRing = 3
	shppFirstRing = 4
	shppRing      = 5
	shppTriangles = 6
)

func sanitizeScale(v float64) float64 {
	if v == 0 {
		return math.SmallestNonzeroFloat64 * (1 << 52) // DBL_MIN
	}
	return v
}

// shapeReader reads a geometry blob. Reads past the end see zero bytes,
// as the C++ code sees the NUL it writes after a blob.
type shapeReader struct {
	b   []byte
	pos int
}

func (r *shapeReader) at(p int) byte {
	if p < len(r.b) {
		return r.b[p]
	}
	return 0
}

func (r *shapeReader) remaining() int { return len(r.b) - r.pos }

// varUint32NoCheck is ReadVarUInt32NoCheck.
func (r *shapeReader) varUint32NoCheck() uint32 {
	var v uint32
	shift := uint(0)
	for {
		c := uint32(r.at(r.pos))
		r.pos++
		v |= (c & 0x7f) << shift
		if c&0x80 == 0 {
			return v
		}
		shift += 7
		if shift >= 32 {
			return v
		}
	}
}

// varUint64NoCheck is ReadVarUInt64NoCheck.
func (r *shapeReader) varUint64NoCheck() uint64 {
	var v uint64
	shift := uint(0)
	for {
		c := uint64(r.at(r.pos))
		r.pos++
		v |= (c & 0x7f) << shift
		if c&0x80 == 0 {
			return v
		}
		shift += 7
		if shift >= 64 {
			return v
		}
	}
}

// varIntAdd is ReadVarIntAndAddNoCheck.
func (r *shapeReader) varIntAdd(acc *int64) {
	c := uint64(r.at(r.pos))
	val := c & 0x3f
	neg := c&0x40 != 0
	r.pos++
	if c&0x80 != 0 {
		shift := uint(6)
		for {
			c = uint64(r.at(r.pos))
			r.pos++
			val |= (c & 0x7f) << shift
			if c&0x80 == 0 {
				break
			}
			shift += 7
			if shift >= 64 {
				*acc = int64(val)
				return
			}
		}
	}
	if neg {
		*acc -= int64(val)
	} else {
		*acc += int64(val)
	}
}

func (r *shapeReader) varUint32() (uint32, bool) {
	if r.pos > len(r.b) {
		return 0, false
	}
	return readVarUint32(r.b, &r.pos)
}

func (r *shapeReader) skipVarUint(n int) bool {
	if r.pos >= len(r.b) {
		return false
	}
	return skipVarUint(r.b, &r.pos, n)
}

// geomDecoder converts blobs of one geometry column.
type geomDecoder struct {
	gi     *GeomInfo
	zScale float64
	mScale float64
}

func newGeomDecoder(gi *GeomInfo) *geomDecoder {
	return &geomDecoder{gi: gi, zScale: sanitizeScale(gi.ZScale), mScale: sanitizeScale(gi.MScale)}
}

func (d *geomDecoder) readXY(r *shapeReader, pts []Point, dx, dy *int64) error {
	for i := range pts {
		if r.pos >= len(r.b) {
			return corruptf("geometry: XY array truncated")
		}
		r.varIntAdd(dx)
		r.varIntAdd(dy)
		pts[i].X = float64(*dx)/d.gi.XYScale + d.gi.XOrigin
		pts[i].Y = float64(*dy)/d.gi.XYScale + d.gi.YOrigin
	}
	return nil
}

func (d *geomDecoder) readZ(r *shapeReader, pts []Point, dz *int64) error {
	for i := range pts {
		if r.pos >= len(r.b) {
			return corruptf("geometry: Z array truncated")
		}
		r.varIntAdd(dz)
		pts[i].Z = float64(*dz)/d.zScale + d.gi.ZOrigin
	}
	return nil
}

func (d *geomDecoder) readM(r *shapeReader, pts []Point, dm *int64) error {
	for i := range pts {
		if r.pos >= len(r.b) {
			return corruptf("geometry: M array truncated")
		}
		r.varIntAdd(dm)
		pts[i].M = float64(*dm)/d.mScale + d.gi.MOrigin
	}
	return nil
}

// readPartDefs is ReadPartDefs.
func (d *geomDecoder) readPartDefs(r *shapeReader, hasCurveDesc, multiPatch bool) (nPoints, nParts, nCurves uint32, counts []uint32, err error) {
	bad := func() error { return corruptf("geometry: invalid part definitions") }
	var ok bool
	if nPoints, ok = r.varUint32(); !ok {
		return 0, 0, 0, nil, bad()
	}
	if nPoints == 0 {
		return 0, 0, 0, nil, nil
	}
	if int64(nPoints) > int64(r.remaining()) {
		return 0, 0, 0, nil, bad()
	}
	if multiPatch && !r.skipVarUint(1) {
		return 0, 0, 0, nil, bad()
	}
	if nParts, ok = r.varUint32(); !ok {
		return 0, 0, 0, nil, bad()
	}
	if int64(nParts) > int64(r.remaining()) || nParts > intMax/4-1 {
		return 0, 0, 0, nil, bad()
	}
	if hasCurveDesc {
		if nCurves, ok = r.varUint32(); !ok || int64(nCurves) > int64(r.remaining()) {
			return 0, 0, 0, nil, bad()
		}
	}
	if nParts == 0 {
		return nPoints, 0, nCurves, nil, nil
	}
	if !r.skipVarUint(4) {
		return 0, 0, 0, nil, bad()
	}
	counts = make([]uint32, nParts)
	var sum uint64
	for i := uint32(0); i < nParts-1; i++ {
		v, ok := r.varUint32()
		if !ok || int64(v) > int64(r.remaining()) {
			return 0, 0, 0, nil, bad()
		}
		counts[i] = v
		sum += uint64(v)
	}
	if sum > uint64(nPoints) {
		return 0, 0, 0, nil, bad()
	}
	counts[nParts-1] = nPoints - uint32(sum)
	return nPoints, nParts, nCurves, counts, nil
}

// decode converts a blob. It returns (nil, nil) for a null shape or an
// unhandled shape type, as OGR returns no geometry for them.
func (d *geomDecoder) decode(blob []byte) (*Geometry, error) {
	r := &shapeReader{b: blob}
	gt := r.varUint32NoCheck()
	hasZ := gt&extShapeZFlag != 0
	hasM := gt&extShapeMFlag != 0
	switch gt & 0xff {
	case shptNull:
		return nil, nil
	case shptPointZ, shptPointZM, shptPoint, shptPointM, shptGeneralPoint:
		if gt&0xff == shptPointZ || gt&0xff == shptPointZM {
			hasZ = true
		}
		if gt == shptPointM || gt == shptPointZM {
			hasM = true
		}
		x := r.varUint64NoCheck()
		y := r.varUint64NoCheck()
		p := Point{X: math.NaN(), Y: math.NaN()}
		if x != 0 {
			p.X = float64(x-1)/d.gi.XYScale + d.gi.XOrigin
		}
		if y != 0 {
			p.Y = float64(y-1)/d.gi.XYScale + d.gi.YOrigin
		}
		g := &Geometry{Type: GeomPoint}
		if hasZ {
			g.HasZ = true
			z := r.varUint64NoCheck()
			p.Z = math.NaN()
			if z != 0 {
				p.Z = float64(z-1)/d.zScale + d.gi.ZOrigin
			}
		}
		if hasM {
			g.HasM = true
			m := r.varUint64NoCheck()
			p.M = math.NaN()
			if m != 0 {
				p.M = float64(m-1)/d.mScale + d.gi.MOrigin
			}
		}
		if !math.IsNaN(p.X) && !math.IsNaN(p.Y) {
			g.Points = []Point{p}
		}
		return g, nil

	case shptMultiPointZM, shptMultiPointZ, shptMultiPoint, shptMultiPointM:
		if gt&0xff == shptMultiPointZM || gt&0xff == shptMultiPointZ {
			hasZ = true
		}
		if gt == shptMultiPointM || gt == shptMultiPointZM {
			hasM = true
		}
		n, ok := r.varUint32()
		if !ok {
			return nil, corruptf("geometry: bad point count")
		}
		g := &Geometry{Type: GeomMultiPoint, HasZ: hasZ, HasM: hasM}
		if n == 0 {
			return g, nil
		}
		if int64(n) > int64(r.remaining()) {
			return nil, corruptf("geometry: point count beyond blob")
		}
		if !r.skipVarUint(4) {
			return nil, corruptf("geometry: truncated")
		}
		pts := make([]Point, n)
		var dx, dy, dz int64
		if err := d.readXY(r, pts, &dx, &dy); err != nil {
			return nil, err
		}
		if hasZ {
			if err := d.readZ(r, pts, &dz); err != nil {
				return nil, err
			}
		}
		g.HasM = false
		if hasM && int64(r.pos)+int64(n) <= int64(len(r.b)) {
			g.HasM = true
			var dm int64
			if err := d.readM(r, pts, &dm); err != nil {
				return nil, err
			}
		}
		for _, p := range pts {
			g.Parts = append(g.Parts, &Geometry{Type: GeomPoint, HasZ: g.HasZ, HasM: g.HasM, Points: []Point{p}})
		}
		return g, nil

	case shptArcZ, shptArcZM, shptArc, shptArcM, shptGeneralPolyline:
		if gt&0xff == shptArcZ || gt&0xff == shptArcZM {
			hasZ = true
		}
		if gt == shptArcM || gt == shptArcZM {
			hasM = true
		}
		nPoints, nParts, nCurves, counts, err := d.readPartDefs(r, gt&extShapeCurveFlag != 0, false)
		if err != nil {
			return nil, err
		}
		if nPoints == 0 || nParts == 0 {
			return &Geometry{Type: GeomLineString, HasZ: hasZ, HasM: hasM}, nil
		}
		if nCurves > 0 {
			save := r.pos
			if g := d.curveGeometry(shptGeneralPolyline, counts, nPoints, nCurves, hasZ, hasM, r); g != nil {
				return g, nil
			}
			r.pos = save
		}
		parts, gotM, err := d.readLinearParts(r, counts, hasZ, hasM)
		if err != nil {
			return nil, err
		}
		if nParts == 1 {
			return &Geometry{Type: GeomLineString, HasZ: hasZ, HasM: gotM, Points: parts[0]}, nil
		}
		g := &Geometry{Type: GeomMultiLineString, HasZ: hasZ, HasM: gotM}
		for _, p := range parts {
			g.Parts = append(g.Parts, &Geometry{Type: GeomLineString, HasZ: hasZ, HasM: gotM, Points: p})
		}
		return g, nil

	case shptPolygonZ, shptPolygonZM, shptPolygon, shptPolygonM, shptGeneralPolygon:
		if gt&0xff == shptPolygonZ || gt&0xff == shptPolygonZM {
			hasZ = true
		}
		if gt == shptPolygonM || gt == shptPolygonZM {
			hasM = true
		}
		nPoints, nParts, nCurves, counts, err := d.readPartDefs(r, gt&extShapeCurveFlag != 0, false)
		if err != nil {
			return nil, err
		}
		if nPoints == 0 || nParts == 0 {
			return &Geometry{Type: GeomPolygon, HasZ: hasZ, HasM: hasM}, nil
		}
		if nCurves > 0 {
			save := r.pos
			if g := d.curveGeometry(shptGeneralPolygon, counts, nPoints, nCurves, hasZ, hasM, r); g != nil {
				return g, nil
			}
			r.pos = save
		}
		parts, gotM, err := d.readLinearParts(r, counts, hasZ, hasM)
		if err != nil {
			return nil, err
		}
		polys := make([]*Geometry, len(parts))
		for i, p := range parts {
			polys[i] = &Geometry{Type: GeomPolygon, HasZ: hasZ, HasM: gotM,
				Parts: []*Geometry{{Type: GeomLineString, HasZ: hasZ, HasM: gotM, Points: p}}}
		}
		if nParts == 1 {
			return polys[0], nil
		}
		return organizePolygons(polys, methodNormal), nil

	case shptMultiPatchM, shptMultiPatch, shptGeneralMultiPatch:
		if gt&0xff != shptGeneralMultiPatch {
			hasZ = true
		}
		nPoints, nParts, _, counts, err := d.readPartDefs(r, false, true)
		if err != nil {
			return nil, err
		}
		if nPoints == 0 || nParts == 0 {
			return &Geometry{Type: GeomPolygon, HasZ: hasZ}, nil
		}
		types := make([]int32, nParts)
		for i := range types {
			v, ok := r.varUint32()
			if !ok {
				return nil, corruptf("geometry: truncated part types")
			}
			types[i] = int32(v)
		}
		pts := make([]Point, nPoints)
		var dx, dy, dz int64
		if err := d.readXY(r, pts, &dx, &dy); err != nil {
			return nil, err
		}
		if hasZ {
			if err := d.readZ(r, pts, &dz); err != nil {
				return nil, err
			}
		}
		starts := make([]int, nParts)
		for i := 1; i < int(nParts); i++ {
			starts[i] = starts[i-1] + int(counts[i-1])
		}
		return createFromMultiPatch(starts, types, pts), nil
	}
	return nil, nil
}

// readLinearParts reads XY, Z and M arrays of all parts. gotM is false when
// an M array is absent (fewer remaining bytes than points).
func (d *geomDecoder) readLinearParts(r *shapeReader, counts []uint32, hasZ, hasM bool) ([][]Point, bool, error) {
	parts := make([][]Point, len(counts))
	var dx, dy int64
	for i, c := range counts {
		parts[i] = make([]Point, c)
		if err := d.readXY(r, parts[i], &dx, &dy); err != nil {
			return nil, false, err
		}
	}
	if hasZ {
		var dz int64
		for i := range parts {
			if err := d.readZ(r, parts[i], &dz); err != nil {
				return nil, false, err
			}
		}
	}
	gotM := false
	if hasM {
		gotM = true
		var dm int64
		for i := range parts {
			if int64(r.pos)+int64(len(parts[i])) > int64(len(r.b)) {
				gotM = false
				for j := 0; j < i; j++ {
					for k := range parts[j] {
						parts[j][k].M = 0
					}
				}
				break
			}
			if err := d.readM(r, parts[i], &dm); err != nil {
				return nil, false, err
			}
		}
	}
	return parts, gotM, nil
}

type curveKind int

const (
	curveArcInteriorPoint curveKind = iota
	curveArcCenterPoint
	curveBezier
	curveEllipseByCenter
)

type curveSegment struct {
	start int
	kind  curveKind
	// arc: x, y (interior or center point), ccw
	// bezier: x, y, x2, y2 (control points)
	// ellipse: x, y (center), rot (degrees), semiMajor, ratio, minor, complete
	x, y, x2, y2    float64
	ccw             bool
	rot, semiMajor  float64
	ratio           float64
	minor, complete bool
}

// curveGeometry is CreateCurveGeometry followed by the curve part of
// OGRCreateFromShapeBin. It returns nil when anything is wrong, so that the
// caller retries without curves.
func (d *geomDecoder) curveGeometry(baseType int, counts []uint32, nPoints, nCurves uint32, hasZ, hasM bool, r *shapeReader) *Geometry {
	nParts := len(counts)
	pts := make([]Point, nPoints)
	var dx, dy int64
	if d.readXY(r, pts, &dx, &dy) != nil {
		return nil
	}
	if hasZ {
		var dz int64
		if d.readZ(r, pts, &dz) != nil {
			return nil
		}
	}
	if hasM {
		if r.at(r.pos) == 66 {
			r.pos++
			hasM = false
		} else {
			var dm int64
			if d.readM(r, pts, &dm) != nil {
				return nil
			}
		}
	}
	type rawCurve struct {
		start, typ uint32
		data       []byte
	}
	raws := make([]rawCurve, 0, min(int(nCurves), 1024))
	for i := uint32(0); i < nCurves; i++ {
		start, ok := r.varUint32()
		if !ok {
			return nil
		}
		typ, ok := r.varUint32()
		if !ok {
			return nil
		}
		size := 0
		switch typ {
		case segArc:
			size = 2*8 + 4
		case segBezier:
			size = 4 * 8
		case segEllipse:
			size = 5*8 + 4
		}
		if size == 0 || r.pos+size > len(r.b) {
			return nil
		}
		raws = append(raws, rawCurve{start, typ, r.b[r.pos : r.pos+size]})
		r.pos += size
	}

	// OGRCreateFromShapeBin checks.
	if nPoints > 50*1000*1000 || nParts > 10*1000*1000 {
		return nil
	}
	starts := make([]int, nParts)
	for i := 1; i < nParts; i++ {
		starts[i] = starts[i-1] + int(counts[i-1])
	}
	for i := 0; i < nParts; i++ {
		if starts[i] < 0 || starts[i] >= int(nPoints) || (i > 0 && starts[i] <= starts[i-1]) {
			return nil
		}
	}
	allNaN := hasM && nPoints > 0
	if hasM {
		for _, p := range pts {
			if !math.IsNaN(p.M) {
				allNaN = false
				break
			}
		}
	}
	if allNaN {
		hasM = false
	}
	var curves []curveSegment
	for _, rc := range raws {
		start := int32(rc.start)
		if start < 0 || int64(start) >= int64(nPoints) || (len(curves) > 0 && int(start) <= curves[len(curves)-1].start) {
			break
		}
		b := rc.data
		switch rc.typ {
		case segArc:
			v1, v2 := f64(b), f64(b[8:])
			bitsv := i32(b[16:])
			if bitsv&arcIP != 0 && bitsv&arcLine == 0 {
				curves = append(curves, curveSegment{start: int(start), kind: curveArcInteriorPoint, x: v1, y: v2})
			} else if bitsv&arcEmpty == 0 && bitsv&arcLine == 0 && bitsv&arcPoint == 0 {
				curves = append(curves, curveSegment{start: int(start), kind: curveArcCenterPoint, x: v1, y: v2, ccw: bitsv&arcCCW != 0})
			}
		case segBezier:
			curves = append(curves, curveSegment{start: int(start), kind: curveBezier,
				x: f64(b), y: f64(b[8:]), x2: f64(b[16:]), y2: f64(b[24:])})
		case segEllipse:
			bitsv := i32(b[40:])
			if bitsv&ellipseCenterTo == 0 && bitsv&ellipseCenterFrom == 0 {
				curves = append(curves, curveSegment{start: int(start), kind: curveEllipseByCenter,
					x: f64(b), y: f64(b[8:]), rot: f64(b[16:]) / math.Pi * 180,
					semiMajor: f64(b[24:]), ratio: f64(b[32:]),
					minor: bitsv&ellipseMinor != 0, complete: bitsv&ellipseComplete != 0})
			}
		}
	}
	if !hasZ {
		for i := range pts {
			pts[i].Z = 0
		}
	}
	if !hasM {
		for i := range pts {
			pts[i].M = 0
		}
	}
	partLen := func(i int) int {
		if i == nParts-1 {
			return int(nPoints) - starts[i]
		}
		return starts[i+1] - starts[i]
	}
	var g *Geometry
	if baseType == shptGeneralPolyline {
		if nParts == 1 {
			if len(curves) > 0 {
				c, _ := shapeCompoundCurve(0, int(nPoints), curves, 0, pts, hasZ, hasM)
				g = c
			} else {
				g = &Geometry{Type: GeomLineString, HasZ: hasZ, HasM: hasM, Points: pts}
			}
		} else if len(curves) > 0 {
			g = &Geometry{Type: GeomMultiCurve, HasZ: hasZ, HasM: hasM}
			idx := 0
			for i := 0; i < nParts; i++ {
				c, next := shapeCompoundCurve(starts[i], partLen(i), curves, idx, pts, hasZ, hasM)
				idx = next
				if c == nil {
					return nil
				}
				g.Parts = append(g.Parts, c)
			}
		} else {
			g = &Geometry{Type: GeomMultiLineString, HasZ: hasZ, HasM: hasM}
			for i := 0; i < nParts; i++ {
				g.Parts = append(g.Parts, &Geometry{Type: GeomLineString, HasZ: hasZ, HasM: hasM,
					Points: pts[starts[i] : starts[i]+partLen(i)]})
			}
		}
	} else {
		if len(curves) > 0 {
			if nParts == 1 {
				ring, _ := shapeCompoundCurve(starts[0], int(nPoints)-starts[0], curves, 0, pts, hasZ, hasM)
				if ring == nil || !curveRingOK(ring) {
					return nil
				}
				g = &Geometry{Type: GeomCurvePolygon, HasZ: hasZ, HasM: hasM, Parts: []*Geometry{ring}}
			} else {
				polys := make([]*Geometry, 0, nParts)
				idx := 0
				for i := 0; i < nParts; i++ {
					ring, next := shapeCompoundCurve(starts[i], partLen(i), curves, idx, pts, hasZ, hasM)
					idx = next
					if ring == nil || !curveRingOK(ring) {
						return nil
					}
					polys = append(polys, &Geometry{Type: GeomCurvePolygon, HasZ: hasZ, HasM: hasM, Parts: []*Geometry{ring}})
				}
				g = organizePolygons(polys, methodNormal)
			}
		} else {
			polys := make([]*Geometry, nParts)
			for i := 0; i < nParts; i++ {
				polys[i] = &Geometry{Type: GeomPolygon, HasZ: hasZ, HasM: hasM, Parts: []*Geometry{
					{Type: GeomLineString, HasZ: hasZ, HasM: hasM, Points: pts[starts[i] : starts[i]+partLen(i)]}}}
			}
			if nParts == 1 {
				g = polys[0]
			} else {
				method := methodOnlyCCW
				if !isClockwise(polys[0].Parts[0].Points, 2) {
					method = methodNormal
				}
				g = organizePolygons(polys, method)
			}
		}
	}
	return g
}

// curveRingOK is OGRCurvePolygon::checkRing: a LineString ring needs 4
// points.
func curveRingOK(ring *Geometry) bool {
	return ring.Type != GeomLineString || len(ring.Points) >= 4
}

// getAngleOnEllipse returns the angle in degrees of a point regarding the
// ellipse semi-major axis.
func getAngleOnEllipse(px, py, cx, cy, rotDeg, semiMajor, semiMinor float64) float64 {
	if semiMajor == 0 || semiMinor == 0 {
		return 0
	}
	rot := rotDeg * math.Pi / 180
	cr, sr := math.Cos(rot), math.Sin(rot)
	dx, dy := px-cx, py-cy
	cosA := (cr*dx - sr*dy) / semiMajor
	sinA := (sr*dx + cr*dy) / semiMinor
	a := math.Atan2(sinA, cosA) / math.Pi * 180
	if a < -180 {
		return a + 360
	}
	return a
}

// compoundBuilder accumulates the members of a compound curve, applying
// OGRCompoundCurve::addCurveDirectly checks.
type compoundBuilder struct {
	parts      []*Geometry
	hasZ, hasM bool
}

func (cb *compoundBuilder) add(c *Geometry) bool {
	if len(c.Points) == 1 {
		return false
	}
	if len(cb.parts) > 0 {
		last := cb.parts[len(cb.parts)-1]
		if len(last.Points) == 0 || len(c.Points) == 0 {
			return false
		}
		end := last.Points[len(last.Points)-1]
		far := func(p Point) bool {
			const eps = 1e-14
			return math.Abs(end.X-p.X) > eps*math.Abs(p.X) ||
				math.Abs(end.Y-p.Y) > eps*math.Abs(p.Y) ||
				(cb.hasZ && math.Abs(end.Z-p.Z) > eps*math.Abs(p.Z))
		}
		if far(c.Points[0]) {
			if far(c.Points[len(c.Points)-1]) {
				return false
			}
			for i, j := 0, len(c.Points)-1; i < j; i, j = i+1, j-1 {
				c.Points[i], c.Points[j] = c.Points[j], c.Points[i]
			}
		}
		c.Points[0] = end
	}
	cb.parts = append(cb.parts, c)
	return true
}

// shapeCompoundCurve is OGRShapeCreateCompoundCurve. It returns the curve
// (a CompoundCurve, or a LineString when there is no circular arc) and the
// index of the first curve of the next part.
func shapeCompoundCurve(partStart, partPoints int, curves []curveSegment, firstCurve int, pts []Point, hasZ, hasM bool) (*Geometry, int) {
	cb := &compoundBuilder{hasZ: hasZ, hasM: hasM}
	lastPoint := partStart
	hasArcs := false
	lastCurve := firstCurve
	newLine := func(p []Point) *Geometry {
		return &Geometry{Type: GeomLineString, HasZ: hasZ, HasM: hasM, Points: append([]Point(nil), p...)}
	}
	zAt := func(i int) float64 {
		if hasZ {
			return pts[i].Z
		}
		return 0
	}
	mAt := func(i int) float64 {
		if hasM {
			return pts[i].M
		}
		return 0
	}
	i := firstCurve
	end := partStart + partPoints
	for ; i < len(curves); i++ {
		c := curves[i]
		s := c.start
		if s < partStart {
			continue
		}
		if s >= end {
			lastCurve = i
			break
		}
		if s > lastPoint {
			cb.add(newLine(pts[lastPoint : s+1]))
		}
		hasNext := s+1 < end
		p1 := Point{pts[s].X, pts[s].Y, zAt(s), mAt(s)}
		var p3 Point
		if hasNext {
			p3 = Point{pts[s+1].X, pts[s+1].Y, zAt(s + 1), mAt(s + 1)}
		}
		switch {
		case c.kind == curveArcInteriorPoint && hasNext:
			p2 := Point{c.x, c.y, zAt(s), 0}
			if p1.X == p3.X && p1.Y == p3.Y {
				if p1.X != p2.X || p1.Y != p2.Y {
					hasArcs = true
					cx := (p1.X + p2.X) / 2
					cy := (p1.Y + p2.Y) / 2
					i1 := Point{cx - (p2.Y - cy), cy + (p1.X - cx), zAt(s), 0}
					i2 := Point{cx + (p2.Y - cy), cy - (p1.X - cx), zAt(s), 0}
					cb.add(&Geometry{Type: GeomCircularString, HasZ: hasZ, HasM: hasM, Points: []Point{p1, i1, p2, i2, p3}})
				}
			} else {
				hasArcs = true
				if !cb.add(&Geometry{Type: GeomCircularString, HasZ: hasZ, HasM: hasM, Points: []Point{p1, p2, p3}}) {
					return nil, lastCurve
				}
			}
		case c.kind == curveArcCenterPoint && hasNext:
			a0 := math.Atan2(pts[s].Y-c.y, pts[s].X-c.x)
			ddy := pts[s+1].Y - c.y
			ddx := pts[s+1].X - c.x
			a1 := math.Atan2(ddy, ddx)
			radius := math.Sqrt(ddx*ddx + ddy*ddy)
			if c.ccw {
				if a0 >= a1 {
					a1 += 2 * math.Pi
				}
			} else if a0 <= a1 {
				a1 -= 2 * math.Pi
			}
			mid := (a0 + a1) / 2
			p2 := Point{c.x + radius*math.Cos(mid), c.y + radius*math.Sin(mid), zAt(s), 0}
			hasArcs = true
			cb.add(&Geometry{Type: GeomCircularString, HasZ: hasZ, HasM: hasM, Points: []Point{p1, p2, p3}})
		case c.kind == curveBezier && hasNext:
			x0, y0 := pts[s].X, pts[s].Y
			x1, y1, x2, y2 := c.x, c.y, c.x2, c.y2
			x3, y3 := pts[s+1].X, pts[s+1].Y
			sa := math.Atan2(y1-y0, x1-x0)
			ea := math.Atan2(y3-y2, x3-x2)
			if sa+math.Pi < ea {
				sa += 2 * math.Pi
			} else if ea+math.Pi < sa {
				ea += 2 * math.Pi
			}
			step := defaultArcStepDegrees / 180 * math.Pi
			lts := (x1-x0)*(x1-x0) + (y1-y0)*(y1-y0)
			lte := (x3-x2)*(x3-x2) + (y3-y2)*(y3-y2)
			l := (x3-x0)*(x3-x0) + (y3-y0)*(y3-y0)
			n := 1
			if l >= 1e-9 {
				n = int(math.Min(1000, math.Ceil(math.Max(2, math.Abs(ea-sa)/step)*math.Max(1, 5*(lts+lte)/l))))
			}
			line := make([]Point, n+1)
			line[0] = p1
			for j := 1; j < n; j++ {
				t := float64(j) / float64(n)
				line[j] = Point{
					X: (1-t)*(1-t)*(1-t)*x0 + 3*(1-t)*(1-t)*t*x1 + 3*(1-t)*t*t*x2 + t*t*t*x3,
					Y: (1-t)*(1-t)*(1-t)*y0 + 3*(1-t)*(1-t)*t*y1 + 3*(1-t)*t*t*y2 + t*t*t*y3,
				}
			}
			line[n] = p3
			if !cb.add(&Geometry{Type: GeomLineString, HasZ: hasZ, HasM: hasM, Points: line}) {
				return nil, lastCurve
			}
		case c.kind == curveEllipseByCenter && hasNext:
			semiMinor := c.semiMajor * c.ratio
			rot := -c.rot
			as := getAngleOnEllipse(pts[s].X, pts[s].Y, c.x, c.y, rot, c.semiMajor, semiMinor)
			ae := getAngleOnEllipse(pts[s+1].X, pts[s+1].Y, c.x, c.y, rot, c.semiMajor, semiMinor)
			sa, ea := -as, -ae
			if c.complete {
				ea = sa + 360
			} else if c.minor {
				if ea > sa+180 {
					ea -= 360
				} else if ea < sa-180 {
					ea += 360
				}
			} else {
				if ea > sa && ea < sa+180 {
					ea -= 360
				} else if ea < sa && ea > sa-180 {
					ea += 360
				}
			}
			line := approximateArcAngles(c.x, c.y, zAt(s), c.semiMajor, semiMinor, rot, sa, ea, 0)
			if len(line) >= 2 {
				line[0] = p1
				line[len(line)-1] = p3
			}
			cb.add(&Geometry{Type: GeomLineString, HasZ: hasZ, HasM: hasM, Points: line})
		case hasNext:
			cb.add(newLine(pts[s : s+2]))
		}
		lastPoint = s + 1
	}
	if i == len(curves) {
		lastCurve = i
	}
	if lastPoint < end-1 {
		if !cb.add(newLine(pts[lastPoint:end])) {
			return nil, lastCurve
		}
	}
	if !hasArcs {
		ls := &Geometry{Type: GeomLineString, HasZ: hasZ, HasM: hasM}
		for k, p := range cb.parts {
			if k == 0 {
				ls.Points = append(ls.Points, p.Points...)
			} else if len(p.Points) > 0 {
				ls.Points = append(ls.Points, p.Points[1:]...)
			}
		}
		return ls, lastCurve
	}
	return &Geometry{Type: GeomCompoundCurve, HasZ: hasZ, HasM: hasM, Parts: cb.parts}, lastCurve
}

// createFromMultiPatch is OGRCreateFromMultiPatch. The result is always 3D.
func createFromMultiPatch(starts []int, types []int32, pts []Point) *Geometry {
	nParts := len(starts)
	nPoints := len(pts)
	partLen := func(i int) int {
		if i == nParts-1 {
			return nPoints - starts[i]
		}
		return starts[i+1] - starts[i]
	}
	type edge [6]float64
	edges := make(map[edge][2]int)
	mkEdge := func(a, b Point) edge {
		if a.X > b.X || (a.X == b.X && (a.Y > b.Y || (a.Y == b.Y && a.Z > b.Z))) {
			a, b = b, a
		}
		return edge{a.X, a.Y, a.Z, b.X, b.Y, b.Z}
	}
	register := func(a, b Point, part int) bool {
		e := mkEdge(a, b)
		o, ok := edges[e]
		if !ok {
			edges[e] = [2]int{part, -1}
			return true
		}
		if o[1] < 0 {
			o[1] = part
			edges[e] = o
			return true
		}
		return false
	}
	tri := func(a, b, c Point) *Geometry {
		return &Geometry{Type: GeomTriangle, HasZ: true, Parts: []*Geometry{
			{Type: GeomLineString, HasZ: true, Points: []Point{a, b, c, a}}}}
	}
	z3 := func(p Point) Point { return Point{X: p.X, Y: p.Y, Z: p.Z} }

	tinCandidate := nParts >= 2
	dup := make(map[int]bool)
	for i := 0; i < nParts; i++ {
		n := partLen(i)
		s := starts[i]
		if types[i] == shppOuterRing && n == 4 &&
			pts[s].X == pts[s+3].X && pts[s].Y == pts[s+3].Y && pts[s].Z == pts[s+3].Z &&
			!anyNaN(pts[s], pts[s+1], pts[s+2]) {
			isDup := false
			if i > 0 {
				isDup = true
				ps := starts[i-1]
				for j := 0; j < 3; j++ {
					if !(pts[s+j].X == pts[ps+j].X && pts[s+j].Y == pts[ps+j].Y && pts[s+j].Z == pts[ps+j].Z) {
						isDup = false
						break
					}
				}
			}
			if isDup {
				dup[i] = true
			} else if register(pts[s], pts[s+1], i) && register(pts[s+1], pts[s+2], i) && register(pts[s+2], pts[s+3], i) {
			} else {
				tinCandidate = false
				break
			}
		} else {
			tinCandidate = false
			break
		}
	}
	if tinCandidate {
		visited := map[int]bool{}
		toVisit := map[int]bool{0: true}
		for len(toVisit) > 0 {
			part := -1
			for k := range toVisit {
				if part < 0 || k < part {
					part = k
				}
			}
			visited[part] = true
			delete(toVisit, part)
			s := starts[part]
			for j := 0; j < 3; j++ {
				o := edges[mkEdge(pts[s+j], pts[s+j+1])]
				other := o[0]
				if other == part {
					other = o[1]
				}
				if other >= 0 && !visited[other] {
					toVisit[other] = true
				}
			}
		}
		if len(visited) == nParts-len(dup) {
			tin := &Geometry{Type: GeomTIN, HasZ: true}
			for i := 0; i < nParts; i++ {
				if dup[i] {
					continue
				}
				s := starts[i]
				tin.Parts = append(tin.Parts, tri(z3(pts[s]), z3(pts[s+1]), z3(pts[s+2])))
			}
			return tin
		}
	}

	gc := &Geometry{Type: GeomGeometryCollection, HasZ: true}
	var mp, lastPoly *Geometry
	flushPoly := func() {
		if mp != nil && lastPoly != nil {
			mp.Parts = append(mp.Parts, lastPoly)
			lastPoly = nil
		}
	}
	for i := 0; i < nParts; i++ {
		n := partLen(i)
		p := pts[starts[i] : starts[i]+n]
		switch types[i] & 0xf {
		case shppTriStrip:
			flushPoly()
			tin := &Geometry{Type: GeomTIN, HasZ: true}
			for v := 0; v < n-2; v++ {
				tin.Parts = append(tin.Parts, tri(z3(p[v]), z3(p[v+1]), z3(p[v+2])))
			}
			gc.Parts = append(gc.Parts, tin)
		case shppTriFan:
			flushPoly()
			tin := &Geometry{Type: GeomTIN, HasZ: true}
			for v := 0; v < n-2; v++ {
				tin.Parts = append(tin.Parts, tri(z3(p[0]), z3(p[v+1]), z3(p[v+2])))
			}
			gc.Parts = append(gc.Parts, tin)
		case shppOuterRing, shppInnerRing, shppFirstRing, shppRing:
			if mp == nil {
				mp = &Geometry{Type: GeomMultiPolygon, HasZ: true}
			}
			t := types[i] & 0xf
			if lastPoly != nil && (t == shppOuterRing || t == shppFirstRing) {
				mp.Parts = append(mp.Parts, lastPoly)
				lastPoly = nil
			}
			if lastPoly == nil {
				lastPoly = &Geometry{Type: GeomPolygon, HasZ: true}
			}
			ring := make([]Point, 0, n+1)
			for _, q := range p {
				ring = append(ring, z3(q))
			}
			if len(ring) > 0 {
				f, l := ring[0], ring[len(ring)-1]
				if f.X != l.X || f.Y != l.Y || f.Z != l.Z {
					ring = append(ring, f)
				}
			}
			lastPoly.Parts = append(lastPoly.Parts, &Geometry{Type: GeomLineString, HasZ: true, Points: ring})
		case shppTriangles:
			flushPoly()
			tin := &Geometry{Type: GeomTIN, HasZ: true}
			for v := 0; v < n-2; v += 3 {
				tin.Parts = append(tin.Parts, tri(z3(p[v]), z3(p[v+1]), z3(p[v+2])))
			}
			gc.Parts = append(gc.Parts, tin)
		}
	}
	flushPoly()
	if mp != nil {
		gc.Parts = append(gc.Parts, mp)
	}
	if len(gc.Parts) == 1 {
		return gc.Parts[0]
	}
	return gc
}

func anyNaN(ps ...Point) bool {
	for _, p := range ps {
		if math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsNaN(p.Z) {
			return true
		}
	}
	return false
}
