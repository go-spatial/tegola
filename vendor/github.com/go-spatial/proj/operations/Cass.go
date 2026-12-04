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
	core.RegisterConvertLPToXY("cass",
		"Cassini",
		"\n\tCyl, Sph&Ell\n\thyperbolic",
		NewCass,
	)
}

// Cass implements core.IAlgorithm for the Cassini-Soldner projection,
// with the EPSG "Hyperbolic Cassini-Soldner" variant (+hyperbolic).
type Cass struct {
	core.Operation
	en         []float64
	m0         float64
	hyperbolic bool
	ellips     bool
}

// NewCass returns a new Cass
func NewCass(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Cass{}
	op.System = system
	P := system
	op.ellips = P.Ellipsoid.Es != 0
	if op.ellips {
		op.en = support.Enfn(P.Ellipsoid.Es)
		op.m0 = support.Mlfn(P.Phi0, math.Sin(P.Phi0), math.Cos(P.Phi0), op.en)
		op.hyperbolic = P.ProjString.ContainsKey("hyperbolic")
	}
	return op, nil
}

const (
	cassC1 = .16666666666666666666
	cassC2 = .00833333333333333333
	cassC3 = .04166666666666666666
	cassC4 = .33333333333333333333
	cassC5 = .06666666666666666666
)

// Fwd goes forward
func (op *Cass) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	if !op.ellips {
		return core.CoordXY{
			X: math.Asin(math.Cos(lp.Phi) * math.Sin(lp.Lam)),
			Y: math.Atan2(math.Tan(lp.Phi), math.Cos(lp.Lam)) - op.System.Phi0,
		}, nil
	}
	es := op.System.Ellipsoid.Es
	sinphi, cosphi := math.Sincos(lp.Phi)
	M := support.Mlfn(lp.Phi, sinphi, cosphi, op.en)
	nuSquare := 1. / (1. - es*sinphi*sinphi)
	nu := math.Sqrt(nuSquare)
	tanphi := math.Tan(lp.Phi)
	T := tanphi * tanphi
	A := lp.Lam * cosphi
	C := es * (cosphi * cosphi) / (1 - es)
	A2 := A * A
	var xy core.CoordXY
	xy.X = nu * A * (1. - A2*T*(cassC1+(8.-T+8.*C)*A2*cassC2))
	xy.Y = M - op.m0 + nu*tanphi*A2*(.5+(5.-T+6.*C)*A2*cassC3)
	if op.hyperbolic {
		rho := nuSquare * (1. - es) * nu
		xy.Y -= xy.Y * xy.Y * xy.Y / (6 * rho * nu)
	}
	return xy, nil
}

// Inv goes backward
func (op *Cass) Inv(xy core.CoordXY) (core.CoordLP, error) {
	if !op.ellips {
		dd := xy.Y + op.System.Phi0
		return core.CoordLP{
			Phi: math.Asin(math.Sin(dd) * math.Cos(xy.X)),
			Lam: math.Atan2(math.Tan(xy.X), math.Cos(dd)),
		}, nil
	}
	es := op.System.Ellipsoid.Es
	phi1, err := support.InvMlfn(op.m0+xy.Y, es, op.en)
	if err != nil {
		return core.CoordLP{}, errNoConvergence
	}
	tanphi1 := math.Tan(phi1)
	T1 := tanphi1 * tanphi1
	sinphi1 := math.Sin(phi1)
	nu1Square := 1. / (1. - es*sinphi1*sinphi1)
	nu1 := math.Sqrt(nu1Square)
	rho1 := nu1Square * (1. - es) * nu1
	D := xy.X / nu1
	D2 := D * D
	lp := core.CoordLP{
		Phi: phi1 - (nu1*tanphi1/rho1)*D2*(.5-(1.+3.*T1)*D2*cassC3),
		Lam: D * (1. + T1*D2*(-cassC4+(1.+3.*T1)*D2*cassC5)) / math.Cos(phi1),
	}
	// As PROJ does, refine the series result by Newton's method on the
	// forward projection (this is also what makes the hyperbolic variant
	// invert correctly).
	return genericInverse2D(xy, op.Fwd, lp, 1e-12)
}
