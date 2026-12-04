package makevalid

import (
	"context"
	"log"

	"github.com/go-spatial/geom"
	"github.com/go-spatial/geom/encoding/wkt"
	"github.com/go-spatial/geom/planar"
	"github.com/go-spatial/geom/planar/triangulate/constrained"
)

// triangulation is a constrained triangulation of segments with each of its
// regions labelled as inside or outside the geometry.
//
// The segments are constraints, so they divide the triangulation into
// regions, and all of a region is on one side of the geometry. The hitmap is
// asked once per region, about the centre of the region's largest triangle,
// which keeps the question well away from the edges where the answer changes.
type triangulation struct {
	tr        *constrained.Triangulation
	triangles []constrained.Triangle
	region    []int
	inside    []bool
}

func triangulate(ctx context.Context, segs []geom.Line, hm planar.HitMapper) (*triangulation, error) {
	if debug {
		log.Printf("Step   3 : generate triangles")
	}
	constraints := make([][2][2]float64, len(segs))
	for i := range segs {
		constraints[i] = [2][2]float64(segs[i])
	}
	tr, err := constrained.New(ctx, nil, constraints)
	if err != nil {
		if debug {
			log.Println("Step     3a: got error", err)
		}
		return nil, err
	}
	t := &triangulation{tr: tr}
	var count int
	t.triangles, t.region, count = tr.Regions()
	t.inside = make([]bool, count)
	if debug {
		log.Printf("Step   4 : label regions")
	}

	// the largest triangle of each region; region 0 reaches the frame and is outside
	largest := make([]int, count)
	area := make([]float64, count)
	for i := range largest {
		largest[i] = -1
	}
	for i := range t.triangles {
		r := t.region[i]
		if r == 0 {
			continue
		}
		p := t.triangles[i].Points
		a := (p[1][0]-p[0][0])*(p[2][1]-p[0][1]) - (p[1][1]-p[0][1])*(p[2][0]-p[0][0])
		if largest[r] < 0 || a > area[r] {
			largest[r], area[r] = i, a
		}
	}
	for r := 1; r < count; r++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if largest[r] < 0 {
			continue
		}
		t.inside[r] = hm.LabelFor(geom.Triangle(t.triangles[largest[r]].Points).Center()) == planar.Inside
	}
	return t, nil
}

func (t *triangulation) insideTriangles() []geom.Triangle {
	triangles := make([]geom.Triangle, 0, len(t.triangles))
	for i := range t.triangles {
		if t.inside[t.region[i]] {
			triangles = append(triangles, geom.Triangle(t.triangles[i].Points))
		}
	}
	return triangles
}

// InsideTrianglesForSegments triangulates the segments and returns the
// triangles the hitmap labels as inside.
func InsideTrianglesForSegments(ctx context.Context, segs []geom.Line, hm planar.HitMapper) ([]geom.Triangle, error) {
	t, err := triangulate(ctx, segs, hm)
	if err != nil {
		return nil, err
	}
	triangles := t.insideTriangles()
	if debug {
		log.Printf("Step   4b: Inside Triangles:\n%v", wkt.MustEncode(triangles))
	}
	return triangles, nil
}

// InsideTrianglesForMultiPolygon returns triangles that are painted as inside triangles for the multipolygon
func InsideTrianglesForMultiPolygon(ctx context.Context, clipbox *geom.Extent, multipolygon *geom.MultiPolygon, hm planar.HitMapper) ([]geom.Triangle, error) {
	t, err := triangulateMultiPolygon(ctx, clipbox, multipolygon, hm)
	if err != nil || t == nil {
		return nil, err
	}
	triangles := t.insideTriangles()
	if len(triangles) == 0 {
		return nil, nil
	}
	return triangles, nil
}

// triangulateMultiPolygon triangulates the part of the multipolygon in the
// clip box. It returns nil if there is nothing in the box.
//
// The edges of the rings, cut to the clip box, and the edges of the clip box
// are the constraints of the triangulation. Rings may cross themselves and
// each other, touch and overlap: the triangulation splits constraints where
// they meet.
func triangulateMultiPolygon(ctx context.Context, clipbox *geom.Extent, multipolygon *geom.MultiPolygon, hm planar.HitMapper) (*triangulation, error) {
	var segs []geom.Line
	for _, ply := range *multipolygon {
		for _, ring := range ply {
			for i := range ring {
				a, b := ring[i], ring[(i+1)%len(ring)]
				if clipbox != nil {
					var ok bool
					if a, b, ok = clipSegment(a, b, clipbox); !ok {
						continue
					}
				}
				if a != b {
					segs = append(segs, geom.Line{a, b})
				}
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if len(segs) == 0 {
		// nothing of the boundary is in the clip box: the box is all inside
		// or all outside
		if clipbox == nil || hm.LabelFor([2]float64{(clipbox.MinX() + clipbox.MaxX()) / 2, (clipbox.MinY() + clipbox.MaxY()) / 2}) != planar.Inside {
			return nil, nil
		}
	}
	if clipbox != nil {
		for _, e := range clipbox.Edges(nil) {
			segs = append(segs, geom.Line(e))
		}
		hm = clippedHitMap{HitMapper: hm, box: clipbox}
	}
	if debug {
		log.Printf("Step   2 : segments(%v) to use in triangulation.", len(segs))
		log.Printf("Step   2a: %v", wkt.MustEncode(segs))
	}
	return triangulate(ctx, segs, hm)
}

// clippedHitMap labels everything outside the box as outside.
type clippedHitMap struct {
	planar.HitMapper
	box *geom.Extent
}

func (hm clippedHitMap) LabelFor(pt [2]float64) planar.Label {
	if pt[0] < hm.box.MinX() || pt[0] > hm.box.MaxX() || pt[1] < hm.box.MinY() || pt[1] > hm.box.MaxY() {
		return planar.Outside
	}
	return hm.HitMapper.LabelFor(pt)
}

// clipSegment cuts the segment a to b to the box. ok is false if no part of
// it is in the box. A cut end is put exactly on the edge of the box it was cut
// by, so that it is a point of that edge.
func clipSegment(a, b [2]float64, box *geom.Extent) (_, _ [2]float64, ok bool) {
	min := [2]float64{box.MinX(), box.MinY()}
	max := [2]float64{box.MaxX(), box.MaxY()}
	for axis := 0; axis < 2; axis++ {
		other := 1 - axis
		// each end is cut on the original line, not on an already cut one
		oa, ob := a, b
		cut := func(p *[2]float64, v float64) {
			t := (v - oa[axis]) / (ob[axis] - oa[axis])
			p[other] = oa[other] + t*(ob[other]-oa[other])
			p[axis] = v
		}
		if (a[axis] < min[axis] && b[axis] < min[axis]) || (a[axis] > max[axis] && b[axis] > max[axis]) {
			return a, b, false
		}
		if a[axis] < min[axis] {
			cut(&a, min[axis])
		} else if a[axis] > max[axis] {
			cut(&a, max[axis])
		}
		if b[axis] < min[axis] {
			cut(&b, min[axis])
		} else if b[axis] > max[axis] {
			cut(&b, max[axis])
		}
	}
	// cutting in y can only move x inwards, but rounding may leave it an ulp out
	for _, p := range []*[2]float64{&a, &b} {
		if p[0] < min[0] {
			p[0] = min[0]
		} else if p[0] > max[0] {
			p[0] = max[0]
		}
	}
	return a, b, true
}
