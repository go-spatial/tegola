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
	core.RegisterConvertLPToXY("lcc",
		"Lambert Conformal Conic",
		"\n\tConic, Sph&Ell\n\tlat_1= and lat_2= or lat_0, k_0=",
		NewLcc,
	)
}

// Lcc implements core.IAlgorithm for the Lambert Conformal Conic, in its
// one standard parallel (lat_1, k_0) and two standard parallel (lat_1,
// lat_2) forms. The EPSG "2SP Michigan" variant is the 2SP form with k_0
// set to the ellipsoid scaling factor.
type Lcc struct {
	core.Operation
	phi1, phi2 float64
	n          float64
	rho0       float64
	c          float64
	ellips     bool
}

// NewLcc returns a new Lcc
func NewLcc(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Lcc{}
	op.System = system
	if err := op.setup(); err != nil {
		return nil, err
	}
	return op, nil
}

func (op *Lcc) setup() error {
	P := op.System
	PE := P.Ellipsoid
	ps := P.ProjString

	op.phi1, _ = getAngle(ps, "lat_1")
	if phi2, ok := getAngle(ps, "lat_2"); ok {
		op.phi2 = phi2
	} else {
		op.phi2 = op.phi1
		if !ps.ContainsKey("lat_0") {
			P.Phi0 = op.phi1
		}
	}
	if math.Abs(op.phi1+op.phi2) < eps10 {
		return merror.New(merror.ConicLatEqual)
	}
	if math.Abs(op.phi1) > support.PiOverTwo || math.Abs(op.phi2) > support.PiOverTwo {
		return merror.New(merror.InvalidArg+": %s", "lat_1 or lat_2")
	}

	sinphi := math.Sin(op.phi1)
	cosphi := math.Cos(op.phi1)
	op.n = sinphi
	secant := math.Abs(op.phi1-op.phi2) >= eps10

	op.ellips = PE.Es != 0.
	if op.ellips {
		m1 := support.Msfn(sinphi, cosphi, PE.Es)
		ml1 := support.Tsfn(op.phi1, sinphi, PE.E)
		if secant { /* secant cone */
			sinphi = math.Sin(op.phi2)
			op.n = math.Log(m1 / support.Msfn(sinphi, math.Cos(op.phi2), PE.Es))
			denom := math.Log(ml1 / support.Tsfn(op.phi2, sinphi, PE.E))
			if op.n == 0 || denom == 0 {
				return merror.New(merror.InvalidArg+": %s", "eccentricity")
			}
			op.n /= denom
		}
		op.rho0 = m1 * math.Pow(ml1, -op.n) / op.n
		op.c = op.rho0
		if math.Abs(math.Abs(P.Phi0)-support.PiOverTwo) < eps10 {
			op.rho0 = 0
		} else {
			op.rho0 *= math.Pow(support.Tsfn(P.Phi0, math.Sin(P.Phi0), PE.E), op.n)
		}
	} else {
		if secant {
			op.n = math.Log(cosphi/math.Cos(op.phi2)) /
				math.Log(math.Tan(support.PiOverFour+.5*op.phi2)/
					math.Tan(support.PiOverFour+.5*op.phi1))
		}
		if op.n == 0 {
			return merror.New(merror.ConicLatEqual)
		}
		op.c = cosphi * math.Pow(math.Tan(support.PiOverFour+.5*op.phi1), op.n) / op.n
		if math.Abs(math.Abs(P.Phi0)-support.PiOverTwo) < eps10 {
			op.rho0 = 0
		} else {
			op.rho0 = op.c * math.Pow(math.Tan(support.PiOverFour+.5*P.Phi0), -op.n)
		}
	}
	return nil
}

// Fwd goes forward
func (op *Lcc) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	P := op.System
	var rho float64

	if math.Abs(math.Abs(lp.Phi)-support.PiOverTwo) < eps10 {
		if lp.Phi*op.n <= 0. {
			return core.CoordXY{}, errOutsideDomain
		}
		rho = 0.
	} else if op.ellips {
		rho = op.c * math.Pow(support.Tsfn(lp.Phi, math.Sin(lp.Phi), P.Ellipsoid.E), op.n)
	} else {
		rho = op.c * math.Pow(math.Tan(support.PiOverFour+.5*lp.Phi), -op.n)
	}
	lam := lp.Lam * op.n
	return core.CoordXY{
		X: P.K0 * (rho * math.Sin(lam)),
		Y: P.K0 * (op.rho0 - rho*math.Cos(lam)),
	}, nil
}

// Inv goes backward
func (op *Lcc) Inv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	var lp core.CoordLP

	x := xy.X / P.K0
	y := op.rho0 - xy.Y/P.K0
	rho := math.Hypot(x, y)
	if rho == 0. {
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
		x = -x
		y = -y
	}
	if op.ellips {
		phi, err := support.Phi2(math.Pow(rho/op.c, 1./op.n), P.Ellipsoid.E)
		if err != nil {
			return lp, errOutsideDomain
		}
		lp.Phi = phi
	} else {
		lp.Phi = 2.*math.Atan(math.Pow(op.c/rho, 1./op.n)) - support.PiOverTwo
	}
	lp.Lam = math.Atan2(x, y) / op.n
	return lp, nil
}
