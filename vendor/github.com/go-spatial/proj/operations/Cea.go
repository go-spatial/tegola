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
	core.RegisterConvertLPToXY("cea",
		"Equal Area Cylindrical",
		"\n\tCyl, Sph&Ell\n\tlat_ts=",
		NewCea,
	)
}

// Cea implements core.IAlgorithm for the Lambert Cylindrical Equal Area.
type Cea struct {
	core.Operation
	qp     float64
	auth   *support.Authalic
	ellips bool
}

// NewCea returns a new Cea
func NewCea(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Cea{}
	op.System = system
	P := system
	PE := P.Ellipsoid

	t := 0.0
	if lt, ok := getAngle(P.ProjString, "lat_ts"); ok {
		t = lt
		P.K0 = math.Cos(t)
		if P.K0 < 0. {
			return nil, merror.New(merror.LatTSLargerThan90)
		}
	}
	op.ellips = PE.Es != 0.0
	if op.ellips {
		t = math.Sin(t)
		P.K0 /= math.Sqrt(1. - PE.Es*t*t)
		op.auth = support.NewAuthalic(PE.E)
		op.qp = op.auth.Qp
	}
	return op, nil
}

// Fwd goes forward
func (op *Cea) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	P := op.System
	if op.ellips {
		return core.CoordXY{
			X: P.K0 * lp.Lam,
			Y: 0.5 * op.auth.Q(math.Sin(lp.Phi)) / P.K0,
		}, nil
	}
	return core.CoordXY{X: P.K0 * lp.Lam, Y: math.Sin(lp.Phi) / P.K0}, nil
}

// Inv goes backward
func (op *Cea) Inv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	var lp core.CoordLP
	if op.ellips {
		s := 2. * xy.Y * P.K0 / op.qp
		if math.Abs(s) > 1 {
			return lp, errOutsideDomain
		}
		lp.Phi = op.auth.Inverse(math.Asin(s))
		lp.Lam = xy.X / P.K0
		return lp, nil
	}
	xy.Y *= P.K0
	t := math.Abs(xy.Y)
	if t-eps10 > 1. {
		return lp, errOutsideDomain
	}
	if t >= 1. {
		lp.Phi = math.Copysign(support.PiOverTwo, xy.Y)
	} else {
		lp.Phi = math.Asin(xy.Y)
	}
	lp.Lam = xy.X / P.K0
	return lp, nil
}
