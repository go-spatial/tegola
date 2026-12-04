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
	core.RegisterConvertLPToXY("nzmg",
		"New Zealand Map Grid",
		"\n\tfixed Earth",
		NewNzmg,
	)
}

// Nzmg implements core.IAlgorithm for the New Zealand Map Grid.
type Nzmg struct {
	core.Operation
}

// NewNzmg returns a new Nzmg
func NewNzmg(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Nzmg{}
	op.System = system
	P := system
	/* force to International major axis */
	P.Ellipsoid.A = 6378388.0
	P.Ellipsoid.Ra = 1. / P.Ellipsoid.A
	P.Lam0 = 173. * math.Pi / 180
	P.Phi0 = -41. * math.Pi / 180
	P.X0 = 2510000.
	P.Y0 = 6023150.
	return op, nil
}

const (
	nzmgEpsln     = 1e-10
	nzmgSec5ToRad = 0.4848136811095359935899141023
	nzmgRadToSec5 = 2.062648062470963551564733573
)

var nzmgBf = [...]complex128{
	complex(.7557853228, 0.0), complex(.249204646, 0.003371507),
	complex(-.001541739, 0.041058560), complex(-.10162907, 0.01727609),
	complex(-.26623489, -0.36249218), complex(-.6870983, -1.1651967),
}

var nzmgTpsi = [...]float64{.6399175073, -.1358797613, .063294409, -.02526853, .0117879,
	-.0055161, .0026906, -.001333, .00067, -.00034}

var nzmgTphi = [...]float64{1.5627014243, .5185406398, -.03333098,
	-.1052906, -.0368594, .007317, .01220, .00394, -.0013}

// zpoly1 evaluates the complex polynomial z (C[0] + z (C[1] + ...)), as
// PROJ's pj_zpoly1.
func zpoly1(z complex128, C []complex128) complex128 {
	n := len(C) - 1
	a := C[n]
	for n--; n >= 0; n-- {
		a = C[n] + z*a
	}
	return z * a
}

// zpolyd1 is zpoly1 and its derivative.
func zpolyd1(z complex128, C []complex128) (complex128, complex128) {
	n := len(C) - 1
	a := C[n]
	b := a
	for k := n - 1; k >= 0; k-- {
		if k < n-1 {
			b = a + z*b
		}
		a = C[k] + z*a
	}
	b = a + z*b
	return z * a, b
}

// Fwd goes forward
func (op *Nzmg) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	phi := (lp.Phi - op.System.Phi0) * nzmgRadToSec5
	i := len(nzmgTpsi) - 1
	r := nzmgTpsi[i]
	for i > 0 {
		i--
		r = nzmgTpsi[i] + phi*r
	}
	r *= phi
	p := zpoly1(complex(r, lp.Lam), nzmgBf[:])
	return core.CoordXY{X: imag(p), Y: real(p)}, nil
}

// Inv goes backward
func (op *Nzmg) Inv(xy core.CoordXY) (core.CoordLP, error) {
	target := complex(xy.Y, xy.X)
	p := target
	for nn := 20; nn > 0; nn-- {
		f, fp := zpolyd1(p, nzmgBf[:])
		dp := -(f - target) / fp
		p += dp
		if math.Abs(real(dp))+math.Abs(imag(dp)) <= nzmgEpsln {
			i := len(nzmgTphi) - 1
			phi := nzmgTphi[i]
			for i > 0 {
				i--
				phi = nzmgTphi[i] + real(p)*phi
			}
			return core.CoordLP{
				Lam: imag(p),
				Phi: op.System.Phi0 + real(p)*phi*nzmgSec5ToRad,
			}, nil
		}
	}
	return core.CoordLP{}, errNoConvergence
}
