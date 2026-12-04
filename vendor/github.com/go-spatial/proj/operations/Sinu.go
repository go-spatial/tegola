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
	core.RegisterConvertLPToXY("sinu",
		"Sinusoidal (Sanson-Flamsteed)",
		"\n\tPCyl, Sph&Ell",
		NewSinu,
	)
	core.RegisterConvertLPToXY("eck6",
		"Eckert VI",
		"\n\tPCyl, Sph",
		NewEck6,
	)
	core.RegisterConvertLPToXY("mbtfps",
		"McBryde-Thomas Flat-Polar Sinusoidal",
		"\n\tPCyl, Sph",
		NewMbtfps,
	)
	core.RegisterConvertLPToXY("gn_sinu",
		"General Sinusoidal Series",
		"\n\tPCyl, Sph\n\tm= n=",
		NewGnSinu,
	)
}

// GnSinu implements core.IAlgorithm for the sinusoidal family: sinu
// (spherical and ellipsoidal), eck6, mbtfps and gn_sinu. All but the
// ellipsoidal sinu use spherical formulas on the major axis.
type GnSinu struct {
	core.Operation
	en           []float64 // ellipsoidal sinu
	m, n, cx, cy float64
}

// NewSinu returns a new sinusoidal projection
func NewSinu(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &GnSinu{}
	op.System = system
	if es := system.Ellipsoid.Es; es != 0 {
		op.en = support.Enfn(es)
		return op, nil
	}
	op.setup(0, 1)
	return op, nil
}

// NewEck6 returns a new Eckert VI projection
func NewEck6(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &GnSinu{}
	op.System = system
	op.setup(1, 2.570796326794896619231321691)
	return op, nil
}

// NewMbtfps returns a new McBryde-Thomas flat-polar sinusoidal projection
func NewMbtfps(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &GnSinu{}
	op.System = system
	op.setup(0.5, 1.785398163397448309615660845)
	return op, nil
}

// NewGnSinu returns a new general sinusoidal projection (+m, +n)
func NewGnSinu(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	n, okN := getFloat(system.ProjString, "n")
	m, okM := getFloat(system.ProjString, "m")
	if !okN || !okM || n <= 0 || m < 0 {
		return nil, merror.New(merror.InvalidArg+": %s", "m and n")
	}
	op := &GnSinu{}
	op.System = system
	op.setup(m, n)
	return op, nil
}

func (op *GnSinu) setup(m, n float64) {
	op.m, op.n = m, n
	op.cy = math.Sqrt((m + 1) / n)
	op.cx = op.cy / (m + 1)
}

const (
	gnSinuMaxIter = 8
	gnSinuLoopTol = 1e-7
)

// Fwd goes forward
func (op *GnSinu) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	if op.en != nil {
		s, c := math.Sincos(lp.Phi)
		return core.CoordXY{
			X: lp.Lam * c / math.Sqrt(1-op.System.Ellipsoid.Es*s*s),
			Y: support.Mlfn(lp.Phi, s, c, op.en),
		}, nil
	}
	if op.m == 0 {
		if op.n != 1 {
			lp.Phi, _ = aasin(op.n * math.Sin(lp.Phi))
		}
	} else {
		k := op.n * math.Sin(lp.Phi)
		i := gnSinuMaxIter
		for ; i > 0; i-- {
			V := (op.m*lp.Phi + math.Sin(lp.Phi) - k) / (op.m + math.Cos(lp.Phi))
			lp.Phi -= V
			if math.Abs(V) < gnSinuLoopTol {
				break
			}
		}
		if i == 0 {
			return core.CoordXY{}, errOutsideDomain
		}
	}
	return core.CoordXY{X: op.cx * lp.Lam * (op.m + math.Cos(lp.Phi)), Y: op.cy * lp.Phi}, nil
}

// Inv goes backward
func (op *GnSinu) Inv(xy core.CoordXY) (core.CoordLP, error) {
	var lp core.CoordLP
	if op.en != nil {
		es := op.System.Ellipsoid.Es
		phi, err := support.InvMlfn(xy.Y, es, op.en)
		if err != nil {
			return lp, err
		}
		lp.Phi = phi
		s := math.Abs(phi)
		switch {
		case s < math.Pi/2:
			sp := math.Sin(phi)
			lp.Lam = xy.X * math.Sqrt(1-es*sp*sp) / math.Cos(phi)
		case s-1e-10 < math.Pi/2:
			lp.Lam = 0
		default:
			return lp, errOutsideDomain
		}
		return lp, nil
	}
	y := xy.Y / op.cy
	switch {
	case op.m != 0:
		lp.Phi, _ = aasin((op.m*y + math.Sin(y)) / op.n)
	case op.n != 1:
		lp.Phi, _ = aasin(math.Sin(y) / op.n)
	default:
		lp.Phi = y
	}
	lp.Lam = xy.X / (op.cx * (op.m + math.Cos(y)))
	return lp, nil
}
