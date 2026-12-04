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
	core.RegisterConvertLPToXY("eqearth",
		"Equal Earth",
		"\n\tPCyl, Sph&Ell",
		NewEqEarth,
	)
}

// EqEarth implements core.IAlgorithm for the Equal Earth projection
// (Savric, Patterson and Jenny, 2018).
type EqEarth struct {
	core.Operation
	qp   float64
	rqda float64
	auth *support.Authalic
}

// NewEqEarth returns a new EqEarth
func NewEqEarth(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &EqEarth{rqda: 1.0}
	op.System = system
	if system.Ellipsoid.Es != 0.0 {
		op.auth = support.NewAuthalic(system.Ellipsoid.E)
		op.qp = op.auth.Qp
		op.rqda = math.Sqrt(0.5 * op.qp) /* Authalic radius divided by major axis */
	}
	return op, nil
}

const (
	eqeA1      = 1.340264
	eqeA2      = -0.081106
	eqeA3      = 0.000893
	eqeA4      = 0.003796
	eqeMaxY    = 1.3173627591574 /* 90° latitude on a sphere with radius 1 */
	eqeEps     = 1e-11
	eqeMaxIter = 12
)

var eqeM = math.Sqrt(3.0) / 2.0

// Fwd goes forward
func (op *EqEarth) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	sbeta := math.Sin(lp.Phi)
	if op.auth != nil {
		sbeta = op.auth.Q(sbeta) / op.qp
		if math.Abs(sbeta) > 1 {
			sbeta = math.Copysign(1, sbeta)
		}
	}
	psi := math.Asin(eqeM * sbeta)
	psi2 := psi * psi
	psi6 := psi2 * psi2 * psi2
	x := lp.Lam * math.Cos(psi) /
		(eqeM * (eqeA1 + 3*eqeA2*psi2 + psi6*(7*eqeA3+9*eqeA4*psi2)))
	y := psi * (eqeA1 + eqeA2*psi2 + psi6*(eqeA3+eqeA4*psi2))
	return core.CoordXY{X: x * op.rqda, Y: y * op.rqda}, nil
}

// Inv goes backward
func (op *EqEarth) Inv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	x := xy.X / op.rqda
	y := math.Max(math.Min(xy.Y/op.rqda, eqeMaxY), -eqeMaxY)
	yc := y
	i := eqeMaxIter
	for ; i > 0; i-- {
		y2 := yc * yc
		y6 := y2 * y2 * y2
		f := yc*(eqeA1+eqeA2*y2+y6*(eqeA3+eqeA4*y2)) - y
		fder := eqeA1 + 3*eqeA2*y2 + y6*(7*eqeA3+9*eqeA4*y2)
		tol := f / fder
		yc -= tol
		if math.Abs(tol) < eqeEps {
			break
		}
	}
	if i == 0 {
		return lp, errNoConvergence
	}
	y2 := yc * yc
	y6 := y2 * y2 * y2
	lp.Lam = eqeM * x * (eqeA1 + 3*eqeA2*y2 + y6*(7*eqeA3+9*eqeA4*y2)) / math.Cos(yc)
	lp.Phi = math.Asin(math.Sin(yc) / eqeM)
	if op.auth != nil {
		lp.Phi = op.auth.Inverse(lp.Phi)
	}
	return lp, nil
}
