package constrained

import (
	"math"
	"math/big"
)

// The predicates are exact. Each is first evaluated in float64 with a
// forward error bound (the stage A bounds of Shewchuk, "Adaptive Precision
// Floating-Point Arithmetic and Fast Robust Geometric Predicates", 1997).
// When the result is smaller than the bound the sign is not trustworthy and
// the determinant is evaluated again exactly: in int64 when the coordinates
// are whole numbers of moderate size (tile coordinates are, and on a grid
// collinear and cocircular points are common, so this is the usual case
// there), and otherwise in big integers after scaling every coordinate by the
// same power of two, which is exact for every finite float64 input.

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
	if v, ok := wholes(1<<30, a[0], a[1], b[0], b[1], c[0], c[1]); ok {
		// differences below 2^31, products below 2^62
		l := (v[0] - v[4]) * (v[3] - v[5])
		r := (v[1] - v[5]) * (v[2] - v[4])
		switch {
		case l > r:
			return 1
		case l < r:
			return -1
		}
		return 0
	}
	v := scaled(a[0], a[1], b[0], b[1], c[0], c[1])
	l := intMul(intSub(&v[0], &v[4]), intSub(&v[3], &v[5]))
	r := intMul(intSub(&v[1], &v[5]), intSub(&v[2], &v[4]))
	return l.Cmp(r)
}

func inCircleExact(a, b, c, d [2]float64) int {
	if v, ok := wholes(1<<13, a[0], a[1], b[0], b[1], c[0], c[1], d[0], d[1]); ok {
		// differences below 2^14, lifts and cross products below 2^29,
		// their products below 2^58 and the sum of three below 2^60
		adx, ady := v[0]-v[6], v[1]-v[7]
		bdx, bdy := v[2]-v[6], v[3]-v[7]
		cdx, cdy := v[4]-v[6], v[5]-v[7]
		det := (adx*adx+ady*ady)*(bdx*cdy-cdx*bdy) +
			(bdx*bdx+bdy*bdy)*(cdx*ady-adx*cdy) +
			(cdx*cdx+cdy*cdy)*(adx*bdy-bdx*ady)
		switch {
		case det > 0:
			return 1
		case det < 0:
			return -1
		}
		return 0
	}
	v := scaled(a[0], a[1], b[0], b[1], c[0], c[1], d[0], d[1])
	adx, ady := intSub(&v[0], &v[6]), intSub(&v[1], &v[7])
	bdx, bdy := intSub(&v[2], &v[6]), intSub(&v[3], &v[7])
	cdx, cdy := intSub(&v[4], &v[6]), intSub(&v[5], &v[7])

	lift := func(x, y *big.Int) *big.Int { return new(big.Int).Add(intMul(x, x), intMul(y, y)) }
	cross := func(x1, y1, x2, y2 *big.Int) *big.Int { return new(big.Int).Sub(intMul(x1, y2), intMul(x2, y1)) }

	det := intMul(lift(adx, ady), cross(bdx, bdy, cdx, cdy))
	det.Add(det, intMul(lift(bdx, bdy), cross(cdx, cdy, adx, ady)))
	det.Add(det, intMul(lift(cdx, cdy), cross(adx, ady, bdx, bdy)))
	return det.Sign()
}

// wholes returns the values as int64 if every one of them is a whole number
// with a magnitude below limit.
func wholes(limit float64, vals ...float64) (v [8]int64, ok bool) {
	for i, f := range vals {
		if f != math.Trunc(f) || f >= limit || f <= -limit {
			return v, false
		}
		v[i] = int64(f)
	}
	return v, true
}

// scaled returns the values multiplied by one power of two that makes all of
// them whole numbers. Signs of determinants of the results are the signs of
// the determinants of the values.
func scaled(vals ...float64) (v [8]big.Int) {
	var mant [8]int64
	var exp [8]int
	minExp, any := 0, false
	for i, f := range vals {
		if f == 0 {
			continue
		}
		frac, e := math.Frexp(f)
		// frac * 2^53 is a whole number for every finite float64
		mant[i], exp[i] = int64(frac*(1<<53)), e-53
		if !any || exp[i] < minExp {
			minExp, any = exp[i], true
		}
	}
	for i := range vals {
		if mant[i] == 0 {
			continue
		}
		v[i].SetInt64(mant[i])
		v[i].Lsh(&v[i], uint(exp[i]-minExp))
	}
	return v
}

func intSub(a, b *big.Int) *big.Int { return new(big.Int).Sub(a, b) }

func intMul(a, b *big.Int) *big.Int { return new(big.Int).Mul(a, b) }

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
