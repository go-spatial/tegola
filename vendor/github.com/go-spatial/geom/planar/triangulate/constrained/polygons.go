package constrained

// Polygons returns the area covered by the triangles of the chosen regions as
// polygons. inside is indexed by region, as numbered by Regions.
//
// Each polygon is one set of chosen triangles connected through shared edges.
// Its first ring is the outer boundary, in counter clockwise order; the rest
// are holes, in clockwise order. Rings are not closed (the first point is not
// repeated at the end). Every ring is simple: where a boundary passes through
// a point twice it is cut into separate rings there, so rings touch only at
// single points. Points in the middle of a straight run are left out.
func (tr *Triangulation) Polygons(region []int, inside []bool) [][][][2]float64 {
	in := func(t int32) bool { return t != none && inside[region[t]] }

	// components: chosen triangles connected through any shared edge
	comp := make([]int32, len(tr.tris))
	for i := range comp {
		comp[i] = none
	}
	var (
		ncomp int32
		queue []int32
	)
	for s := range tr.tris {
		if comp[s] != none || !in(int32(s)) {
			continue
		}
		comp[s] = ncomp
		queue = append(queue[:0], int32(s))
		for len(queue) > 0 {
			t := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			for i := 0; i < 3; i++ {
				if u := tr.tris[t].n[i]; in(u) && comp[u] == none {
					comp[u] = ncomp
					queue = append(queue, u)
				}
			}
		}
		ncomp++
	}
	if ncomp == 0 {
		return nil
	}

	type ring struct {
		pts  [][2]float64
		area float64
	}
	outer := make([][]ring, ncomp)
	holes := make([][]ring, ncomp)

	visited := make([]bool, 3*len(tr.tris))
	var (
		walk  []int32
		stack []int32
		pos   = map[int32]int{}
	)
	emit := func(c int32, vs []int32) {
		pts := make([][2]float64, 0, len(vs))
		for i, v := range vs {
			prev, next := vs[(i+len(vs)-1)%len(vs)], vs[(i+1)%len(vs)]
			if tr.orient(prev, v, next) == 0 {
				continue // in the middle of a straight run
			}
			pts = append(pts, tr.pts[v])
		}
		if len(pts) < 3 {
			return
		}
		a := signedArea(pts)
		switch {
		case a > 0:
			outer[c] = append(outer[c], ring{pts, a})
		case a < 0:
			holes[c] = append(holes[c], ring{pts, a})
		}
	}

	for s := range tr.tris {
		if !in(int32(s)) {
			continue
		}
		for si := 0; si < 3; si++ {
			if visited[3*s+si] || in(tr.tris[s].n[si]) {
				continue
			}
			// a boundary edge not yet walked: follow the boundary with the
			// chosen triangles on the left until it closes
			walk = walk[:0]
			t, i := int32(s), si
			for !visited[3*int(t)+i] {
				visited[3*int(t)+i] = true
				walk = append(walk, tr.tris[t].v[(i+1)%3])
				// turn about the end of the edge, through chosen triangles,
				// to the next boundary edge
				k := (i + 2) % 3
				for {
					e := (k + 2) % 3
					u := tr.tris[t].n[e]
					if !in(u) {
						i = e
						break
					}
					c := tr.tris[t].v[k]
					t = u
					k = 0
					for tr.tris[t].v[k] != c {
						k++
					}
				}
			}
			// cut the closed walk where it passes through a point twice
			stack = stack[:0]
			for v := range pos {
				delete(pos, v)
			}
			for _, v := range walk {
				if p, seen := pos[v]; seen {
					emit(comp[s], stack[p:])
					for _, r := range stack[p+1:] {
						delete(pos, r)
					}
					stack = stack[:p+1]
					continue
				}
				pos[v] = len(stack)
				stack = append(stack, v)
			}
			emit(comp[s], stack)
		}
	}

	var polygons [][][][2]float64
	for c := int32(0); c < ncomp; c++ {
		if len(outer[c]) == 0 {
			continue
		}
		// a component has one outer boundary; if rounding in the area made
		// more than one ring look like it, the largest is the boundary
		big := 0
		for i := range outer[c] {
			if outer[c][i].area > outer[c][big].area {
				big = i
			}
		}
		plyg := [][][2]float64{outer[c][big].pts}
		for _, h := range holes[c] {
			plyg = append(plyg, h.pts)
		}
		polygons = append(polygons, plyg)
		for i := range outer[c] {
			if i != big {
				polygons = append(polygons, [][][2]float64{outer[c][i].pts})
			}
		}
	}
	return polygons
}

// signedArea is positive for a counter clockwise ring. Coordinates are taken
// relative to the first point, which keeps the precision of large values.
func signedArea(r [][2]float64) float64 {
	o := r[0]
	a := 0.0
	for i := range r {
		j := (i + 1) % len(r)
		a += (r[i][0]-o[0])*(r[j][1]-o[1]) - (r[j][0]-o[0])*(r[i][1]-o[1])
	}
	return a / 2
}
