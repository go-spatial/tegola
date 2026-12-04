package makevalid

import (
	"github.com/go-spatial/geom"
	"github.com/go-spatial/geom/planar/triangulate/constrained"
)

// cleanRings returns the multipolygon without the ring points that do not
// change what is inside it: repeated points, points on the straight line
// between their neighbours, and the tips of spikes (where the ring goes out
// and comes back along the same line). Rings left with less than three points
// are dropped, and a polygon whose outer ring is dropped goes with it.
//
// Geometries snapped to a grid, as tile coordinates are, are full of such
// points, and most of them are valid without them.
//
// The tests are exact. The input is not modified; rings without such points
// are shared with it.
func cleanRings(mp geom.MultiPolygon) geom.MultiPolygon {
	var out geom.MultiPolygon
	changed := false
	for i, ply := range mp {
		var np geom.Polygon
		plyChanged := false
		for j, ring := range ply {
			cr := cleanRing(ring)
			if len(cr) != len(ring) {
				if !plyChanged {
					plyChanged = true
					np = append(make(geom.Polygon, 0, len(ply)), ply[:j]...)
				}
			}
			if len(cr) == 0 {
				if j == 0 {
					// the polygon has no inside
					np = nil
					break
				}
				continue
			}
			if plyChanged {
				np = append(np, cr)
			}
		}
		if plyChanged && !changed {
			changed = true
			out = append(make(geom.MultiPolygon, 0, len(mp)), mp[:i]...)
		}
		if !changed {
			continue
		}
		if !plyChanged {
			out = append(out, ply)
		} else if len(np) > 0 {
			out = append(out, np)
		}
	}
	if !changed {
		return mp
	}
	return out
}

// cleanRing cleans one ring; see cleanRings. It returns the ring itself if
// there is nothing to take out, and nil if nothing with an inside is left.
func cleanRing(ring [][2]float64) [][2]float64 {
	n := len(ring)
	if n < 3 {
		return nil
	}
	// is there anything to do?
	dirty := false
	for i := 0; i < n; i++ {
		if constrained.Orient(ring[(i+n-1)%n], ring[i], ring[(i+1)%n]) == 0 {
			dirty = true
			break
		}
	}
	if !dirty {
		return ring
	}
	out := make([][2]float64, 0, n)
	for _, p := range ring {
		// a point on one line with the two before it makes the one before
		// it a point on a straight side, the tip of a spike or a repeat
		for len(out) >= 2 && constrained.Orient(out[len(out)-2], out[len(out)-1], p) == 0 {
			out = out[:len(out)-1]
		}
		if len(out) == 1 && out[0] == p {
			continue
		}
		out = append(out, p)
	}
	// the same where the end of the ring meets its start
	for {
		m := len(out)
		if m < 3 {
			return nil
		}
		if constrained.Orient(out[m-2], out[m-1], out[0]) == 0 {
			out = out[:m-1]
			continue
		}
		if constrained.Orient(out[m-1], out[0], out[1]) == 0 {
			out = out[1:]
			continue
		}
		return out
	}
}
