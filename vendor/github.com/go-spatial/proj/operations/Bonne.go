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
	core.RegisterConvertLPToXY("bonne",
		"Bonne (Werner lat_1=90)",
		"\n\tConic Sph&Ell\n\tlat_1=",
		NewBonne,
	)
}

// Bonne implements core.IAlgorithm for the Bonne projection.
type Bonne struct {
	core.Operation
	phi1, cphi1, am1, m1 float64
	en                   []float64
}

// NewBonne returns a new Bonne projection
func NewBonne(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Bonne{}
	op.System = system
	op.phi1, _ = getAngle(system.ProjString, "lat_1")
	if math.Abs(op.phi1) < 1e-10 {
		return nil, merror.New(merror.InvalidArg+": %s", "lat_1")
	}
	if es := system.Ellipsoid.Es; es != 0 {
		op.en = support.Enfn(es)
		s, c := math.Sincos(op.phi1)
		op.m1 = support.Mlfn(op.phi1, s, c, op.en)
		op.am1 = c / (math.Sqrt(1-es*s*s) * s)
	} else if math.Abs(op.phi1)+1e-10 < math.Pi/2 {
		op.cphi1 = 1 / math.Tan(op.phi1)
	}
	return op, nil
}

// Fwd goes forward
func (op *Bonne) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	var xy core.CoordXY
	if op.en != nil {
		E, c := math.Sincos(lp.Phi)
		rh := op.am1 + op.m1 - support.Mlfn(lp.Phi, E, c, op.en)
		if math.Abs(rh) > 1e-10 {
			E = c * lp.Lam / (rh * math.Sqrt(1-op.System.Ellipsoid.Es*E*E))
			xy.X = rh * math.Sin(E)
			xy.Y = op.am1 - rh*math.Cos(E)
		}
		return xy, nil
	}
	rh := op.cphi1 + op.phi1 - lp.Phi
	if math.Abs(rh) > 1e-10 {
		E := lp.Lam * math.Cos(lp.Phi) / rh
		xy.X = rh * math.Sin(E)
		xy.Y = op.cphi1 - rh*math.Cos(E)
	}
	return xy, nil
}

// Inv goes backward
func (op *Bonne) Inv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	if op.en != nil {
		es := op.System.Ellipsoid.Es
		xy.Y = op.am1 - xy.Y
		rh := math.Copysign(math.Hypot(xy.X, xy.Y), op.phi1)
		phi, err := support.InvMlfn(op.am1+op.m1-rh, es, op.en)
		if err != nil {
			return lp, err
		}
		lp.Phi = phi
		absPhi := math.Abs(phi)
		switch {
		case absPhi < math.Pi/2:
			s := math.Sin(phi)
			lm := rh * math.Sqrt(1-es*s*s) / math.Cos(phi)
			if op.phi1 > 0 {
				lp.Lam = lm * math.Atan2(xy.X, xy.Y)
			} else {
				lp.Lam = lm * math.Atan2(-xy.X, -xy.Y)
			}
		case absPhi-math.Pi/2 <= 1e-10:
			lp.Lam = 0
		default:
			return lp, errOutsideDomain
		}
		return lp, nil
	}
	xy.Y = op.cphi1 - xy.Y
	rh := math.Copysign(math.Hypot(xy.X, xy.Y), op.phi1)
	lp.Phi = op.cphi1 + op.phi1 - rh
	absPhi := math.Abs(lp.Phi)
	if absPhi > math.Pi/2 {
		return lp, errOutsideDomain
	}
	if math.Pi/2-absPhi > 1e-10 {
		lm := rh / math.Cos(lp.Phi)
		if op.phi1 > 0 {
			lp.Lam = lm * math.Atan2(xy.X, xy.Y)
		} else {
			lp.Lam = lm * math.Atan2(-xy.X, -xy.Y)
		}
	}
	return lp, nil
}
