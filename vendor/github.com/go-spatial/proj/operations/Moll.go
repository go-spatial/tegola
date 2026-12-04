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
	core.RegisterConvertLPToXY("moll",
		"Mollweide",
		"\n\tPCyl, Sph",
		NewMoll,
	)
	core.RegisterConvertLPToXY("wag4",
		"Wagner IV",
		"\n\tPCyl, Sph",
		NewWag4,
	)
	core.RegisterConvertLPToXY("wag5",
		"Wagner V",
		"\n\tPCyl, Sph",
		NewWag5,
	)
}

// Moll implements core.IAlgorithm for Mollweide, Wagner IV and Wagner V
// (spherical formulas on the major axis).
type Moll struct {
	core.Operation
	cx, cy, cp float64
}

func newMoll(system *core.System, p float64) *Moll {
	op := &Moll{}
	op.System = system
	p2 := p + p
	sp := math.Sin(p)
	r := math.Sqrt(2 * math.Pi * sp / (p2 + math.Sin(p2)))
	op.cx = 2 * r / math.Pi
	op.cy = r / sp
	op.cp = p2 + math.Sin(p2)
	return op
}

// NewMoll returns a new Mollweide projection
func NewMoll(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	return newMoll(system, math.Pi/2), nil
}

// NewWag4 returns a new Wagner IV projection
func NewWag4(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	return newMoll(system, math.Pi/3), nil
}

// NewWag5 returns a new Wagner V projection
func NewWag5(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Moll{cx: 0.90977, cy: 1.65014, cp: 3.00896}
	op.System = system
	return op, nil
}

// Fwd goes forward
func (op *Moll) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	k := op.cp * math.Sin(lp.Phi)
	i := 30
	for ; i > 0; i-- {
		V := (lp.Phi + math.Sin(lp.Phi) - k) / (1 + math.Cos(lp.Phi))
		lp.Phi -= V
		if math.Abs(V) < 1e-7 {
			break
		}
	}
	if i == 0 {
		lp.Phi = math.Copysign(math.Pi/2, lp.Phi)
	} else {
		lp.Phi *= 0.5
	}
	return core.CoordXY{X: op.cx * lp.Lam * math.Cos(lp.Phi), Y: op.cy * math.Sin(lp.Phi)}, nil
}

// Inv goes backward
func (op *Moll) Inv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	lp.Phi, _ = aasin(xy.Y / op.cy)
	lp.Lam = xy.X / (op.cx * math.Cos(lp.Phi))
	if math.Abs(lp.Lam) >= math.Pi {
		return lp, errOutsideDomain
	}
	lp.Phi += lp.Phi
	lp.Phi, _ = aasin((lp.Phi + math.Sin(lp.Phi)) / op.cp)
	return lp, nil
}
