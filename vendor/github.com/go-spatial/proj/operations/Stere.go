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
	core.RegisterConvertLPToXY("stere",
		"Stereographic",
		"\n\tAzi, Sph&Ell\n\tlat_ts=",
		NewStere,
	)
	core.RegisterConvertLPToXY("ups",
		"Universal Polar Stereographic",
		"\n\tAzi, Ell\n\tsouth",
		NewUps,
	)
}

// Stere implements core.IAlgorithm for the Stereographic projection, in
// its polar (EPSG variants A and B, +lat_ts), oblique and equatorial
// forms.
type Stere struct {
	core.Operation
	phits        float64
	sinX1, cosX1 float64
	akm1         float64
	mode         mode
	ellips       bool
}

// NewStere returns a new Stere
func NewStere(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Stere{}
	op.System = system
	op.phits = support.PiOverTwo
	if phits, ok := getAngle(system.ProjString, "lat_ts"); ok {
		op.phits = phits
	}
	op.setup()
	return op, nil
}

// NewUps returns a new Stere set up as the Universal Polar Stereographic
func NewUps(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	P := system
	if P.Ellipsoid.Es == 0.0 {
		return nil, merror.New(merror.EllipsoidUseRequired)
	}
	P.Phi0 = support.PiOverTwo
	if getBool(P.ProjString, "south") {
		P.Phi0 = -support.PiOverTwo
	}
	P.K0 = .994
	P.X0 = 2000000.
	P.Y0 = 2000000.
	P.Lam0 = 0.

	op := &Stere{}
	op.System = system
	op.phits = support.PiOverTwo
	op.setup()
	return op, nil
}

const (
	stereTol   = 1.e-8
	stereNIter = 8
	stereConv  = 1.e-10
)

func ssfn(phit, sinphi, eccen float64) float64 {
	sinphi *= eccen
	return math.Tan(.5*(support.PiOverTwo+phit)) *
		math.Pow((1.-sinphi)/(1.+sinphi), .5*eccen)
}

func (op *Stere) setup() {
	P := op.System
	PE := P.Ellipsoid

	t := math.Abs(P.Phi0)
	switch {
	case math.Abs(t-support.PiOverTwo) < eps10:
		if P.Phi0 < 0. {
			op.mode = modeSPole
		} else {
			op.mode = modeNPole
		}
	case t > eps10:
		op.mode = modeObliq
	default:
		op.mode = modeEquit
	}
	op.phits = math.Abs(op.phits)

	op.ellips = PE.Es != 0.0
	if op.ellips {
		switch op.mode {
		case modeNPole, modeSPole:
			if math.Abs(op.phits-support.PiOverTwo) < eps10 {
				op.akm1 = 2. * P.K0 /
					math.Sqrt(math.Pow(1+PE.E, 1+PE.E)*math.Pow(1-PE.E, 1-PE.E))
			} else {
				t = math.Sin(op.phits)
				op.akm1 = math.Cos(op.phits) / support.Tsfn(op.phits, t, PE.E)
				t *= PE.E
				op.akm1 /= math.Sqrt(1. - t*t)
			}
		case modeEquit, modeObliq:
			t = math.Sin(P.Phi0)
			X := 2.*math.Atan(ssfn(P.Phi0, t, PE.E)) - support.PiOverTwo
			t *= PE.E
			op.akm1 = 2. * P.K0 * math.Cos(P.Phi0) / math.Sqrt(1.-t*t)
			op.sinX1, op.cosX1 = math.Sincos(X)
		}
		return
	}

	switch op.mode {
	case modeObliq:
		op.sinX1, op.cosX1 = math.Sincos(P.Phi0)
		op.akm1 = 2. * P.K0
	case modeEquit:
		op.akm1 = 2. * P.K0
	case modeSPole, modeNPole:
		if math.Abs(op.phits-support.PiOverTwo) >= eps10 {
			op.akm1 = math.Cos(op.phits) / math.Tan(support.PiOverFour-.5*op.phits)
		} else {
			op.akm1 = 2. * P.K0
		}
	}
}

// Fwd goes forward
func (op *Stere) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	if op.ellips {
		return op.ellipsoidalFwd(lp)
	}
	return op.sphericalFwd(lp)
}

// Inv goes backward
func (op *Stere) Inv(xy core.CoordXY) (core.CoordLP, error) {
	if op.ellips {
		return op.ellipsoidalInv(xy)
	}
	return op.sphericalInv(xy)
}

func (op *Stere) ellipsoidalFwd(lp core.CoordLP) (core.CoordXY, error) {
	var xy core.CoordXY
	e := op.System.Ellipsoid.E
	var sinX, cosX, A float64

	sinlam, coslam := math.Sincos(lp.Lam)
	sinphi := math.Sin(lp.Phi)
	if op.mode == modeObliq || op.mode == modeEquit {
		X := 2.*math.Atan(ssfn(lp.Phi, sinphi, e)) - support.PiOverTwo
		sinX, cosX = math.Sincos(X)
	}

	switch op.mode {
	case modeObliq:
		denom := op.cosX1 * (1. + op.sinX1*sinX + op.cosX1*cosX*coslam)
		if denom == 0 {
			return xy, errOutsideDomain
		}
		A = op.akm1 / denom
		xy.Y = A * (op.cosX1*sinX - op.sinX1*cosX*coslam)
		xy.X = A * cosX
	case modeEquit:
		/* avoid zero division */
		if 1.+cosX*coslam == 0.0 {
			return xy, errOutsideDomain
		}
		A = op.akm1 / (1. + cosX*coslam)
		xy.Y = A * sinX
		xy.X = A * cosX
	case modeSPole, modeNPole:
		phi := lp.Phi
		if op.mode == modeSPole {
			phi = -phi
			coslam = -coslam
			sinphi = -sinphi
		}
		if math.Abs(phi-support.PiOverTwo) < 1e-15 {
			xy.X = 0
		} else {
			xy.X = op.akm1 * support.Tsfn(phi, sinphi, e)
		}
		xy.Y = -xy.X * coslam
	}
	xy.X *= sinlam
	return xy, nil
}

func (op *Stere) sphericalFwd(lp core.CoordLP) (core.CoordXY, error) {
	var xy core.CoordXY
	sinphi, cosphi := math.Sincos(lp.Phi)
	sinlam, coslam := math.Sincos(lp.Lam)

	switch op.mode {
	case modeEquit, modeObliq:
		if op.mode == modeEquit {
			xy.Y = 1. + cosphi*coslam
		} else {
			xy.Y = 1. + op.sinX1*sinphi + op.cosX1*cosphi*coslam
		}
		if xy.Y <= eps10 {
			return xy, errOutsideDomain
		}
		xy.Y = op.akm1 / xy.Y
		xy.X = xy.Y * cosphi * sinlam
		if op.mode == modeEquit {
			xy.Y *= sinphi
		} else {
			xy.Y *= op.cosX1*sinphi - op.sinX1*cosphi*coslam
		}
	case modeNPole, modeSPole:
		phi := lp.Phi
		if op.mode == modeNPole {
			coslam = -coslam
			phi = -phi
		}
		if math.Abs(phi-support.PiOverTwo) < stereTol {
			return xy, errOutsideDomain
		}
		xy.Y = op.akm1 * math.Tan(support.PiOverFour+.5*phi)
		xy.X = sinlam * xy.Y
		xy.Y *= coslam
	}
	return xy, nil
}

func (op *Stere) ellipsoidalInv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	e := op.System.Ellipsoid.E
	var tp, phiL, halfe, halfpi float64

	rho := math.Hypot(xy.X, xy.Y)

	switch op.mode {
	case modeObliq, modeEquit:
		tp = 2. * math.Atan2(rho*op.cosX1, op.akm1)
		sinphi, cosphi := math.Sincos(tp)
		if rho == 0.0 {
			phiL = math.Asin(cosphi * op.sinX1)
		} else {
			phiL = math.Asin(cosphi*op.sinX1 + (xy.Y * sinphi * op.cosX1 / rho))
		}
		tp = math.Tan(.5 * (support.PiOverTwo + phiL))
		xy.X *= sinphi
		xy.Y = rho*op.cosX1*cosphi - xy.Y*op.sinX1*sinphi
		halfpi = support.PiOverTwo
		halfe = .5 * e
	case modeNPole, modeSPole:
		if op.mode == modeNPole {
			xy.Y = -xy.Y
		}
		tp = -rho / op.akm1
		phiL = support.PiOverTwo - 2.*math.Atan(tp)
		halfpi = -support.PiOverTwo
		halfe = -.5 * e
	}

	for i := stereNIter; i > 0; i-- {
		sinphi := e * math.Sin(phiL)
		lp.Phi = 2.*math.Atan(tp*math.Pow((1.+sinphi)/(1.-sinphi), halfe)) - halfpi
		if math.Abs(phiL-lp.Phi) < stereConv {
			if op.mode == modeSPole {
				lp.Phi = -lp.Phi
			}
			if xy.X == 0. && xy.Y == 0. {
				lp.Lam = 0.
			} else {
				lp.Lam = math.Atan2(xy.X, xy.Y)
			}
			return lp, nil
		}
		phiL = lp.Phi
	}
	return lp, errNoConvergence
}

func (op *Stere) sphericalInv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	P := op.System

	rh := math.Hypot(xy.X, xy.Y)
	c := 2. * math.Atan(rh/op.akm1)
	sinc, cosc := math.Sincos(c)

	switch op.mode {
	case modeEquit:
		if math.Abs(rh) <= eps10 {
			lp.Phi = 0.
		} else {
			lp.Phi = math.Asin(xy.Y * sinc / rh)
		}
		if cosc != 0. || xy.X != 0. {
			lp.Lam = math.Atan2(xy.X*sinc, cosc*rh)
		}
	case modeObliq:
		if math.Abs(rh) <= eps10 {
			lp.Phi = P.Phi0
		} else {
			lp.Phi = math.Asin(cosc*op.sinX1 + xy.Y*sinc*op.cosX1/rh)
		}
		c = cosc - op.sinX1*math.Sin(lp.Phi)
		if c != 0. || xy.X != 0. {
			lp.Lam = math.Atan2(xy.X*sinc*op.cosX1, c*rh)
		}
	case modeNPole, modeSPole:
		if op.mode == modeNPole {
			xy.Y = -xy.Y
		}
		if math.Abs(rh) <= eps10 {
			lp.Phi = P.Phi0
		} else if op.mode == modeSPole {
			lp.Phi = math.Asin(-cosc)
		} else {
			lp.Phi = math.Asin(cosc)
		}
		if xy.X != 0. || xy.Y != 0. {
			lp.Lam = math.Atan2(xy.X, xy.Y)
		}
	}
	return lp, nil
}
