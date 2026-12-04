// Package constrained builds constrained Delaunay triangulations.
//
// Points are inserted one at a time into a triangulation of a rectangular
// frame (Lawson's incremental algorithm), and each constraint is then forced
// in by flipping the edges it crosses (Sloan, "A fast algorithm for generating
// constrained Delaunay triangulations", 1993). Every decision is made with the
// exact predicates in this package, so the result does not depend on
// tolerances and input coordinates are never rounded or moved.
//
// Constraints may share end points, pass through other points, overlap each
// other and cross each other. A constraint through a point is split at that
// point. Where two constraints cross, the crossing point (rounded to the
// nearest float64) is added to the triangulation and both are split there.
package constrained

import (
	"context"
	"errors"
	"math"
	"sort"
)

// ErrNotFinite is returned when a coordinate is NaN or infinite.
var ErrNotFinite = errors.New("constrained: coordinate is not finite")

// internal is a broken invariant; it is a bug in this package.
type internal string

func (e internal) Error() string { return "constrained: internal error: " + string(e) }

const (
	none        = int32(-1)
	frameVertex = 4 // the first four vertices are the frame corners
)

// tri is a triangle. Vertices are in counter clockwise order. Edge i is the
// edge opposite vertex i, n[i] the triangle across it (none on the frame) and
// c[i] whether it is a constraint.
type tri struct {
	v [3]int32
	n [3]int32
	c [3]bool
}

// Triangulation is a constrained Delaunay triangulation of a set of points.
type Triangulation struct {
	pts   [][2]float64
	tris  []tri
	vtri  []int32 // a triangle that uses the vertex
	index map[[2]float64]int32
	last  int32  // where the last point location ended
	rnd   uint32 // walk tie breaker
	stack []edgeRef
	// allEdges makes legalize recheck all four edges around a flip
	allEdges bool
	// snap is how close a crossing of two constraints has to be to an end of
	// one of them to use that end; see splitCrossing
	snap float64
}

type edgeRef struct {
	t int32
	i int
}

// New triangulates the points and then inserts the constraints.
func New(ctx context.Context, points [][2]float64, constraints [][2][2]float64) (*Triangulation, error) {
	all := make([][2]float64, 0, len(points)+2*len(constraints))
	all = append(all, points...)
	for _, c := range constraints {
		all = append(all, c[0], c[1])
	}
	for _, p := range all {
		if math.IsNaN(p[0]) || math.IsNaN(p[1]) || math.IsInf(p[0], 0) || math.IsInf(p[1], 0) {
			return nil, ErrNotFinite
		}
	}
	tr := &Triangulation{index: make(map[[2]float64]int32, len(all)), rnd: 1}
	if len(all) == 0 {
		return tr, nil
	}
	minX, minY, maxX, maxY := all[0][0], all[0][1], all[0][0], all[0][1]
	for _, p := range all[1:] {
		minX, maxX = math.Min(minX, p[0]), math.Max(maxX, p[0])
		minY, maxY = math.Min(minY, p[1]), math.Max(maxY, p[1])
	}
	tr.initFrame(minX, minY, maxX, maxY)

	// insert along a Hilbert curve so each point is near the one before it
	order := hilbertOrder(all, minX, minY, maxX, maxY)
	for i, k := range order {
		if i&0x3ff == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if _, err := tr.insert(all[k]); err != nil {
			return nil, err
		}
	}
	for i, c := range constraints {
		if i&0xff == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := tr.constrain(ctx, tr.index[norm(c[0])], tr.index[norm(c[1])]); err != nil {
			return nil, err
		}
	}
	return tr, nil
}

// norm folds negative zero into zero so the two are one vertex.
func norm(p [2]float64) [2]float64 { return [2]float64{p[0] + 0, p[1] + 0} }

func (tr *Triangulation) initFrame(minX, minY, maxX, maxY float64) {
	m := math.Max(maxX-minX, maxY-minY)
	if m == 0 {
		m = math.Max(1, math.Max(math.Abs(minX), math.Abs(minY))*1e-6)
	}
	x0, y0, x1, y1 := minX-m, minY-m, maxX+m, maxY+m
	// 2^-40 of the largest coordinate: about 10 microns in web mercator
	tr.snap = math.Max(math.Max(math.Abs(x0), math.Abs(x1)), math.Max(math.Abs(y0), math.Abs(y1))) / (1 << 40)
	tr.pts = append(tr.pts, [2]float64{x0, y0}, [2]float64{x1, y0}, [2]float64{x1, y1}, [2]float64{x0, y1})
	tr.vtri = append(tr.vtri, 0, 0, 0, 1)
	tr.tris = append(tr.tris,
		tri{v: [3]int32{0, 1, 2}, n: [3]int32{none, 1, none}},
		tri{v: [3]int32{0, 2, 3}, n: [3]int32{none, none, 0}},
	)
}

func hilbertOrder(pts [][2]float64, minX, minY, maxX, maxY float64) []int {
	const side = 1 << 16
	sx, sy := 0.0, 0.0
	if maxX > minX {
		sx = (side - 1) / (maxX - minX)
	}
	if maxY > minY {
		sy = (side - 1) / (maxY - minY)
	}
	keys := make([]uint64, len(pts))
	order := make([]int, len(pts))
	for i, p := range pts {
		order[i] = i
		x, y := uint32((p[0]-minX)*sx), uint32((p[1]-minY)*sy)
		var d uint64
		for s := uint32(side / 2); s > 0; s /= 2 {
			var rx, ry uint32
			if x&s != 0 {
				rx = 1
			}
			if y&s != 0 {
				ry = 1
			}
			d += uint64(s) * uint64(s) * uint64((3*rx)^ry)
			if ry == 0 {
				if rx == 1 {
					x, y = side-1-x, side-1-y
				}
				x, y = y, x
			}
		}
		keys[i] = d
	}
	sort.Slice(order, func(a, b int) bool { return keys[order[a]] < keys[order[b]] })
	return order
}

func (tr *Triangulation) orient(a, b, c int32) int {
	return Orient(tr.pts[a], tr.pts[b], tr.pts[c])
}

// set writes triangle t and points its vertices at it.
func (tr *Triangulation) set(t int32, v0, v1, v2, n0, n1, n2 int32, c0, c1, c2 bool) {
	tr.tris[t] = tri{v: [3]int32{v0, v1, v2}, n: [3]int32{n0, n1, n2}, c: [3]bool{c0, c1, c2}}
	tr.vtri[v0], tr.vtri[v1], tr.vtri[v2] = t, t, t
}

// relink makes triangle n, which had from as a neighbour, point at to.
func (tr *Triangulation) relink(n, from, to int32) {
	if n == none {
		return
	}
	for i := 0; i < 3; i++ {
		if tr.tris[n].n[i] == from {
			tr.tris[n].n[i] = to
			return
		}
	}
}

func (tr *Triangulation) newTri() int32 {
	tr.tris = append(tr.tris, tri{})
	return int32(len(tr.tris) - 1)
}

// locate walks to the triangle that holds p. on is the number of edges p lies
// exactly on (0 inside, 1 on an edge, 2 at a vertex) and edge one such edge.
func (tr *Triangulation) locate(p [2]float64) (t int32, on int, edge int, err error) {
	t = tr.last
	for steps := 0; steps <= 4*len(tr.tris)+16; steps++ {
		tt := &tr.tris[t]
		// start at a varying edge: a fixed order can cycle where the
		// triangulation is not Delaunay (next to constraints)
		tr.rnd = tr.rnd*1664525 + 1013904223
		start := int(tr.rnd>>16) % 3
		moved := false
		on, edge = 0, 0
		for k := 0; k < 3; k++ {
			i := (start + k) % 3
			o := Orient(tr.pts[tt.v[(i+1)%3]], tr.pts[tt.v[(i+2)%3]], p)
			if o < 0 {
				if tt.n[i] == none {
					return 0, 0, 0, internal("point is outside the frame") // outside the frame
				}
				t = tt.n[i]
				moved = true
				break
			}
			if o == 0 {
				on++
				edge = i
			}
		}
		if !moved {
			tr.last = t
			return t, on, edge, nil
		}
	}
	return 0, 0, 0, internal("point location did not end")
}

// insert adds a point and returns its vertex. A point that is already a
// vertex is not added again.
func (tr *Triangulation) insert(p [2]float64) (int32, error) {
	p = norm(p)
	if v, ok := tr.index[p]; ok {
		return v, nil
	}
	t, on, edge, err := tr.locate(p)
	if err != nil {
		return 0, err
	}
	if on >= 2 {
		// on two edges of a triangle and not equal to a vertex cannot happen
		return 0, internal("point is on two edges of a triangle")
	}
	v := int32(len(tr.pts))
	tr.pts = append(tr.pts, p)
	tr.vtri = append(tr.vtri, t)
	tr.index[p] = v
	if on == 0 {
		tr.splitTriangle(t, v)
	} else {
		tr.splitEdge(t, edge, v)
	}
	tr.legalize()
	return v, nil
}

func (tr *Triangulation) splitTriangle(t, p int32) {
	o := tr.tris[t]
	a, b := tr.newTri(), tr.newTri()
	tr.set(t, p, o.v[1], o.v[2], o.n[0], a, b, o.c[0], false, false)
	tr.set(a, p, o.v[2], o.v[0], o.n[1], b, t, o.c[1], false, false)
	tr.set(b, p, o.v[0], o.v[1], o.n[2], t, a, o.c[2], false, false)
	tr.relink(o.n[1], t, a)
	tr.relink(o.n[2], t, b)
	tr.stack = append(tr.stack, edgeRef{t, 0}, edgeRef{a, 0}, edgeRef{b, 0})
}

// splitEdge splits edge i of triangle t, and the triangle across it, at p.
func (tr *Triangulation) splitEdge(t int32, i int, p int32) {
	o := tr.tris[t]
	j, k := (i+1)%3, (i+2)%3
	a, b, c := o.v[i], o.v[j], o.v[k]
	con := o.c[i]
	u := o.n[i]
	if u == none {
		// frame edge; points are strictly inside the frame so this is not reached
		t2 := tr.newTri()
		tr.set(t, a, b, p, none, t2, o.n[k], con, false, o.c[k])
		tr.set(t2, a, p, c, none, o.n[j], t, con, o.c[j], false)
		tr.relink(o.n[j], t, t2)
		tr.stack = append(tr.stack, edgeRef{t, 2}, edgeRef{t2, 1})
		return
	}
	ou := tr.tris[u]
	ui := 0
	for ou.n[ui] != t {
		ui++
	}
	uj, uk := (ui+1)%3, (ui+2)%3 // ou.v[uj] is c, ou.v[uk] is b
	d := ou.v[ui]
	t2, u2 := tr.newTri(), tr.newTri()
	tr.set(t, a, b, p, u, t2, o.n[k], con, false, o.c[k])
	tr.set(t2, a, p, c, u2, o.n[j], t, con, o.c[j], false)
	tr.set(u, d, p, b, t, ou.n[uj], u2, con, ou.c[uj], false)
	tr.set(u2, d, c, p, t2, u, ou.n[uk], con, false, ou.c[uk])
	tr.relink(o.n[j], t, t2)
	tr.relink(ou.n[uk], u, u2)
	tr.stack = append(tr.stack, edgeRef{t, 2}, edgeRef{t2, 1}, edgeRef{u, 1}, edgeRef{u2, 2})
}

// flip replaces edge i of triangle t with the other diagonal of the
// quadrilateral it shares with its neighbour. Afterwards t and the neighbour
// each have the vertex that was t's vertex i at index 0, and the new diagonal
// is edge 1 of t and edge 2 of the neighbour.
func (tr *Triangulation) flip(t int32, i int) (u int32) {
	o := tr.tris[t]
	j, k := (i+1)%3, (i+2)%3
	p, b, c := o.v[i], o.v[j], o.v[k]
	u = o.n[i]
	ou := tr.tris[u]
	ui := 0
	for ou.n[ui] != t {
		ui++
	}
	uj, uk := (ui+1)%3, (ui+2)%3 // ou.v[uj] is c, ou.v[uk] is b
	d := ou.v[ui]
	tr.set(t, p, b, d, ou.n[uj], u, o.n[k], ou.c[uj], false, o.c[k])
	tr.set(u, p, d, c, ou.n[uk], o.n[j], t, ou.c[uk], o.c[j], false)
	tr.relink(ou.n[uj], u, t)
	tr.relink(o.n[j], t, u)
	return u
}

// legalize flips the edges on the stack, and those the flips expose, until
// each is locally Delaunay. Constraints are never flipped.
func (tr *Triangulation) legalize() {
	for len(tr.stack) > 0 {
		e := tr.stack[len(tr.stack)-1]
		tr.stack = tr.stack[:len(tr.stack)-1]
		tt := &tr.tris[e.t]
		u := tt.n[e.i]
		if u == none || tt.c[e.i] {
			continue
		}
		ou := &tr.tris[u]
		ui := 0
		for ou.n[ui] != e.t {
			ui++
		}
		if InCircle(tr.pts[tt.v[0]], tr.pts[tt.v[1]], tr.pts[tt.v[2]], tr.pts[ou.v[ui]]) <= 0 {
			continue
		}
		u = tr.flip(e.t, e.i)
		tr.stack = append(tr.stack, edgeRef{e.t, 0}, edgeRef{u, 0})
		if tr.allEdges {
			tr.stack = append(tr.stack, edgeRef{e.t, 2}, edgeRef{u, 1})
		}
	}
}

// findEdge returns the triangle that has a at index i and b next
// (counter clockwise) after it, so the edge a to b is edge (i+2)%3.
func (tr *Triangulation) findEdge(a, b int32) (t int32, i int, ok bool) {
	start := tr.vtri[a]
	t = start
	for n := 0; n <= len(tr.tris); n++ {
		tt := &tr.tris[t]
		i = 0
		for tt.v[i] != a {
			i++
		}
		if tt.v[(i+1)%3] == b {
			return t, i, true
		}
		// rotate counter clockwise about a: cross the edge a to v[i+2]
		t = tt.n[(i+1)%3]
		if t == none || t == start {
			break
		}
	}
	if t != none {
		return 0, 0, false
	}
	// reached the frame: rotate the other way from the start
	t = start
	for n := 0; n <= len(tr.tris); n++ {
		tt := &tr.tris[t]
		i = 0
		for tt.v[i] != a {
			i++
		}
		if tt.v[(i+1)%3] == b {
			return t, i, true
		}
		t = tt.n[(i+2)%3]
		if t == none {
			break
		}
	}
	return 0, 0, false
}

// mark sets the constraint flag of the edge a to b, which must exist.
func (tr *Triangulation) mark(a, b int32, v bool) bool {
	t, i, ok := tr.findEdge(a, b)
	if !ok {
		return false
	}
	e := (i + 2) % 3
	tr.tris[t].c[e] = v
	if u := tr.tris[t].n[e]; u != none {
		for k := 0; k < 3; k++ {
			if tr.tris[u].n[k] == t {
				tr.tris[u].c[k] = v
			}
		}
	}
	return true
}

type vpair struct{ a, b int32 }

// constrain forces the segment between two vertices into the triangulation.
func (tr *Triangulation) constrain(ctx context.Context, a, b int32) error {
	work := []vpair{{a, b}}
	// every pass either finishes a piece or splits one at a vertex; the budget
	// only stops a bug from looping
	budget := 64*len(tr.pts) + 1024
	for len(work) > 0 {
		if budget--; budget < 0 {
			return internal("constraint did not finish")
		}
		if budget&0xff == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		w := work[len(work)-1]
		work = work[:len(work)-1]
		if w.a == w.b {
			continue
		}
		more, err := tr.constrainPiece(w.a, w.b)
		if err != nil {
			return err
		}
		work = append(work, more...)
	}
	return nil
}

// constrainPiece inserts the constraint a to b, or as much of it as reaches
// the first vertex or constraint in its way, and returns the pieces left.
func (tr *Triangulation) constrainPiece(a, b int32) (rest []vpair, err error) {
	pa, pb := tr.pts[a], tr.pts[b]

	// find the triangle at a that the segment leaves through
	var (
		t     int32
		l, r  int32 // the edge it crosses: l on its left, r on its right
		found bool
	)
	start := tr.vtri[a]
	t = start
	for n := 0; n <= len(tr.tris); n++ {
		tt := &tr.tris[t]
		i := 0
		for tt.v[i] != a {
			i++
		}
		vr, vl := tt.v[(i+1)%3], tt.v[(i+2)%3]
		if vr == b || vl == b {
			tr.mark(a, b, true)
			return nil, nil
		}
		or, ol := Orient(pa, pb, tr.pts[vr]), Orient(pa, pb, tr.pts[vl])
		if or == 0 && ahead(pa, pb, tr.pts[vr]) {
			tr.mark(a, vr, true)
			return []vpair{{vr, b}}, nil
		}
		if ol == 0 && ahead(pa, pb, tr.pts[vl]) {
			tr.mark(a, vl, true)
			return []vpair{{vl, b}}, nil
		}
		if or < 0 && ol > 0 {
			l, r, found = vl, vr, true
			break
		}
		t = tt.n[(i+1)%3]
		if t == none || t == start {
			break
		}
	}
	if !found {
		return nil, internal("no triangle at the start of the constraint")
	}

	// walk to b collecting the edges crossed
	var crossed []vpair
	for {
		tt := &tr.tris[t]
		e := 0
		for tt.v[e] == l || tt.v[e] == r {
			e++
		}
		if tt.c[e] {
			return tr.splitCrossing(a, b, l, r)
		}
		crossed = append(crossed, vpair{l, r})
		u := tt.n[e]
		if u == none {
			return nil, internal("constraint left the triangulation")
		}
		ou := &tr.tris[u]
		ui := 0
		for ou.n[ui] != t {
			ui++
		}
		d := ou.v[ui]
		if d == b {
			break
		}
		o := Orient(pa, pb, tr.pts[d])
		if o == 0 {
			// d is on the segment: stop here, the rest starts at d
			rest = append(rest, vpair{d, b})
			b, pb = d, tr.pts[d]
			break
		}
		if o > 0 {
			l = d
		} else {
			r = d
		}
		t = u
	}

	// flip the crossed edges away
	var created []vpair
	for guard := 0; len(crossed) > 0; guard++ {
		if guard > 16*len(tr.tris)+64 {
			return nil, internal("crossed edges did not flip away")
		}
		e := crossed[0]
		crossed = crossed[1:]
		t, i, ok := tr.findEdge(e.a, e.b)
		if !ok {
			return nil, internal("crossed edge is missing")
		}
		ei := (i + 2) % 3
		tt := &tr.tris[t]
		u := tt.n[ei]
		ou := &tr.tris[u]
		ui := 0
		for ou.n[ui] != t {
			ui++
		}
		p, d := tt.v[ei], ou.v[ui]
		// the diagonal can only be flipped if the quadrilateral is strictly convex
		if tr.orient(p, d, e.a)*tr.orient(p, d, e.b) >= 0 {
			crossed = append(crossed, e)
			continue
		}
		tr.flip(t, ei)
		if p != a && p != b && d != a && d != b && Orient(pa, pb, tr.pts[p])*Orient(pa, pb, tr.pts[d]) < 0 {
			crossed = append(crossed, vpair{p, d})
		} else {
			created = append(created, vpair{p, d})
		}
	}
	if !tr.mark(a, b, true) {
		return nil, internal("constraint edge is missing after the flips")
	}

	// the new edges, other than the constraint, may not be Delaunay
	// (after a point insertion only the edges facing the point can be wrong;
	// here all four edges around a flip have to be looked at again)
	tr.allEdges = true
	for _, e := range created {
		if t, i, ok := tr.findEdge(e.a, e.b); ok {
			tr.stack = append(tr.stack, edgeRef{t, (i + 2) % 3})
			tr.legalize()
		}
	}
	tr.allEdges = false
	return rest, nil
}

// ahead reports whether p, which is on the line a to b, is on b's side of a.
func ahead(a, b, p [2]float64) bool {
	if a[0] != b[0] {
		return (p[0] > a[0]) == (b[0] > a[0]) && p[0] != a[0]
	}
	return (p[1] > a[1]) == (b[1] > a[1]) && p[1] != a[1]
}

// splitCrossing handles the constraint a to b running into the constraint
// splitCrossing handles the constraint a to b running into the constraint
// l to r: both are split at the point where they cross.
//
// The crossing point has to be rounded to a float64, so the pieces are not
// exactly on the original segments and can cross their neighbours again a few
// ulps away. To keep that from cascading, a crossing within tr.snap of an end
// of either constraint uses that end instead of a new point.
func (tr *Triangulation) splitCrossing(a, b, l, r int32) ([]vpair, error) {
	x, ok := intersection(tr.pts[a], tr.pts[b], tr.pts[l], tr.pts[r])
	if !ok {
		return nil, internal("crossing constraints are parallel")
	}
	x = norm(x)
	m, exists := tr.index[x]
	if !exists {
		for _, v := range [4]int32{a, b, l, r} {
			p := tr.pts[v]
			if math.Abs(p[0]-x[0]) <= tr.snap && math.Abs(p[1]-x[1]) <= tr.snap {
				m, exists = v, true
				break
			}
		}
	}
	switch {
	case !exists:
		tr.release(l, r)
		var err error
		if m, err = tr.insert(x); err != nil {
			return nil, err
		}
	case m == a || m == b:
		// l to r passes an end of this constraint: bend it through that end
		tr.release(l, r)
		return []vpair{{a, b}, {l, m}, {m, r}}, nil
	case m == l || m == r:
		// this constraint passes an end of l to r: bend it through that end
		return []vpair{{a, m}, {m, b}}, nil
	default:
		tr.release(l, r)
	}
	return []vpair{{l, m}, {m, r}, {a, m}, {m, b}}, nil
}

// release removes the constraint flag from the edge a to b and restores the
// Delaunay property around it.
func (tr *Triangulation) release(a, b int32) {
	tr.mark(a, b, false)
	if t, i, ok := tr.findEdge(a, b); ok {
		tr.allEdges = true
		tr.stack = append(tr.stack, edgeRef{t, (i + 2) % 3})
		tr.legalize()
		tr.allEdges = false
	}
}

// Triangle is a triangle of the result. Points are in counter clockwise
// order. Constrained[i] reports whether the edge from Points[i] to
// Points[(i+1)%3] is a constraint or part of one.
type Triangle struct {
	Points      [3][2]float64
	Constrained [3]bool
}

// Triangles returns the triangles. The triangulation is built inside a
// rectangular frame larger than the extent of the points; triangles that
// touch a frame corner are left out unless includeFrame is set.
func (tr *Triangulation) Triangles(includeFrame bool) []Triangle {
	out := make([]Triangle, 0, len(tr.tris))
	for i := range tr.tris {
		t := &tr.tris[i]
		if !includeFrame && (t.v[0] < frameVertex || t.v[1] < frameVertex || t.v[2] < frameVertex) {
			continue
		}
		out = append(out, Triangle{
			Points:      [3][2]float64{tr.pts[t.v[0]], tr.pts[t.v[1]], tr.pts[t.v[2]]},
			Constrained: [3]bool{t.c[2], t.c[0], t.c[1]},
		})
	}
	return out
}

// Regions returns every triangle, frame included, with the region it is in.
// A region is a set of triangles connected through edges that are not
// constraints, so a closed loop of constraints separates what is inside it
// from what is outside. Region 0 is the region that reaches the frame; no
// closed loop of constraints goes around it. count is the number of regions.
func (tr *Triangulation) Regions() (triangles []Triangle, region []int, count int) {
	triangles = tr.Triangles(true)
	region = make([]int, len(tr.tris))
	for i := range region {
		region[i] = -1
	}
	var queue []int32
	fill := func(start int32, id int) {
		region[start] = id
		queue = append(queue[:0], start)
		for len(queue) > 0 {
			t := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			for i := 0; i < 3; i++ {
				if u := tr.tris[t].n[i]; u != none && !tr.tris[t].c[i] && region[u] < 0 {
					region[u] = id
					queue = append(queue, u)
				}
			}
		}
	}
	if len(tr.tris) == 0 {
		return triangles, region, 0
	}
	// start from a triangle at frame corner 0
	fill(tr.vtri[0], 0)
	count = 1
	for t := range tr.tris {
		if region[t] < 0 {
			fill(int32(t), count)
			count++
		}
	}
	return triangles, region, count
}
