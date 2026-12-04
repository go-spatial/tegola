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
	core.RegisterConvertLPToXY("poly",
		"Polyconic (American)",
		"\n\tConic, Sph&Ell",
		NewPoly,
	)
}

// Poly implements core.IAlgorithm for the American Polyconic.
type Poly struct {
	core.Operation
	ml0    float64
	en     []float64
	ellips bool
}

// NewPoly returns a new Poly
func NewPoly(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Poly{}
	op.System = system
	P := system
	op.ellips = P.Ellipsoid.Es != 0.0
	if op.ellips {
		op.en = support.Enfn(P.Ellipsoid.Es)
		op.ml0 = support.Mlfn(P.Phi0, math.Sin(P.Phi0), math.Cos(P.Phi0), op.en)
	} else {
		op.ml0 = -P.Phi0
	}
	return op, nil
}

const (
	polyTol   = 1e-10
	polyConv  = 1e-10
	polyNIter = 10
	polyIIter = 20
	polyITol  = 1.e-12
)

// Fwd goes forward
func (op *Poly) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	var xy core.CoordXY
	if math.Abs(lp.Phi) <= polyTol {
		xy.X = lp.Lam
		if op.ellips {
			xy.Y = -op.ml0
		} else {
			xy.Y = op.ml0
		}
		return xy, nil
	}
	if !op.ellips {
		cot := 1. / math.Tan(lp.Phi)
		E := lp.Lam * math.Sin(lp.Phi)
		xy.X = math.Sin(E) * cot
		xy.Y = lp.Phi - op.System.Phi0 + cot*(1.-math.Cos(E))
		return xy, nil
	}
	sp, cp := math.Sincos(lp.Phi)
	ms := 0.
	if math.Abs(cp) > polyTol {
		ms = support.Msfn(sp, cp, op.System.Ellipsoid.Es) / sp
	}
	lam := lp.Lam * sp
	xy.X = ms * math.Sin(lam)
	xy.Y = (support.Mlfn(lp.Phi, sp, cp, op.en) - op.ml0) + ms*(1.-math.Cos(lam))
	return xy, nil
}

// Inv goes backward
func (op *Poly) Inv(xy core.CoordXY) (core.CoordLP, error) {
	if !op.ellips {
		return op.sphericalInv(xy)
	}
	PE := op.System.Ellipsoid
	var lp core.CoordLP

	xy.Y += op.ml0
	if math.Abs(xy.Y) <= polyTol {
		lp.Lam = xy.X
		lp.Phi = 0.
		return lp, nil
	}
	r := xy.Y*xy.Y + xy.X*xy.X
	lp.Phi = xy.Y
	i := polyIIter
	for ; i > 0; i-- {
		sp, cp := math.Sincos(lp.Phi)
		s2ph := sp * cp
		if math.Abs(cp) < polyITol {
			return lp, errOutsideDomain
		}
		mlp := math.Sqrt(1. - PE.Es*sp*sp)
		c := sp * mlp / cp
		ml := support.Mlfn(lp.Phi, sp, cp, op.en)
		mlb := ml*ml + r
		mlp = PE.OneEs / (mlp * mlp * mlp)
		dPhi := (ml + ml + c*mlb - 2.*xy.Y*(c*ml+1.)) /
			(PE.Es*s2ph*(mlb-2.*xy.Y*ml)/c +
				2.*(xy.Y-ml)*(c*mlp-1./s2ph) - mlp - mlp)
		lp.Phi += dPhi
		if math.Abs(dPhi) <= polyITol {
			break
		}
	}
	if i == 0 {
		return lp, errNoConvergence
	}
	c := math.Sin(lp.Phi)
	lp.Lam = math.Asin(xy.X*math.Tan(lp.Phi)*math.Sqrt(1.-PE.Es*c*c)) / math.Sin(lp.Phi)
	return lp, nil
}

func (op *Poly) sphericalInv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	xy.Y = op.System.Phi0 + xy.Y
	if math.Abs(xy.Y) <= polyTol {
		lp.Lam = xy.X
		lp.Phi = 0.
		return lp, nil
	}
	lp.Phi = xy.Y
	B := xy.X*xy.X + xy.Y*xy.Y
	for i := polyNIter; ; {
		tp := math.Tan(lp.Phi)
		dphi := (xy.Y*(lp.Phi*tp+1.) - lp.Phi - .5*(lp.Phi*lp.Phi+B)*tp) /
			((lp.Phi-xy.Y)/tp - 1.)
		lp.Phi -= dphi
		if !(math.Abs(dphi) > polyConv) {
			break
		}
		i--
		if i == 0 {
			return lp, errNoConvergence
		}
	}
	lp.Lam = math.Asin(xy.X*math.Tan(lp.Phi)) / math.Sin(lp.Phi)
	return lp, nil
}
