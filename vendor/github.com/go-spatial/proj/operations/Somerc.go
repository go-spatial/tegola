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
	core.RegisterConvertLPToXY("somerc",
		"Swiss. Obl. Mercator",
		"\n\tCyl, Ell\n\tFor CH1903",
		NewSomerc,
	)
}

// Somerc implements core.IAlgorithm for the Swiss Oblique Mercator.
type Somerc struct {
	core.Operation
	K, c, hlfE, kR, cosp0, sinp0 float64
}

// NewSomerc returns a new Somerc
func NewSomerc(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Somerc{}
	op.System = system
	P := system
	PE := P.Ellipsoid

	op.hlfE = 0.5 * PE.E
	cp := math.Cos(P.Phi0)
	cp *= cp
	op.c = math.Sqrt(1 + PE.Es*cp*cp*PE.ROneEs)
	sp := math.Sin(P.Phi0)
	op.sinp0 = sp / op.c
	phip0 := support.Aasin(op.sinp0)
	op.cosp0 = math.Cos(phip0)
	sp *= PE.E
	op.K = math.Log(math.Tan(support.PiOverFour+0.5*phip0)) -
		op.c*(math.Log(math.Tan(support.PiOverFour+0.5*P.Phi0))-
			op.hlfE*math.Log((1.+sp)/(1.-sp)))
	op.kR = P.K0 * math.Sqrt(PE.OneEs) / (1. - sp*sp)
	return op, nil
}

const somercNIter = 6

// Fwd goes forward
func (op *Somerc) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	e := op.System.Ellipsoid.E
	sp := e * math.Sin(lp.Phi)
	phip := 2.*math.Atan(math.Exp(op.c*(math.Log(math.Tan(support.PiOverFour+0.5*lp.Phi))-
		op.hlfE*math.Log((1.+sp)/(1.-sp)))+op.K)) - support.PiOverTwo
	lamp := op.c * lp.Lam
	cp := math.Cos(phip)
	phipp := support.Aasin(op.cosp0*math.Sin(phip) - op.sinp0*cp*math.Cos(lamp))
	lampp := support.Aasin(cp * math.Sin(lamp) / math.Cos(phipp))
	return core.CoordXY{
		X: op.kR * lampp,
		Y: op.kR * math.Log(math.Tan(support.PiOverFour+0.5*phipp)),
	}, nil
}

// Inv goes backward
func (op *Somerc) Inv(xy core.CoordXY) (core.CoordLP, error) {
	PE := op.System.Ellipsoid
	phipp := 2. * (math.Atan(math.Exp(xy.Y/op.kR)) - support.PiOverFour)
	lampp := xy.X / op.kR
	cp := math.Cos(phipp)
	phip := support.Aasin(op.cosp0*math.Sin(phipp) + op.sinp0*cp*math.Cos(lampp))
	lamp := support.Aasin(cp * math.Sin(lampp) / math.Cos(phip))
	con := (op.K - math.Log(math.Tan(support.PiOverFour+0.5*phip))) / op.c
	for i := somercNIter; i > 0; i-- {
		esp := PE.E * math.Sin(phip)
		delp := (con + math.Log(math.Tan(support.PiOverFour+0.5*phip)) -
			op.hlfE*math.Log((1.+esp)/(1.-esp))) *
			(1. - esp*esp) * math.Cos(phip) * PE.ROneEs
		phip -= delp
		if math.Abs(delp) < eps10 {
			return core.CoordLP{Phi: phip, Lam: lamp / op.c}, nil
		}
	}
	return core.CoordLP{}, errNoConvergence
}
