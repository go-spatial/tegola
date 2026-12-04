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
	core.RegisterConvertLPToXY("tmerc",
		"Transverse Mercator",
		"\n\tCyl, Sph&Ell\n\tapprox",
		NewTmerc,
	)
}

// Tmerc implements core.IAlgorithm for the Transverse Mercator.
//
// As in PROJ 6 and later, the ellipsoidal form uses the exact
// Poder/Engsager algorithm (the same as etmerc) unless +approx or
// +algo=evenden_snyder asks for the Evenden/Snyder series. The spherical
// form always uses the closed Evenden/Snyder formulas.
type Tmerc struct {
	core.Operation

	exact *EtMerc // set when the exact algorithm is used

	sphere bool
	esp    float64
	ml0    float64
	en     []float64
}

// NewTmerc returns a new Tmerc
func NewTmerc(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	approx, err := tmercWantsApprox(system)
	if err != nil {
		return nil, err
	}
	if !approx && system.Ellipsoid.Es != 0.0 {
		exact := &EtMerc{}
		exact.System = system
		if err := exact.setup(system); err != nil {
			return nil, err
		}
		op := &Tmerc{exact: exact}
		op.System = system
		return op, nil
	}
	return newTmercApprox(system), nil
}

func tmercWantsApprox(sys *core.System) (bool, error) {
	if getBool(sys.ProjString, "approx") {
		return true, nil
	}
	algo, ok := sys.ProjString.GetAsString("algo")
	if !ok {
		return false, nil
	}
	switch algo {
	case "evenden_snyder":
		return true, nil
	case "poder_engsager", "auto":
		// "auto" picks between the two by distance from the central
		// meridian in PROJ; the exact algorithm is right everywhere.
		return false, nil
	}
	return false, merror.New(merror.InvalidArg+": %s", "algo="+algo)
}

// newTmercApprox sets up the Evenden/Snyder form.
func newTmercApprox(sys *core.System) *Tmerc {
	op := &Tmerc{}
	op.System = sys
	PE := sys.Ellipsoid
	if PE.Es != 0.0 {
		op.en = support.Enfn(PE.Es)
		op.ml0 = support.Mlfn(sys.Phi0, math.Sin(sys.Phi0), math.Cos(sys.Phi0), op.en)
		op.esp = PE.Es / (1. - PE.Es)
	} else {
		op.sphere = true
		op.esp = sys.K0
		op.ml0 = .5 * op.esp
	}
	return op
}

const (
	tmFC1 = 1.
	tmFC2 = .5
	tmFC3 = .16666666666666666666
	tmFC4 = .08333333333333333333
	tmFC5 = .05
	tmFC6 = .03333333333333333333
	tmFC7 = .02380952380952380952
	tmFC8 = .01785714285714285714
)

// Fwd goes forward
func (op *Tmerc) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	switch {
	case op.exact != nil:
		return op.exact.Fwd(lp)
	case op.sphere:
		return op.sphericalFwd(lp)
	}
	return op.approxFwd(lp)
}

// Inv goes backward
func (op *Tmerc) Inv(xy core.CoordXY) (core.CoordLP, error) {
	switch {
	case op.exact != nil:
		return op.exact.Inv(xy)
	case op.sphere:
		return op.sphericalInv(xy)
	}
	return op.approxInv(xy)
}

func (op *Tmerc) approxFwd(lp core.CoordLP) (core.CoordXY, error) {
	P := op.System
	es := P.Ellipsoid.Es

	/*
	 * Fail if our longitude is more than 90 degrees from the
	 * central meridian since the results are essentially garbage.
	 */
	if lp.Lam < -support.PiOverTwo || lp.Lam > support.PiOverTwo {
		return core.CoordXY{}, errOutsideDomain
	}

	sinphi, cosphi := math.Sincos(lp.Phi)
	t := 0.
	if math.Abs(cosphi) > 1e-10 {
		t = sinphi / cosphi
	}
	t *= t
	al := cosphi * lp.Lam
	als := al * al
	al /= math.Sqrt(1. - es*sinphi*sinphi)
	n := op.esp * cosphi * cosphi
	var xy core.CoordXY
	xy.X = P.K0 * al * (tmFC1 +
		tmFC3*als*(1.-t+n+
			tmFC5*als*(5.+t*(t-18.)+n*(14.-58.*t)+
				tmFC7*als*(61.+t*(t*(179.-t)-479.)))))
	xy.Y = P.K0 * (support.Mlfn(lp.Phi, sinphi, cosphi, op.en) - op.ml0 +
		sinphi*al*lp.Lam*tmFC2*(1.+
			tmFC4*als*(5.-t+n*(9.+4.*n)+
				tmFC6*als*(61.+t*(t-58.)+n*(270.-330*t)+
					tmFC8*als*(1385.+t*(t*(543.-t)-3111.))))))
	return xy, nil
}

func (op *Tmerc) sphericalFwd(lp core.CoordLP) (core.CoordXY, error) {
	P := op.System
	var xy core.CoordXY

	cosphi := math.Cos(lp.Phi)
	b := cosphi * math.Sin(lp.Lam)
	if math.Abs(math.Abs(b)-1.) <= eps10 {
		return xy, errTolerance
	}

	xy.X = op.ml0 * math.Log((1.+b)/(1.-b))
	if cosphi == 1.0 {
		if lp.Lam < -support.PiOverTwo || lp.Lam > support.PiOverTwo {
			/* Helps to be able to roundtrip |longitudes| > 90 at lat=0 */
			xy.Y = math.Pi
		} else {
			xy.Y = 0
		}
	} else {
		xy.Y = cosphi * math.Cos(lp.Lam) / math.Sqrt(1.-b*b)

		b = math.Abs(xy.Y)
		if b >= 1. {
			if (b - 1.) > eps10 {
				return xy, errTolerance
			}
			xy.Y = 0.
		} else {
			xy.Y = math.Acos(xy.Y)
		}
	}

	if lp.Phi < 0. {
		xy.Y = -xy.Y
	}
	xy.Y = op.esp * (xy.Y - P.Phi0)
	return xy, nil
}

func (op *Tmerc) approxInv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	es := P.Ellipsoid.Es
	var lp core.CoordLP

	phi, err := support.InvMlfn(op.ml0+xy.Y/P.K0, es, op.en)
	if err != nil {
		return lp, errNoConvergence
	}
	lp.Phi = phi
	if math.Abs(lp.Phi) >= support.PiOverTwo {
		if xy.Y < 0. {
			lp.Phi = -support.PiOverTwo
		} else {
			lp.Phi = support.PiOverTwo
		}
		lp.Lam = 0.
		return lp, nil
	}

	sinphi, cosphi := math.Sincos(lp.Phi)
	t := 0.
	if math.Abs(cosphi) > 1e-10 {
		t = sinphi / cosphi
	}
	n := op.esp * cosphi * cosphi
	con := 1. - es*sinphi*sinphi
	d := xy.X * math.Sqrt(con) / P.K0
	con *= t
	t *= t
	ds := d * d
	lp.Phi -= (con * ds / (1. - es)) * tmFC2 * (1. -
		ds*tmFC4*(5.+t*(3.-9.*n)+n*(1.-4*n)-
			ds*tmFC6*(61.+t*(90.-252.*n+45.*t)+46.*n-
				ds*tmFC8*(1385.+t*(3633.+t*(4095.+1575.*t))))))
	lp.Lam = d * (tmFC1 -
		ds*tmFC3*(1.+2.*t+n-
			ds*tmFC5*(5.+t*(28.+24.*t+8.*n)+6.*n-
				ds*tmFC7*(61.+t*(662.+t*(1320.+720.*t)))))) / cosphi
	return lp, nil
}

func (op *Tmerc) sphericalInv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	var lp core.CoordLP

	h := math.Exp(xy.X / op.esp)
	if h == 0 {
		return lp, errOutsideDomain
	}
	g := .5 * (h - 1./h)
	/* D, as in equation 8-8 of USGS "Map Projections - A Working Manual" */
	D := P.Phi0 + xy.Y/op.esp
	h = math.Cos(D)
	lp.Phi = math.Asin(math.Sqrt((1. - h*h) / (1. + g*g)))

	/* Make sure that phi is on the correct hemisphere when false northing is used */
	lp.Phi = math.Copysign(lp.Phi, D)

	if g != 0.0 || h != 0.0 {
		lp.Lam = math.Atan2(g, h)
	}
	return lp, nil
}
