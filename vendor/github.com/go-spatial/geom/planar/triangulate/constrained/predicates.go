package constrained

import (
	"math"
	"math/big"
)

// The predicates are exact. Each is first evaluated in float64 with a
// forward error bound (the stage A bounds of Shewchuk, "Adaptive Precision
// Floating-Point Arithmetic and Fast Robust Geometric Predicates", 1997).
// When the result is smaller than the bound the sign is not trustworthy and
// the determinant is evaluated again with rational arithmetic, which is exact
// for every finite float64 input.

const (
	epsilon         = 1.0 / (1 << 53)
	orientErrBound  = (3.0 + 16.0*epsilon) * epsilon
	inCircleErrBond = (10.0 + 96.0*epsilon) * epsilon
)

// Orient returns a positive value if a, b, c are in counter clockwise order
// (c is to the left of the directed line a to b), a negative value if they are
// in clockwise order, and zero if they are exactly collinear.
func Orient(a, b, c [2]float64) int {
	detLeft := (a[0] - c[0]) * (b[1] - c[1])
	detRight := (a[1] - c[1]) * (b[0] - c[0])
	det := detLeft - detRight

	var detSum float64
	switch {
	case detLeft > 0:
		if detRight <= 0 {
			return sign(det)
		}
		detSum = detLeft + detRight
	case detLeft < 0:
		if detRight >= 0 {
			return sign(det)
		}
		detSum = -detLeft - detRight
	default:
		return sign(det)
	}
	if bound := orientErrBound * detSum; det >= bound || -det >= bound {
		return sign(det)
	}
	return orientExact(a, b, c)
}

// InCircle returns a positive value if d is strictly inside the circle through
// a, b, c, a negative value if it is strictly outside, and zero if the four
// points are exactly cocircular. a, b, c must be in counter clockwise order.
func InCircle(a, b, c, d [2]float64) int {
	adx, ady := a[0]-d[0], a[1]-d[1]
	bdx, bdy := b[0]-d[0], b[1]-d[1]
	cdx, cdy := c[0]-d[0], c[1]-d[1]

	bdxcdy, cdxbdy := bdx*cdy, cdx*bdy
	alift := adx*adx + ady*ady

	cdxady, adxcdy := cdx*ady, adx*cdy
	blift := bdx*bdx + bdy*bdy

	adxbdy, bdxady := adx*bdy, bdx*ady
	clift := cdx*cdx + cdy*cdy

	det := alift*(bdxcdy-cdxbdy) + blift*(cdxady-adxcdy) + clift*(adxbdy-bdxady)

	permanent := (math.Abs(bdxcdy)+math.Abs(cdxbdy))*alift +
		(math.Abs(cdxady)+math.Abs(adxcdy))*blift +
		(math.Abs(adxbdy)+math.Abs(bdxady))*clift
	if bound := inCircleErrBond * permanent; det > bound || -det > bound {
		return sign(det)
	}
	return inCircleExact(a, b, c, d)
}

func sign(v float64) int {
	switch {
	case v > 0:
		return 1
	case v < 0:
		return -1
	}
	return 0
}

func rat(v float64) *big.Rat { return new(big.Rat).SetFloat64(v) }

func ratSub(a, b float64) *big.Rat { return new(big.Rat).Sub(rat(a), rat(b)) }

func ratMul(a, b *big.Rat) *big.Rat { return new(big.Rat).Mul(a, b) }

func orientExact(a, b, c [2]float64) int {
	l := ratMul(ratSub(a[0], c[0]), ratSub(b[1], c[1]))
	r := ratMul(ratSub(a[1], c[1]), ratSub(b[0], c[0]))
	return l.Cmp(r)
}

func inCircleExact(a, b, c, d [2]float64) int {
	adx, ady := ratSub(a[0], d[0]), ratSub(a[1], d[1])
	bdx, bdy := ratSub(b[0], d[0]), ratSub(b[1], d[1])
	cdx, cdy := ratSub(c[0], d[0]), ratSub(c[1], d[1])

	lift := func(x, y *big.Rat) *big.Rat { return new(big.Rat).Add(ratMul(x, x), ratMul(y, y)) }
	cross := func(x1, y1, x2, y2 *big.Rat) *big.Rat { return new(big.Rat).Sub(ratMul(x1, y2), ratMul(x2, y1)) }

	det := ratMul(lift(adx, ady), cross(bdx, bdy, cdx, cdy))
	det.Add(det, ratMul(lift(bdx, bdy), cross(cdx, cdy, adx, ady)))
	det.Add(det, ratMul(lift(cdx, cdy), cross(adx, ady, bdx, bdy)))
	return det.Sign()
}

// intersection returns the point where the lines through a1, a2 and b1, b2
// meet, computed exactly and then rounded to the nearest float64. ok is false
// when the lines are parallel.
func intersection(a1, a2, b1, b2 [2]float64) (pt [2]float64, ok bool) {
	dax, day := ratSub(a2[0], a1[0]), ratSub(a2[1], a1[1])
	dbx, dby := ratSub(b2[0], b1[0]), ratSub(b2[1], b1[1])
	den := new(big.Rat).Sub(ratMul(dax, dby), ratMul(day, dbx))
	if den.Sign() == 0 {
		return pt, false
	}
	// t = cross(b1-a1, db) / cross(da, db)
	wx, wy := ratSub(b1[0], a1[0]), ratSub(b1[1], a1[1])
	t := new(big.Rat).Sub(ratMul(wx, dby), ratMul(wy, dbx))
	t.Quo(t, den)
	x := new(big.Rat).Add(rat(a1[0]), ratMul(t, dax))
	y := new(big.Rat).Add(rat(a1[1]), ratMul(t, day))
	pt[0], _ = x.Float64()
	pt[1], _ = y.Float64()
	return pt, true
}
