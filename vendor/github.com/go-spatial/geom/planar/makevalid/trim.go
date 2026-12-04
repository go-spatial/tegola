package makevalid

import "github.com/go-spatial/geom"

// trimToBox returns the multipolygon with the parts of its rings that are far
// from the box taken out, so that the work that follows depends on what is in
// the box and not on the size of the geometry.
//
// A run of consecutive ring points that are all beyond the same side of the
// box (all left of it, all above it, and so on) is replaced by its first and
// last point. The straight line between those two stays beyond that side, so
// the ring is moved only outside the box: every point in the box is inside the
// trimmed ring exactly when it was inside the original one, and every edge
// that enters the box keeps both of its end points. No coordinate is computed,
// so nothing is rounded.
//
// A ring that is entirely beyond one side of the box is dropped. If that ring
// is the outer ring of a polygon the polygon is dropped with its holes: no
// point of the box is inside it.
//
// The input is not modified. Rings without anything to trim are shared with
// the input.
func trimToBox(mp geom.MultiPolygon, box *geom.Extent) geom.MultiPolygon {
	if box == nil {
		return mp
	}
	minx, miny, maxx, maxy := box.MinX(), box.MinY(), box.MaxX(), box.MaxY()
	code := func(p [2]float64) (c uint8) {
		if p[0] < minx {
			c |= 1
		} else if p[0] > maxx {
			c |= 2
		}
		if p[1] < miny {
			c |= 4
		} else if p[1] > maxy {
			c |= 8
		}
		return c
	}
	out := make(geom.MultiPolygon, 0, len(mp))
	for _, ply := range mp {
		var np geom.Polygon
		for j, ring := range ply {
			tr := trimRing(ring, code)
			if len(tr) == 0 {
				if j == 0 {
					// no point of the box is inside this polygon
					break
				}
				continue
			}
			np = append(np, tr)
		}
		if len(np) > 0 {
			out = append(out, np)
		}
	}
	return out
}

// trimRing trims one ring; see trimToBox. It returns nil for a ring that is
// entirely beyond one side of the box.
func trimRing(ring [][2]float64, code func([2]float64) uint8) [][2]float64 {
	n := len(ring)
	if n == 0 {
		return nil
	}
	// start at a point that is not beyond any side, so that no run wraps
	// around the end of the ring; without one, start where the sides change
	start, all, changed := -1, uint8(0xf), -1
	prev := code(ring[n-1])
	for i, p := range ring {
		c := code(p)
		if c == 0 {
			start = i
			break
		}
		all &= c
		if changed < 0 && c&prev == 0 {
			changed = i
		}
		prev = c
	}
	if start < 0 {
		if all != 0 {
			return nil
		}
		start = changed
		if start < 0 {
			start = 0
		}
	}

	var trimmed [][2]float64
	runFirst, runLast, runCode := -1, -1, uint8(0)
	// flush ends the current run, keeping its first and last point
	flush := func() {
		if runFirst < 0 {
			return
		}
		if trimmed == nil && runLast-runFirst > 1 {
			// first run that drops points: copy what came before it
			trimmed = make([][2]float64, 0, n)
			for k := 0; k < runFirst; k++ {
				trimmed = append(trimmed, ring[(start+k)%n])
			}
		}
		if trimmed != nil {
			trimmed = append(trimmed, ring[(start+runFirst)%n])
			if runLast != runFirst {
				trimmed = append(trimmed, ring[(start+runLast)%n])
			}
		}
		runFirst = -1
	}
	for k := 0; k < n; k++ {
		p := ring[(start+k)%n]
		c := code(p)
		if runFirst >= 0 && runCode&c != 0 {
			runCode &= c
			runLast = k
			continue
		}
		flush()
		if c == 0 {
			if trimmed != nil {
				trimmed = append(trimmed, p)
			}
			continue
		}
		runFirst, runLast, runCode = k, k, c
	}
	flush()
	if trimmed == nil {
		return ring
	}
	if len(trimmed) < 3 {
		// what is left has no inside
		return nil
	}
	return trimmed
}
