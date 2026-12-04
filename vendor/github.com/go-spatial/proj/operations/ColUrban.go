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
)

func init() {
	core.RegisterConvertLPToXY("col_urban",
		"Colombia Urban",
		"\n\tMisc\n\th_0=",
		NewColUrban,
	)
}

// ColUrban implements core.IAlgorithm for the EPSG "Colombia Urban"
// method (the city grids of Colombia).
type ColUrban struct {
	core.Operation
	h0, rho0, A, B, C, D float64
}

// NewColUrban returns a new ColUrban
func NewColUrban(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &ColUrban{}
	op.System = system
	P := system
	es := P.Ellipsoid.Es
	h0, _ := getFloat(P.ProjString, "h_0")
	op.h0 = h0 / P.Ellipsoid.A
	sinphi0 := math.Sin(P.Phi0)
	nu0 := 1. / math.Sqrt(1-es*sinphi0*sinphi0)
	op.A = 1 + op.h0/nu0
	op.rho0 = (1 - es) / math.Pow(1-es*sinphi0*sinphi0, 1.5)
	op.B = math.Tan(P.Phi0) / (2 * op.rho0 * nu0)
	op.C = 1 + op.h0
	op.D = op.rho0 * (1 + op.h0/(1-es))
	return op, nil
}

// Fwd goes forward
func (op *ColUrban) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	P := op.System
	es := P.Ellipsoid.Es
	sinphi, cosphi := math.Sincos(lp.Phi)
	nu := 1. / math.Sqrt(1-es*sinphi*sinphi)
	lamNuCosphi := lp.Lam * nu * cosphi
	sinphiM := math.Sin(0.5 * (lp.Phi + P.Phi0))
	rhoM := (1 - es) / math.Pow(1-es*sinphiM*sinphiM, 1.5)
	G := 1 + op.h0/rhoM
	return core.CoordXY{
		X: op.A * lamNuCosphi,
		Y: G * op.rho0 * ((lp.Phi - P.Phi0) + op.B*lamNuCosphi*lamNuCosphi),
	}, nil
}

// Inv goes backward
func (op *ColUrban) Inv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	es := P.Ellipsoid.Es
	var lp core.CoordLP
	lp.Phi = P.Phi0 + xy.Y/op.D - op.B*(xy.X/op.C)*(xy.X/op.C)
	sinphi := math.Sin(lp.Phi)
	nu := 1. / math.Sqrt(1-es*sinphi*sinphi)
	lp.Lam = xy.X / (op.C * nu * math.Cos(lp.Phi))
	return lp, nil
}
