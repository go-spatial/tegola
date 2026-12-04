package hitmap

import (
	"log"
	"math"

	"github.com/go-spatial/geom/encoding/wkt"

	"github.com/go-spatial/geom"
	"github.com/go-spatial/geom/planar"
	"github.com/go-spatial/geom/planar/triangulate/constrained"
)

// PolygonHM implements a basic hit map that gives the label for a point based on the order of the rings.
type PolygonHM struct {
	// clipBox this is going to be either the clipping area or the bouding box of all the rings.
	// This allows us to quickly determine if a point is outside the set of rings.
	clipBox *geom.Extent
	// plys are the polygons as given: outer ring first, then holes
	plys [][][][2]float64
}

// MustNewFromPolygons is like NewFromPolygons except on error it will panic.
func MustNewFromPolygons(clipbox *geom.Extent, plys ...[][][2]float64) *PolygonHM {
	p, err := NewFromPolygons(clipbox, plys...)
	if err != nil {
		panic(err)
	}
	return p
}

// NewFromPolygons assumes that the outer ring of each polygon is inside, and each inner ring is inside.
func NewFromPolygons(clipbox *geom.Extent, plys ...[][][2]float64) (*PolygonHM, error) {

	hm := &PolygonHM{
		clipBox: new(geom.Extent),
		plys:    plys,
	}
	if clipbox != nil {
		*hm.clipBox = *clipbox
	}
	if debug {
		log.Printf("Setting up Hitmap")
		log.Printf("Polygons provided % 5v", len(plys))
		for i := range plys {
			log.Printf("[% 3v] Polygons Rings:[% 3v]", i, len(plys[i]))
			for j := range plys[i] {
				log.Printf("\t[%v]Ring: %v", j, wkt.MustEncode(geom.LineString(plys[i][j])))
			}
		}
	}

	if clipbox == nil {
		// the bounding box of all the rings
		for i := range plys {
			for j := range plys[i] {
				hm.clipBox.AddPoints(plys[i][j]...)
			}
		}
	}
	return hm, nil
}

// LabelFor returns the label for the given point.
func (hm *PolygonHM) LabelFor(pt [2]float64) planar.Label {
	if hm == nil || !hm.clipBox.ContainsPoint(pt) {
		return planar.Outside
	}
	// a point is inside if it is inside any of the polygons: inside the
	// polygon's outer ring and not inside one of its holes. A hole only
	// counts against its own polygon, so a polygon that sits in another
	// polygon's hole (an island in a lake) is inside.
	for _, ply := range hm.plys {
		if len(ply) == 0 || !ringContains(ply[0], pt, true) {
			continue
		}
		inHole := false
		for _, hole := range ply[1:] {
			if ringContains(hole, pt, false) {
				inHole = true
				break
			}
		}
		if !inHole {
			return planar.Inside
		}
	}
	return planar.Outside
}

// ringContains reports whether the point is inside the ring by the even-odd
// rule, so both lobes of a ring that crosses itself are inside. The test is
// exact. A point on the ring itself gets onBorder.
func ringContains(ring [][2]float64, pt [2]float64, onBorder bool) bool {
	inside := false
	for i := range ring {
		a, b := ring[i], ring[(i+1)%len(ring)]
		if a == b {
			continue
		}
		if (a[1] > pt[1]) == (b[1] > pt[1]) {
			// the edge does not cross the horizontal line through the
			// point, but the point may be on a horizontal edge
			if a[1] == pt[1] && b[1] == pt[1] && math.Min(a[0], b[0]) <= pt[0] && pt[0] <= math.Max(a[0], b[0]) {
				return onBorder
			}
			continue
		}
		o := constrained.Orient(a, b, pt)
		if o == 0 {
			return onBorder
		}
		// count the edge if the point is to its left looking up the edge
		if (o > 0) == (b[1] > a[1]) {
			inside = !inside
		}
	}
	return inside
}

func (hm *PolygonHM) Extent() [4]float64 { return hm.clipBox.Extent() }

// Area returns the area covered by the hitmap.
func (hm *PolygonHM) Area() float64 { return hm.clipBox.Area() }
