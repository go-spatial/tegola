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
	core.RegisterConvertLPToXY("krovak",
		"Krovak",
		"\n\tPCyl, Ell",
		NewKrovak,
	)
	core.RegisterConvertLPToXY("mod_krovak",
		"Modified Krovak",
		"\n\tPCyl, Ell",
		NewModKrovak,
	)
}

// Krovak implements core.IAlgorithm for the Krovak projection and its
// modified form (EPSG "Krovak Modified"). As in current PROJ the output is
// easting, northing (negated southing, westing) unless +czech is given;
// the EPSG south-west orientated variants add +axis=swu.
type Krovak struct {
	core.Operation
	alpha, k, n, rho0, ad float64
	eastingNorthing       bool
	modified              bool
}

// NewKrovak returns a new Krovak
func NewKrovak(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	return newKrovak(system, false)
}

// NewModKrovak returns a new Krovak, modified
func NewModKrovak(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	return newKrovak(system, true)
}

const (
	krovakEPS     = 1e-15
	krovakUQ      = 1.04216856380474 /* DU(2, 59, 42, 42.69689) */
	krovakS0      = 1.37008346281555 /* Latitude of pseudo standard parallel 78deg 30'00" N */
	krovakMaxIter = 100

	modKrovakX0  = 1089000.0
	modKrovakY0  = 654000.0
	modKrovakC1  = 2.946529277e-02
	modKrovakC2  = 2.515965696e-02
	modKrovakC3  = 1.193845912e-07
	modKrovakC4  = -4.668270147e-07
	modKrovakC5  = 9.233980362e-12
	modKrovakC6  = 1.523735715e-12
	modKrovakC7  = 1.696780024e-18
	modKrovakC8  = 4.408314235e-18
	modKrovakC9  = -8.331083518e-24
	modKrovakC10 = -3.689471323e-24
)

func newKrovak(P *core.System, modified bool) (core.IAlgorithm, error) {
	op := &Krovak{modified: modified, eastingNorthing: true}
	op.System = P
	ps := P.ProjString

	/* we want Bessel as fixed ellipsoid (for the projection; the datum
	   keeps the ellipsoid as given) */
	PE := P.Ellipsoid
	PE.A = 6377397.155
	PE.Ra = 1 / PE.A
	PE.Es = 0.006674372230614
	PE.E = math.Sqrt(PE.Es)
	PE.OneEs = 1 - PE.Es
	PE.ROneEs = 1 / PE.OneEs

	/* if latitude of projection center is not set, use 49d30'N */
	if !ps.ContainsKey("lat_0") {
		P.Phi0 = 0.863937979737193
	}
	/* if center long is not set use 42d30'E of Ferro - 17d40' for Ferro */
	if !ps.ContainsKey("lon_0") {
		P.Lam0 = 0.7417649320975901 - 0.308341501185665
	}
	/* if scale not set default to 0.9999 */
	if !ps.ContainsKey("k") && !ps.ContainsKey("k_0") {
		P.K0 = 0.9999
	}
	if ps.ContainsKey("czech") {
		op.eastingNorthing = false
	}

	e, es := PE.E, PE.Es
	op.alpha = math.Sqrt(1. + (es*math.Pow(math.Cos(P.Phi0), 4))/(1.-es))
	u0 := math.Asin(math.Sin(P.Phi0) / op.alpha)
	g := math.Pow((1.+e*math.Sin(P.Phi0))/(1.-e*math.Sin(P.Phi0)), op.alpha*e/2.)
	t := math.Tan(P.Phi0/2. + math.Pi/4)
	if t == 0.0 {
		return nil, merror.New(merror.InvalidArg+": %s", "lat_0")
	}
	op.k = math.Tan(u0/2.+math.Pi/4) / math.Pow(t, op.alpha) * g
	n0 := math.Sqrt(1.-es) / (1. - es*math.Pow(math.Sin(P.Phi0), 2))
	op.n = math.Sin(krovakS0)
	op.rho0 = P.K0 * n0 / math.Tan(krovakS0)
	op.ad = math.Pi/2 - krovakUQ
	return op, nil
}

func modKrovakDxDy(Xr, Yr float64) (dX, dY float64) {
	Xr2 := Xr * Xr
	Yr2 := Yr * Yr
	Xr4 := Xr2 * Xr2
	Yr4 := Yr2 * Yr2
	dX = modKrovakC1 + modKrovakC3*Xr - modKrovakC4*Yr - 2*modKrovakC6*Xr*Yr +
		modKrovakC5*(Xr2-Yr2) + modKrovakC7*Xr*(Xr2-3*Yr2) - modKrovakC8*Yr*(3*Xr2-Yr2) +
		4*modKrovakC9*Xr*Yr*(Xr2-Yr2) + modKrovakC10*(Xr4+Yr4-6*Xr2*Yr2)
	dY = modKrovakC2 + modKrovakC3*Yr + modKrovakC4*Xr + 2*modKrovakC5*Xr*Yr +
		modKrovakC6*(Xr2-Yr2) + modKrovakC8*Xr*(Xr2-3*Yr2) + modKrovakC7*Yr*(3*Xr2-Yr2) -
		4*modKrovakC10*Xr*Yr*(Xr2-Yr2) + modKrovakC9*(Xr4+Yr4-6*Xr2*Yr2)
	return dX, dY
}

// Fwd goes forward
func (op *Krovak) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	P := op.System
	e := P.Ellipsoid.E
	a := P.Ellipsoid.A
	var xy core.CoordXY

	gfi := math.Pow((1.+e*math.Sin(lp.Phi))/(1.-e*math.Sin(lp.Phi)), op.alpha*e/2.)
	u := 2. * (math.Atan(op.k*math.Pow(math.Tan(lp.Phi/2.+math.Pi/4), op.alpha)/gfi) - math.Pi/4)
	deltav := -lp.Lam * op.alpha
	s := math.Asin(math.Cos(op.ad)*math.Sin(u) + math.Sin(op.ad)*math.Cos(u)*math.Cos(deltav))
	cosS := math.Cos(s)
	if cosS < 1e-12 {
		return xy, nil
	}
	d := math.Asin(math.Cos(u) * math.Sin(deltav) / cosS)
	eps := op.n * d
	rho := op.rho0 * math.Pow(math.Tan(krovakS0/2.+math.Pi/4), op.n) /
		math.Pow(math.Tan(s/2.+math.Pi/4), op.n)
	xy.X = rho * math.Cos(eps)
	xy.Y = rho * math.Sin(eps)
	if op.modified {
		dX, dY := modKrovakDxDy(xy.X*a-modKrovakX0, xy.Y*a-modKrovakY0)
		xy.X -= dX / a
		xy.Y -= dY / a
	}
	xy.X, xy.Y = xy.Y, xy.X
	if op.eastingNorthing {
		xy.X = -xy.X - 2*P.X0/a
		xy.Y = -xy.Y - 2*P.Y0/a
	}
	return xy, nil
}

// Inv goes backward
func (op *Krovak) Inv(xy core.CoordXY) (core.CoordLP, error) {
	P := op.System
	e := P.Ellipsoid.E
	a := P.Ellipsoid.A
	var lp core.CoordLP

	if op.eastingNorthing {
		xy.Y = -xy.Y - 2*P.X0/a
		xy.X = -xy.X - 2*P.Y0/a
	}
	xy.X, xy.Y = xy.Y, xy.X
	if op.modified {
		dX, dY := modKrovakDxDy(xy.X*a-modKrovakX0, xy.Y*a-modKrovakY0)
		xy.X += dX / a
		xy.Y += dY / a
	}
	rho := math.Sqrt(xy.X*xy.X + xy.Y*xy.Y)
	eps := math.Atan2(xy.Y, xy.X)
	d := eps / math.Sin(krovakS0)
	s := math.Pi / 2
	if rho != 0.0 {
		s = 2. * (math.Atan(math.Pow(op.rho0/rho, 1./op.n)*math.Tan(krovakS0/2.+math.Pi/4)) - math.Pi/4)
	}
	u := math.Asin(math.Cos(op.ad)*math.Sin(s) - math.Sin(op.ad)*math.Cos(s)*math.Cos(d))
	deltav := math.Asin(math.Cos(s) * math.Sin(d) / math.Cos(u))
	lp.Lam = -deltav / op.alpha

	fi1 := u
	for i := krovakMaxIter; i > 0; i-- {
		lp.Phi = 2. * (math.Atan(math.Pow(op.k, -1./op.alpha)*
			math.Pow(math.Tan(u/2.+math.Pi/4), 1./op.alpha)*
			math.Pow((1.+e*math.Sin(fi1))/(1.-e*math.Sin(fi1)), e/2.)) - math.Pi/4)
		if math.Abs(fi1-lp.Phi) < krovakEPS {
			return lp, nil
		}
		fi1 = lp.Phi
	}
	return lp, errNoConvergence
}
