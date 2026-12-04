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
)

func init() {
	core.RegisterConvertLPToXY("aitoff",
		"Aitoff",
		"\n\tMisc Sph",
		NewAitoff,
	)
	core.RegisterConvertLPToXY("wintri",
		"Winkel Tripel",
		"\n\tMisc Sph\n\tlat_1",
		NewWintri,
	)
}

// Aitoff implements core.IAlgorithm for Aitoff and Winkel Tripel
// (spherical formulas on the major axis).
type Aitoff struct {
	core.Operation
	wintri  bool
	cosphi1 float64
}

// NewAitoff returns a new Aitoff projection
func NewAitoff(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Aitoff{}
	op.System = system
	return op, nil
}

// NewWintri returns a new Winkel Tripel projection
func NewWintri(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Aitoff{wintri: true, cosphi1: 0.636619772367581343} // 50d28' or acos(2/pi)
	op.System = system
	if lat1, ok := getAngle(system.ProjString, "lat_1"); ok {
		op.cosphi1 = math.Cos(lat1)
		if op.cosphi1 == 0 {
			return nil, merror.New(merror.InvalidArg+": %s", "lat_1")
		}
	}
	return op, nil
}

// Fwd goes forward
func (op *Aitoff) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	sinHalfLam, cosHalfLam := math.Sincos(0.5 * lp.Lam)
	sinPhi, cosPhi := math.Sincos(lp.Phi)
	sinAlpha := math.Hypot(cosPhi*sinHalfLam, sinPhi)
	A := 1.0
	if sinAlpha != 0 {
		A = math.Atan2(sinAlpha, cosPhi*cosHalfLam) / sinAlpha
	}
	xy := core.CoordXY{X: 2 * cosPhi * sinHalfLam * A, Y: sinPhi * A}
	if op.wintri {
		xy.X = (xy.X + lp.Lam*op.cosphi1) * 0.5
		xy.Y = (xy.Y + lp.Phi) * 0.5
	}
	return xy, nil
}

// Inv goes backward
func (op *Aitoff) Inv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	if !op.wintri {
		halfX := 0.5 * xy.X
		alpha := math.Hypot(halfX, xy.Y)
		sinAlpha, cosAlpha := math.Sincos(alpha)
		if alpha > math.Pi || sinAlpha < 0 {
			return lp, errOutsideDomain
		}
		if alpha == 0 {
			lp.Phi = xy.Y
		} else {
			lp.Phi = math.Asin((xy.Y / alpha) * sinAlpha)
		}
		lp.Lam = 2 * math.Atan2(halfX*sinAlpha, alpha*cosAlpha)
		return lp, nil
	}

	const (
		maxIter  = 10
		maxRound = 20
		epsilon  = 1e-12
	)
	if math.Abs(xy.X) < epsilon && math.Abs(xy.Y) < epsilon {
		return lp, nil
	}
	lp.Phi, lp.Lam = xy.Y, xy.X
	iter, round := 0, 0
	for {
		iter = 0
		for {
			sl, cl := math.Sincos(lp.Lam * 0.5)
			sp, cp := math.Sincos(lp.Phi)
			D := cp * cl
			C := 1 - D*D
			denom := math.Pow(C, 1.5)
			if denom == 0 {
				return lp, errOutsideDomain
			}
			D = math.Acos(D) / denom
			f1 := 2 * D * C * cp * sl
			f2 := D * C * sp
			f1p := 2 * (sl*cl*sp*cp/C - D*sp*sl)
			f1l := cp*cp*sl*sl/C + D*cp*cl*sp*sp
			f2p := sp*sp*cl/C + D*sl*sl*cp
			f2l := 0.5 * (sp*cp*sl/C - D*sp*cp*cp*sl*cl)
			f1 = 0.5 * (f1 + lp.Lam*op.cosphi1)
			f2 = 0.5 * (f2 + lp.Phi)
			f1p *= 0.5
			f1l = 0.5 * (f1l + op.cosphi1)
			f2p = 0.5 * (f2p + 1)
			f2l *= 0.5
			f1 -= xy.X
			f2 -= xy.Y
			dp := f1p*f2l - f2p*f1l
			dl := (f2*f1p - f1*f2p) / dp
			dp = (f1*f2l - f2*f1l) / dp
			dl = math.Mod(dl, math.Pi)
			lp.Phi -= dp
			lp.Lam -= dl
			if !((math.Abs(dp) > epsilon || math.Abs(dl) > epsilon) && iter < maxIter) {
				break
			}
			iter++
		}
		if lp.Phi > math.Pi/2 {
			lp.Phi -= 2 * (lp.Phi - math.Pi/2)
		}
		if lp.Phi < -math.Pi/2 {
			lp.Phi -= 2 * (lp.Phi + math.Pi/2)
		}
		var x, y float64
		C := 0.5 * lp.Lam
		if D := math.Acos(math.Cos(lp.Phi) * math.Cos(C)); D != 0 {
			y = 1 / math.Sin(D)
			x = 2 * D * math.Cos(lp.Phi) * math.Sin(C) * y
			y *= D * math.Sin(lp.Phi)
		}
		x = (x + lp.Lam*op.cosphi1) * 0.5
		y = (y + lp.Phi) * 0.5
		if !((math.Abs(xy.X-x) > epsilon || math.Abs(xy.Y-y) > epsilon) && round < maxRound) {
			break
		}
		round++
	}
	if iter == maxIter && round == maxRound {
		return lp, errNoConvergence
	}
	return lp, nil
}
