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
	"github.com/go-spatial/proj/support"
)

func init() {
	core.RegisterConvertLPToXY("laea",
		"Lambert Azimuthal Equal Area",
		"\n\tAzi, Sph&Ell",
		NewLaea,
	)
}

// Laea implements core.IAlgorithm for the Lambert Azimuthal Equal Area.
type Laea struct {
	core.Operation
	sinb1, cosb1 float64
	xmf, ymf     float64
	qp           float64
	dd           float64
	rq           float64
	auth         *support.Authalic
	mode         mode
	ellips       bool
}

// NewLaea returns a new Laea
func NewLaea(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Laea{}
	op.System = system
	P := system
	PE := P.Ellipsoid

	t := math.Abs(P.Phi0)
	if t > support.PiOverTwo+eps10 {
		return nil, merror.New(merror.InvalidArg+": %s", "lat_0")
	}
	switch {
	case math.Abs(t-support.PiOverTwo) < eps10:
		if P.Phi0 < 0. {
			op.mode = modeSPole
		} else {
			op.mode = modeNPole
		}
	case math.Abs(t) < eps10:
		op.mode = modeEquit
	default:
		op.mode = modeObliq
	}

	op.ellips = PE.Es != 0.0
	if !op.ellips {
		if op.mode == modeObliq {
			op.sinb1, op.cosb1 = math.Sincos(P.Phi0)
		}
		return op, nil
	}

	op.auth = support.NewAuthalic(PE.E)
	op.qp = op.auth.Qp
	switch op.mode {
	case modeNPole, modeSPole:
		op.dd = 1.
	case modeEquit:
		op.rq = math.Sqrt(.5 * op.qp)
		op.dd = 1. / op.rq
		op.xmf = 1.
		op.ymf = .5 * op.qp
	case modeObliq:
		op.rq = math.Sqrt(.5 * op.qp)
		sinphi, cosphi := math.Sincos(P.Phi0)
		b1 := op.auth.Lat(P.Phi0, sinphi, cosphi)
		op.sinb1, op.cosb1 = math.Sincos(b1)
		op.dd = cosphi / (math.Sqrt(1.-PE.Es*sinphi*sinphi) * op.rq * op.cosb1)
		op.xmf = op.rq
		op.ymf = op.xmf / op.dd
		op.xmf *= op.dd
	}
	return op, nil
}

// Fwd goes forward
func (op *Laea) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	if op.ellips {
		return op.ellipsoidalFwd(lp)
	}
	return op.sphericalFwd(lp)
}

// Inv goes backward
func (op *Laea) Inv(xy core.CoordXY) (core.CoordLP, error) {
	if op.ellips {
		return op.ellipsoidalInv(xy)
	}
	return op.sphericalInv(xy)
}

func (op *Laea) ellipsoidalFwd(lp core.CoordLP) (core.CoordXY, error) {
	var xy core.CoordXY
	var sinb, cosb, b float64

	sinlam, coslam := math.Sincos(lp.Lam)
	sinphi, cosphi := math.Sincos(lp.Phi)
	xi := op.auth.Lat(lp.Phi, sinphi, cosphi)
	q := math.Sin(xi) * op.qp
	if op.mode == modeObliq || op.mode == modeEquit {
		sinb, cosb = math.Sincos(xi)
	}

	switch op.mode {
	case modeObliq:
		b = 1. + op.sinb1*sinb + op.cosb1*cosb*coslam
	case modeEquit:
		b = 1. + cosb*coslam
	case modeNPole:
		b = support.PiOverTwo + lp.Phi
		q = op.qp - q
	case modeSPole:
		b = lp.Phi - support.PiOverTwo
		q = op.qp + q
	}
	if math.Abs(b) < eps10 {
		return xy, errOutsideDomain
	}

	switch op.mode {
	case modeObliq:
		b = math.Sqrt(2. / b)
		xy.Y = op.ymf * b * (op.cosb1*sinb - op.sinb1*cosb*coslam)
		xy.X = op.xmf * b * cosb * sinlam
	case modeEquit:
		b = math.Sqrt(2. / (1. + cosb*coslam))
		xy.Y = b * sinb * op.ymf
		xy.X = op.xmf * b * cosb * sinlam
	case modeNPole, modeSPole:
		if q >= 1e-15 {
			b = math.Sqrt(q)
			xy.X = b * sinlam
			if op.mode == modeSPole {
				xy.Y = coslam * b
			} else {
				xy.Y = coslam * -b
			}
		}
	}
	return xy, nil
}

func (op *Laea) sphericalFwd(lp core.CoordLP) (core.CoordXY, error) {
	var xy core.CoordXY
	sinphi, cosphi := math.Sincos(lp.Phi)
	coslam := math.Cos(lp.Lam)

	switch op.mode {
	case modeEquit, modeObliq:
		if op.mode == modeEquit {
			xy.Y = 1. + cosphi*coslam
		} else {
			xy.Y = 1. + op.sinb1*sinphi + op.cosb1*cosphi*coslam
		}
		if xy.Y <= eps10 {
			return xy, errOutsideDomain
		}
		xy.Y = math.Sqrt(2. / xy.Y)
		xy.X = xy.Y * cosphi * math.Sin(lp.Lam)
		if op.mode == modeEquit {
			xy.Y *= sinphi
		} else {
			xy.Y *= op.cosb1*sinphi - op.sinb1*cosphi*coslam
		}
	case modeNPole, modeSPole:
		if op.mode == modeNPole {
			coslam = -coslam
		}
		if math.Abs(lp.Phi+op.System.Phi0) < eps10 {
			return xy, errOutsideDomain
		}
		xy.Y = support.PiOverFour - lp.Phi*.5
		if op.mode == modeSPole {
			xy.Y = 2. * math.Cos(xy.Y)
		} else {
			xy.Y = 2. * math.Sin(xy.Y)
		}
		xy.X = xy.Y * math.Sin(lp.Lam)
		xy.Y *= coslam
	}
	return xy, nil
}

func (op *Laea) ellipsoidalInv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	var ab float64

	switch op.mode {
	case modeEquit, modeObliq:
		xy.X /= op.dd
		xy.Y *= op.dd
		rho := math.Hypot(xy.X, xy.Y)
		if rho < eps10 {
			lp.Lam = 0.
			lp.Phi = op.System.Phi0
			return lp, nil
		}
		asinArgument := .5 * rho / op.rq
		if asinArgument > 1 {
			return lp, errOutsideDomain
		}
		sCe := 2. * math.Asin(asinArgument)
		sCe, cCe := math.Sincos(sCe)
		xy.X *= sCe
		if op.mode == modeObliq {
			ab = cCe*op.sinb1 + xy.Y*sCe*op.cosb1/rho
			xy.Y = rho*op.cosb1*cCe - xy.Y*op.sinb1*sCe
		} else {
			ab = xy.Y * sCe / rho
			xy.Y = rho * cCe
		}
	case modeNPole, modeSPole:
		if op.mode == modeNPole {
			xy.Y = -xy.Y
		}
		q := xy.X*xy.X + xy.Y*xy.Y
		if q == 0.0 {
			lp.Lam = 0.
			lp.Phi = op.System.Phi0
			return lp, nil
		}
		ab = 1. - q/op.qp
		if op.mode == modeSPole {
			ab = -ab
		}
	}
	if math.Abs(ab) > 1 {
		return lp, errOutsideDomain
	}
	lp.Lam = math.Atan2(xy.X, xy.Y)
	lp.Phi = op.auth.Inverse(math.Asin(ab))
	return lp, nil
}

func (op *Laea) sphericalInv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	var sinz, cosz float64

	rh := math.Hypot(xy.X, xy.Y)
	lp.Phi = rh * .5
	if lp.Phi > 1. {
		return lp, errOutsideDomain
	}
	lp.Phi = 2. * math.Asin(lp.Phi)
	if op.mode == modeObliq || op.mode == modeEquit {
		sinz, cosz = math.Sincos(lp.Phi)
	}
	switch op.mode {
	case modeEquit:
		if math.Abs(rh) <= eps10 {
			lp.Phi = 0.
		} else {
			lp.Phi = math.Asin(xy.Y * sinz / rh)
		}
		xy.X *= sinz
		xy.Y = cosz * rh
	case modeObliq:
		if math.Abs(rh) <= eps10 {
			lp.Phi = op.System.Phi0
		} else {
			lp.Phi = math.Asin(cosz*op.sinb1 + xy.Y*sinz*op.cosb1/rh)
		}
		xy.X *= sinz * op.cosb1
		xy.Y = (cosz - math.Sin(lp.Phi)*op.sinb1) * rh
	case modeNPole:
		xy.Y = -xy.Y
		lp.Phi = support.PiOverTwo - lp.Phi
	case modeSPole:
		lp.Phi -= support.PiOverTwo
	}
	if xy.Y == 0. && (op.mode == modeEquit || op.mode == modeObliq) {
		lp.Lam = 0.
	} else {
		lp.Lam = math.Atan2(xy.X, xy.Y)
	}
	return lp, nil
}
