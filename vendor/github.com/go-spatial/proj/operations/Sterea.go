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
	core.RegisterConvertLPToXY("sterea",
		"Oblique Stereographic Alternative",
		"\n\tAzimuthal, Sph&Ell",
		NewSterea,
	)
}

// Sterea implements core.IAlgorithm for the Oblique Stereographic
// (EPSG "Oblique Stereographic", the double stereographic of the
// Netherlands, New Brunswick, Romania and others).
type Sterea struct {
	core.Operation
	phic0        float64
	cosc0, sinc0 float64
	R2           float64
	gauss        gauss
}

// NewSterea returns a new Sterea
func NewSterea(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Sterea{}
	op.System = system
	var R float64
	var ok bool
	op.gauss, op.phic0, R, ok = newGauss(system.Ellipsoid.E, system.Phi0)
	if !ok {
		return nil, merror.New(merror.InvalidArg+": %s", "sterea setup")
	}
	op.sinc0, op.cosc0 = math.Sincos(op.phic0)
	op.R2 = 2. * R
	return op, nil
}

// Fwd goes forward
func (op *Sterea) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	P := op.System
	lp = op.gauss.fwd(lp)
	sinc, cosc := math.Sincos(lp.Phi)
	cosl := math.Cos(lp.Lam)
	denom := 1. + op.sinc0*sinc + op.cosc0*cosc*cosl
	if denom == 0.0 {
		return core.CoordXY{}, errOutsideDomain
	}
	k := P.K0 * op.R2 / denom
	return core.CoordXY{
		X: k * cosc * math.Sin(lp.Lam),
		Y: k * (op.cosc0*sinc - op.sinc0*cosc*cosl),
	}, nil
}

// Inv goes backward
func (op *Sterea) Inv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	var lp core.CoordLP
	x := xy.X / P.K0
	y := xy.Y / P.K0
	if rho := math.Hypot(x, y); rho != 0.0 {
		c := 2. * math.Atan2(rho, op.R2)
		sinc, cosc := math.Sincos(c)
		lp.Phi = math.Asin(cosc*op.sinc0 + y*sinc*op.cosc0/rho)
		lp.Lam = math.Atan2(x*sinc, rho*op.cosc0*cosc-y*op.sinc0*sinc)
	} else {
		lp.Phi = op.phic0
		lp.Lam = 0.
	}
	return op.gauss.inv(lp)
}

// gauss is the conformal mapping of the ellipsoid onto the Gaussian
// sphere, from PROJ's pj_gauss.c.
type gauss struct {
	C, K, e, ratexp float64
}

const gaussMaxIter = 20
const gaussDelTol = 1e-14

func srat(esinp, ratexp float64) float64 {
	return math.Pow((1.-esinp)/(1.+esinp), ratexp)
}

// newGauss returns the mapping for the eccentricity e and the origin
// latitude phi0, the conformal latitude of the origin and the radius of
// the sphere (in units of the semimajor axis).
func newGauss(e, phi0 float64) (g gauss, chi, rc float64, ok bool) {
	es := e * e
	g.e = e
	sphi := math.Sin(phi0)
	cphi := math.Cos(phi0)
	cphi *= cphi
	rc = math.Sqrt(1.-es) / (1. - es*sphi*sphi)
	g.C = math.Sqrt(1. + es*cphi*cphi/(1.-es))
	if g.C == 0.0 {
		return g, 0, 0, false
	}
	chi = math.Asin(sphi / g.C)
	g.ratexp = 0.5 * g.C * e
	sratVal := srat(g.e*sphi, g.ratexp)
	if sratVal == 0.0 {
		return g, 0, 0, false
	}
	if .5*phi0+support.PiOverFour < 1e-10 {
		g.K = 1.0 / sratVal
	} else {
		g.K = math.Tan(.5*chi+support.PiOverFour) /
			(math.Pow(math.Tan(.5*phi0+support.PiOverFour), g.C) * sratVal)
	}
	return g, chi, rc, true
}

func (g *gauss) fwd(elp core.CoordLP) core.CoordLP {
	return core.CoordLP{
		Phi: 2.*math.Atan(g.K*math.Pow(math.Tan(.5*elp.Phi+support.PiOverFour), g.C)*
			srat(g.e*math.Sin(elp.Phi), g.ratexp)) - support.PiOverTwo,
		Lam: g.C * elp.Lam,
	}
}

func (g *gauss) inv(slp core.CoordLP) (core.CoordLP, error) {
	var elp core.CoordLP
	elp.Lam = slp.Lam / g.C
	num := math.Pow(math.Tan(.5*slp.Phi+support.PiOverFour)/g.K, 1./g.C)
	for i := gaussMaxIter; i > 0; i-- {
		elp.Phi = 2.*math.Atan(num*srat(g.e*math.Sin(slp.Phi), -.5*g.e)) - support.PiOverTwo
		if math.Abs(elp.Phi-slp.Phi) < gaussDelTol {
			return elp, nil
		}
		slp.Phi = elp.Phi
	}
	return elp, errNoConvergence
}
