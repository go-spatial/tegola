// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package operations

import (
	"math"

	"github.com/go-spatial/proj/core"
	"github.com/go-spatial/proj/merror"
)

func init() {
	core.RegisterConvertLPToXY("labrd",
		"Laborde",
		"\n\tCyl, Sph\n\tSpecial for Madagascar\n\tlat_0=",
		NewLabrd,
	)
}

// Labrd implements core.IAlgorithm for the Laborde oblique Mercator
// (Madagascar).
type Labrd struct {
	core.Operation
	kRg, p0s, A, C, Ca, Cb, Cc, Cd float64
}

// NewLabrd returns a new Labrd
func NewLabrd(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	P := system
	PE := P.Ellipsoid
	if P.Phi0 == 0 {
		return nil, merror.New(merror.InvalidArg+": %s", "lat_0 should be different from 0")
	}
	op := &Labrd{}
	op.System = system
	az, _ := getAngle(P.ProjString, "azi")
	sinp := math.Sin(P.Phi0)
	t := 1. - PE.Es*sinp*sinp
	N := 1. / math.Sqrt(t)
	R := PE.OneEs * N / t
	op.kRg = P.K0 * math.Sqrt(N*R)
	op.p0s = math.Atan(math.Sqrt(R/N) * math.Tan(P.Phi0))
	op.A = sinp / math.Sin(op.p0s)
	t = PE.E * sinp
	op.C = .5*PE.E*op.A*math.Log((1.+t)/(1.-t)) -
		op.A*math.Log(math.Tan(math.Pi/4+.5*P.Phi0)) +
		math.Log(math.Tan(math.Pi/4+.5*op.p0s))
	t = az + az
	op.Cb = 1. / (12. * op.kRg * op.kRg)
	op.Ca = (1. - math.Cos(t)) * op.Cb
	op.Cb *= math.Sin(t)
	op.Cc = 3. * (op.Ca*op.Ca - op.Cb*op.Cb)
	op.Cd = 6. * op.Ca * op.Cb
	return op, nil
}

// Fwd goes forward
func (op *Labrd) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	e := op.System.Ellipsoid.E
	var xy core.CoordXY
	V1 := op.A * math.Log(math.Tan(math.Pi/4+.5*lp.Phi))
	t := e * math.Sin(lp.Phi)
	V2 := .5 * e * op.A * math.Log((1.+t)/(1.-t))
	ps := 2. * (math.Atan(math.Exp(V1-V2+op.C)) - math.Pi/4)
	I1 := ps - op.p0s
	sinps, cosps := math.Sincos(ps)
	cosps2 := cosps * cosps
	sinps2 := sinps * sinps
	I4 := op.A * cosps
	I2 := .5 * op.A * I4 * sinps
	I3 := I2 * op.A * op.A * (5.*cosps2 - sinps2) / 12.
	I6 := I4 * op.A * op.A
	I5 := I6 * (cosps2 - sinps2) / 6.
	I6 *= op.A * op.A * (5.*cosps2*cosps2 + sinps2*(sinps2-18.*cosps2)) / 120.
	t = lp.Lam * lp.Lam
	xy.X = op.kRg * lp.Lam * (I4 + t*(I5+t*I6))
	xy.Y = op.kRg * (I1 + t*(I2+t*I3))
	x2 := xy.X * xy.X
	y2 := xy.Y * xy.Y
	V1 = 3.*xy.X*y2 - xy.X*x2
	V2 = xy.Y*y2 - 3.*x2*xy.Y
	xy.X += op.Ca*V1 + op.Cb*V2
	xy.Y += op.Ca*V2 - op.Cb*V1
	return xy, nil
}

// Inv goes backward
func (op *Labrd) Inv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	e := P.Ellipsoid.E
	var lp core.CoordLP
	x2 := xy.X * xy.X
	y2 := xy.Y * xy.Y
	V1 := 3.*xy.X*y2 - xy.X*x2
	V2 := xy.Y*y2 - 3.*x2*xy.Y
	V3 := xy.X * (5.*y2*y2 + x2*(-10.*y2+x2))
	V4 := xy.Y * (5.*x2*x2 + y2*(-10.*x2+y2))
	xy.X += -op.Ca*V1 - op.Cb*V2 + op.Cc*V3 + op.Cd*V4
	xy.Y += op.Cb*V1 - op.Ca*V2 - op.Cd*V3 + op.Cc*V4
	ps := op.p0s + xy.Y/op.kRg
	pe := ps + P.Phi0 - op.p0s
	for i := 20; i > 0; i-- {
		V1 = op.A * math.Log(math.Tan(math.Pi/4+.5*pe))
		tpe := e * math.Sin(pe)
		V2 = .5 * e * op.A * math.Log((1.+tpe)/(1.-tpe))
		t := ps - 2.*(math.Atan(math.Exp(V1-V2+op.C))-math.Pi/4)
		pe += t
		if math.Abs(t) < 1e-10 {
			break
		}
	}
	t := e * math.Sin(pe)
	t = 1. - t*t
	Re := P.Ellipsoid.OneEs / (t * math.Sqrt(t))
	t = math.Tan(ps)
	t2 := t * t
	s := op.kRg * op.kRg
	d := Re * P.K0 * op.kRg
	I7 := t / (2. * d)
	I8 := t * (5. + 3.*t2) / (24. * d * s)
	d = math.Cos(ps) * op.kRg * op.A
	I9 := 1. / d
	d *= s
	I10 := (1. + 2.*t2) / (6. * d)
	I11 := (5. + t2*(28.+24.*t2)) / (120. * d * s)
	x2 = xy.X * xy.X
	lp.Phi = pe + x2*(-I7+I8*x2)
	lp.Lam = xy.X * (I9 + x2*(-I10+x2*I11))
	return lp, nil
}
