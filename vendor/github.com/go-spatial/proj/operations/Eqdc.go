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
	core.RegisterConvertLPToXY("eqdc",
		"Equidistant Conic",
		"\n\tConic, Sph&Ell\n\tlat_1= lat_2=",
		NewEqdc,
	)
}

// Eqdc implements core.IAlgorithm for the Equidistant Conic.
type Eqdc struct {
	core.Operation
	phi1, phi2 float64
	n          float64
	rho0       float64
	c          float64
	en         []float64
	ellips     bool
}

// NewEqdc returns a new Eqdc
func NewEqdc(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Eqdc{}
	op.System = system
	P := system
	PE := P.Ellipsoid

	op.phi1, _ = getAngle(P.ProjString, "lat_1")
	op.phi2, _ = getAngle(P.ProjString, "lat_2")
	if math.Abs(op.phi1) > support.PiOverTwo || math.Abs(op.phi2) > support.PiOverTwo {
		return nil, merror.New(merror.InvalidArg+": %s", "lat_1 or lat_2")
	}
	if math.Abs(op.phi1+op.phi2) < eps10 {
		return nil, merror.New(merror.ConicLatEqual)
	}
	op.en = support.Enfn(PE.Es)
	sinphi, cosphi := math.Sincos(op.phi1)
	op.n = sinphi
	secant := math.Abs(op.phi1-op.phi2) >= eps10
	op.ellips = PE.Es > 0.
	if op.ellips {
		m1 := support.Msfn(sinphi, cosphi, PE.Es)
		ml1 := support.Mlfn(op.phi1, sinphi, cosphi, op.en)
		if secant { /* secant cone */
			sinphi, cosphi = math.Sincos(op.phi2)
			ml2 := support.Mlfn(op.phi2, sinphi, cosphi, op.en)
			if ml1 == ml2 {
				return nil, merror.New(merror.InvalidArg+": %s", "eccentricity")
			}
			op.n = (m1 - support.Msfn(sinphi, cosphi, PE.Es)) / (ml2 - ml1)
			if op.n == 0 {
				return nil, merror.New(merror.InvalidArg+": %s", "eccentricity")
			}
		}
		op.c = ml1 + m1/op.n
		op.rho0 = op.c - support.Mlfn(P.Phi0, math.Sin(P.Phi0), math.Cos(P.Phi0), op.en)
	} else {
		if secant {
			op.n = (cosphi - math.Cos(op.phi2)) / (op.phi2 - op.phi1)
		}
		if op.n == 0 {
			return nil, merror.New(merror.ConicLatEqual)
		}
		op.c = op.phi1 + math.Cos(op.phi1)/op.n
		op.rho0 = op.c - P.Phi0
	}
	return op, nil
}

// Fwd goes forward
func (op *Eqdc) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	var rho float64
	if op.ellips {
		rho = op.c - support.Mlfn(lp.Phi, math.Sin(lp.Phi), math.Cos(lp.Phi), op.en)
	} else {
		rho = op.c - lp.Phi
	}
	lamMulN := lp.Lam * op.n
	return core.CoordXY{
		X: rho * math.Sin(lamMulN),
		Y: op.rho0 - rho*math.Cos(lamMulN),
	}, nil
}

// Inv goes backward
func (op *Eqdc) Inv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	xy.Y = op.rho0 - xy.Y
	rho := math.Hypot(xy.X, xy.Y)
	if rho == 0.0 {
		lp.Lam = 0.
		if op.n > 0. {
			lp.Phi = support.PiOverTwo
		} else {
			lp.Phi = -support.PiOverTwo
		}
		return lp, nil
	}
	if op.n < 0. {
		rho = -rho
		xy.X = -xy.X
		xy.Y = -xy.Y
	}
	lp.Phi = op.c - rho
	if op.ellips {
		phi, err := support.InvMlfn(lp.Phi, op.System.Ellipsoid.Es, op.en)
		if err != nil {
			return lp, errNoConvergence
		}
		lp.Phi = phi
	}
	lp.Lam = math.Atan2(xy.X, xy.Y) / op.n
	return lp, nil
}
