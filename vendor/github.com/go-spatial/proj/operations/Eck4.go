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
	core.RegisterConvertLPToXY("eck4",
		"Eckert IV",
		"\n\tPCyl, Sph",
		NewEck4,
	)
	core.RegisterConvertLPToXY("mill",
		"Miller Cylindrical",
		"\n\tCyl, Sph",
		NewMill,
	)
}

// Eck4 implements core.IAlgorithm for Eckert IV (spherical formulas on
// the major axis).
type Eck4 struct {
	core.Operation
}

// NewEck4 returns a new Eckert IV projection
func NewEck4(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Eck4{}
	op.System = system
	return op, nil
}

const (
	eck4Cx  = .42223820031577120149
	eck4Cy  = 1.32650042817700232218
	eck4RCy = .75386330736002178205
	eck4Cp  = 3.57079632679489661922
	eck4RCp = .28004957675577868795
)

// Fwd goes forward
func (op *Eck4) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	p := eck4Cp * math.Sin(lp.Phi)
	V := lp.Phi * lp.Phi
	theta := lp.Phi * (0.895168 + V*(0.0218849+V*0.00826809))
	i := 6
	for ; i > 0; i-- {
		s, c := math.Sincos(theta)
		V = (theta + s*(c+2) - p) / (1 + c*(c+2) - s*s)
		theta -= V
		if math.Abs(V) < 1e-7 {
			break
		}
	}
	if i == 0 {
		return core.CoordXY{X: eck4Cx * lp.Lam, Y: math.Copysign(eck4Cy, theta)}, nil
	}
	return core.CoordXY{X: eck4Cx * lp.Lam * (1 + math.Cos(theta)), Y: eck4Cy * math.Sin(theta)}, nil
}

// Inv goes backward
func (op *Eck4) Inv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	sinTheta := xy.Y * eck4RCy
	if d := 1 - math.Abs(sinTheta); d >= 0 && d <= 1e-12 {
		lp.Lam = xy.X / eck4Cx
		lp.Phi = math.Copysign(math.Pi/2, sinTheta)
	} else {
		theta, _ := aasin(sinTheta)
		cosTheta := math.Cos(theta)
		lp.Lam = xy.X / (eck4Cx * (1 + cosTheta))
		lp.Phi, _ = aasin((theta + sinTheta*(cosTheta+2)) * eck4RCp)
	}
	if !op.System.Over {
		if d := math.Abs(lp.Lam) - math.Pi; d > 0 {
			if d > 1e-10 {
				return lp, errOutsideDomain
			}
			lp.Lam = math.Copysign(math.Pi, lp.Lam)
		}
	}
	return lp, nil
}

// Mill implements core.IAlgorithm for the Miller cylindrical projection
// (spherical formulas on the major axis).
type Mill struct {
	core.Operation
}

// NewMill returns a new Miller cylindrical projection
func NewMill(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Mill{}
	op.System = system
	return op, nil
}

// Fwd goes forward
func (op *Mill) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	return core.CoordXY{X: lp.Lam, Y: math.Log(math.Tan(math.Pi/4+lp.Phi*.4)) * 1.25}, nil
}

// Inv goes backward
func (op *Mill) Inv(xy core.CoordXY) (core.CoordLP, error) {
	return core.CoordLP{Lam: xy.X, Phi: 2.5 * (math.Atan(math.Exp(.8*xy.Y)) - math.Pi/4)}, nil
}
