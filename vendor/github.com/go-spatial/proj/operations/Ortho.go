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
	"github.com/go-spatial/proj/support"
)

func init() {
	core.RegisterConvertLPToXY("ortho",
		"Orthographic",
		"\n\tAzi, Sph&Ell",
		NewOrtho,
	)
}

type orthoMode int

const (
	orthoNPole orthoMode = iota
	orthoSPole
	orthoEquit
	orthoObliq
)

const orthoEps10 = 1.e-10

// Ortho implements core.IAlgorithm for the orthographic projection,
// spherical and ellipsoidal, including the EPSG "Local Orthographic"
// method (+alpha and +k).
type Ortho struct {
	core.Operation
	sinph0, cosph0     float64
	nu0                float64
	yShift, yScale     float64
	mode               orthoMode
	sinalpha, cosalpha float64
	ellips             bool
}

// NewOrtho returns a new Ortho
func NewOrtho(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	P := system
	op := &Ortho{}
	op.System = system
	op.sinph0, op.cosph0 = math.Sincos(P.Phi0)
	switch {
	case math.Abs(math.Abs(P.Phi0)-math.Pi/2) <= orthoEps10:
		if P.Phi0 < 0 {
			op.mode = orthoSPole
		} else {
			op.mode = orthoNPole
		}
	case math.Abs(P.Phi0) > orthoEps10:
		op.mode = orthoObliq
	default:
		op.mode = orthoEquit
	}
	es := P.Ellipsoid.Es
	if es != 0 {
		op.ellips = true
		op.nu0 = 1.0 / math.Sqrt(1.0-es*op.sinph0*op.sinph0)
		op.yShift = es * op.nu0 * op.sinph0 * op.cosph0
		op.yScale = 1.0 / math.Sqrt(1.0-es*op.cosph0*op.cosph0)
	}
	alpha, _ := getAngle(P.ProjString, "alpha")
	op.sinalpha, op.cosalpha = math.Sincos(alpha)
	return op, nil
}

// Fwd goes forward
func (op *Ortho) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	if op.ellips {
		return op.eFwd(lp)
	}
	return op.sFwd(lp)
}

// Inv goes backward
func (op *Ortho) Inv(xy core.CoordXY) (core.CoordLP, error) {
	if op.ellips {
		return op.eInv(xy)
	}
	k0 := op.System.K0
	xf, yf := xy.X, xy.Y
	xy.X = (op.cosalpha*xf + op.sinalpha*yf) / k0
	xy.Y = (-op.sinalpha*xf + op.cosalpha*yf) / k0
	return op.sInvUnrotated(xy)
}

func (op *Ortho) rotate(xp, yp float64) core.CoordXY {
	k0 := op.System.K0
	return core.CoordXY{
		X: (xp*op.cosalpha - yp*op.sinalpha) * k0,
		Y: (xp*op.sinalpha + yp*op.cosalpha) * k0,
	}
}

func (op *Ortho) sFwd(lp core.CoordLP) (core.CoordXY, error) {
	cosphi := math.Cos(lp.Phi)
	coslam := math.Cos(lp.Lam)
	var y float64
	switch op.mode {
	case orthoEquit:
		if cosphi*coslam < -orthoEps10 {
			return core.CoordXY{}, errOutsideDomain
		}
		y = math.Sin(lp.Phi)
	case orthoObliq:
		sinphi := math.Sin(lp.Phi)
		if op.sinph0*sinphi+op.cosph0*cosphi*coslam < -orthoEps10 {
			return core.CoordXY{}, errOutsideDomain
		}
		y = op.cosph0*sinphi - op.sinph0*cosphi*coslam
	case orthoNPole, orthoSPole:
		if op.mode == orthoNPole {
			coslam = -coslam
		}
		if math.Abs(lp.Phi-op.System.Phi0)-orthoEps10 > math.Pi/2 {
			return core.CoordXY{}, errOutsideDomain
		}
		y = cosphi * coslam
	}
	return op.rotate(cosphi*math.Sin(lp.Lam), y), nil
}

// sInvUnrotated is the spherical inverse of coordinates from which alpha
// and k are already removed.
func (op *Ortho) sInvUnrotated(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	rh := math.Hypot(xy.X, xy.Y)
	sinc := rh
	if sinc > 1. {
		if sinc-1. > orthoEps10 {
			return lp, errOutsideDomain
		}
		sinc = 1.
	}
	cosc := math.Sqrt(1. - sinc*sinc)
	if math.Abs(rh) <= orthoEps10 {
		lp.Phi = op.System.Phi0
		lp.Lam = 0.0
		return lp, nil
	}
	switch op.mode {
	case orthoNPole:
		xy.Y = -xy.Y
		lp.Phi = math.Acos(sinc)
	case orthoSPole:
		lp.Phi = -math.Acos(sinc)
	case orthoEquit, orthoObliq:
		if op.mode == orthoEquit {
			lp.Phi = xy.Y * sinc / rh
			xy.X *= sinc
			xy.Y = cosc * rh
		} else {
			lp.Phi = cosc*op.sinph0 + xy.Y*sinc*op.cosph0/rh
			xy.Y = (cosc - op.sinph0*lp.Phi) * rh
			xy.X *= sinc * op.cosph0
		}
		if math.Abs(lp.Phi) >= 1. {
			lp.Phi = math.Copysign(math.Pi/2, lp.Phi)
		} else {
			lp.Phi = math.Asin(lp.Phi)
		}
	}
	if xy.Y == 0 && (op.mode == orthoObliq || op.mode == orthoEquit) {
		switch {
		case xy.X == 0:
			lp.Lam = 0
		case xy.X < 0:
			lp.Lam = -math.Pi / 2
		default:
			lp.Lam = math.Pi / 2
		}
	} else {
		lp.Lam = math.Atan2(xy.X, xy.Y)
	}
	return lp, nil
}

func (op *Ortho) eFwd(lp core.CoordLP) (core.CoordXY, error) {
	es := op.System.Ellipsoid.Es
	// EPSG guidance note 7.2, March 2020, 3.3.5 Orthographic
	sinphi, cosphi := math.Sincos(lp.Phi)
	sinlam, coslam := math.Sincos(lp.Lam)
	if op.sinph0*sinphi+op.cosph0*cosphi*coslam < -orthoEps10 {
		return core.CoordXY{}, errOutsideDomain
	}
	nu := 1.0 / math.Sqrt(1.0-es*sinphi*sinphi)
	xp := nu * cosphi * sinlam
	yp := nu*(sinphi*op.cosph0-cosphi*op.sinph0*coslam) +
		es*(op.nu0*op.sinph0-nu*sinphi)*op.cosph0
	return op.rotate(xp, yp), nil
}

func (op *Ortho) eInv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	PE := P.Ellipsoid
	es := PE.Es
	var lp core.CoordLP
	xf, yf := xy.X, xy.Y
	xy.X = (op.cosalpha*xf + op.sinalpha*yf) / P.K0
	xy.Y = (-op.sinalpha*xf + op.cosalpha*yf) / P.K0

	switch op.mode {
	case orthoNPole, orthoSPole:
		sign := 1.0
		if op.mode == orthoSPole {
			sign = -1.0
		}
		rh2 := xy.X*xy.X + xy.Y*xy.Y
		if rh2 >= 1.-1e-15 {
			if rh2-1. > orthoEps10 {
				return lp, errOutsideDomain
			}
			lp.Phi = 0
		} else {
			lp.Phi = math.Acos(math.Sqrt(rh2*PE.OneEs/(1-es*rh2))) * sign
		}
		lp.Lam = math.Atan2(xy.X, -xy.Y*sign)
		return lp, nil
	case orthoEquit:
		// a/b = 1/sqrt(1-es)
		yb := xy.Y / math.Sqrt(PE.OneEs)
		if xy.X*xy.X+yb*yb > 1+1e-11 {
			return lp, errOutsideDomain
		}
		sinphi2 := 0.0
		if xy.Y != 0 {
			t := (1 - es) / xy.Y
			sinphi2 = 1.0 / (t*t + es)
		}
		if sinphi2 > 1-1e-11 {
			lp.Phi = math.Copysign(math.Pi/2, xy.Y)
			if xy.Y == 0 {
				lp.Phi = -math.Pi / 2
			}
			lp.Lam = 0
			return lp, nil
		}
		lp.Phi = math.Asin(math.Sqrt(sinphi2))
		if !(xy.Y > 0) {
			lp.Phi = -lp.Phi
		}
		sinlam := xy.X * math.Sqrt((1-es*sinphi2)/(1-sinphi2))
		if math.Abs(sinlam)-1 > -1e-15 {
			if xy.X > 0 {
				lp.Lam = math.Pi / 2
			} else {
				lp.Lam = -math.Pi / 2
			}
		} else {
			lp.Lam = math.Asin(sinlam)
		}
		return lp, nil
	}

	rec := core.CoordXY{X: xy.X, Y: (xy.Y - op.yShift) / op.yScale}
	if xy.X*xy.X+rec.Y*rec.Y > 1+1e-11 {
		return lp, errOutsideDomain
	}
	lp, err := op.sInvUnrotated(rec)
	if err != nil {
		return lp, err
	}
	for i := 0; i < 20; i++ {
		sinphi, cosphi := math.Sincos(lp.Phi)
		sinlam, coslam := math.Sincos(lp.Lam)
		oneMinusEsSinphi2 := 1.0 - es*sinphi*sinphi
		nu := 1.0 / math.Sqrt(oneMinusEsSinphi2)
		xNew := nu * cosphi * sinlam
		yNew := nu*(sinphi*op.cosph0-cosphi*op.sinph0*coslam) +
			es*(op.nu0*op.sinph0-nu*sinphi)*op.cosph0
		rho := (1.0 - es) * nu / oneMinusEsSinphi2
		J11 := -rho * sinphi * sinlam
		J12 := nu * cosphi * coslam
		J21 := rho * (cosphi*op.cosph0 + sinphi*op.sinph0*coslam)
		J22 := nu * op.sinph0 * cosphi * sinlam
		D := J11*J22 - J12*J21
		dx := xy.X - xNew
		dy := xy.Y - yNew
		dphi := (J22*dx - J12*dy) / D
		dlam := (-J21*dx + J11*dy) / D
		lp.Phi += dphi
		if lp.Phi > math.Pi/2 {
			lp.Phi = math.Pi/2 - (lp.Phi - math.Pi/2)
			lp.Lam = support.Adjlon(lp.Lam + math.Pi)
		} else if lp.Phi < -math.Pi/2 {
			lp.Phi = -math.Pi/2 + (-math.Pi/2 - lp.Phi)
			lp.Lam = support.Adjlon(lp.Lam + math.Pi)
		}
		lp.Lam += dlam
		if math.Abs(dphi) < 1e-12 && math.Abs(dlam) < 1e-12 {
			return lp, nil
		}
	}
	return lp, errNoConvergence
}
