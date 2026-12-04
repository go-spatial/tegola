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
	core.RegisterConvertLPToXY("omerc",
		"Oblique Mercator",
		"\n\tCyl, Sph&Ell no_rot\n\talpha= [gamma=] [no_off] lonc= or\n\t lon_1= lat_1= lon_2= lat_2=",
		NewOmerc,
	)
}

// Omerc implements core.IAlgorithm for the Hotine Oblique Mercator.
//
// EPSG variant A (natural origin) is +no_uoff; variant B (centre of
// projection) has the u offset. Both take +alpha (azimuth of the centre
// line) and/or +gamma (rectified grid angle) with +lonc.
type Omerc struct {
	core.Operation
	A, B, E, AB, ArB, BrA, rB float64
	singam, cosgam            float64
	sinrot, cosrot            float64
	vPoleN, vPoleS, u0        float64
	noRot                     bool
}

// NewOmerc returns a new Omerc
func NewOmerc(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Omerc{}
	op.System = system
	if err := op.setup(); err != nil {
		return nil, err
	}
	return op, nil
}

const omercTol = 1.e-7

func (op *Omerc) setup() error {
	P := op.System
	PE := P.Ellipsoid
	ps := P.ProjString

	var (
		con, cosph0, D, F, H, L, sinph0, p, J float64
		gamma, gamma0, lamc, lam1, lam2       float64
		phi1, phi2, alphaC                    float64
		noOff                                 bool
	)

	op.noRot = getBool(ps, "no_rot")
	alp := ps.ContainsKey("alpha")
	if alp {
		alphaC, _ = getAngle(ps, "alpha")
	}
	gam := ps.ContainsKey("gamma")
	if gam {
		gamma, _ = getAngle(ps, "gamma")
	}
	if alp || gam {
		lamc, _ = getAngle(ps, "lonc")
		/* no_off for libproj4 compatibility, no_uoff for backward compatibility */
		noOff = ps.ContainsKey("no_off") || ps.ContainsKey("no_uoff")
	} else {
		lam1, _ = getAngle(ps, "lon_1")
		phi1, _ = getAngle(ps, "lat_1")
		lam2, _ = getAngle(ps, "lon_2")
		phi2, _ = getAngle(ps, "lat_2")
		con = math.Abs(phi1)
		if math.Abs(phi1) > support.PiOverTwo-omercTol ||
			math.Abs(phi2) > support.PiOverTwo-omercTol ||
			math.Abs(phi1-phi2) <= omercTol ||
			con <= omercTol ||
			math.Abs(math.Abs(P.Phi0)-support.PiOverTwo) <= omercTol {
			return merror.New(merror.InvalidArg+": %s", "lat_0, lat_1 or lat_2")
		}
	}

	com := math.Sqrt(PE.OneEs)
	if math.Abs(P.Phi0) > eps10 {
		sinph0, cosph0 = math.Sincos(P.Phi0)
		con = 1. - PE.Es*sinph0*sinph0
		op.B = cosph0 * cosph0
		op.B = math.Sqrt(1. + PE.Es*op.B*op.B/PE.OneEs)
		op.A = op.B * P.K0 * com / con
		D = op.B * com / (cosph0 * math.Sqrt(con))
		F = D*D - 1.
		if F <= 0. {
			F = 0.
		} else {
			F = math.Sqrt(F)
			if P.Phi0 < 0. {
				F = -F
			}
		}
		F += D
		op.E = F
		op.E *= math.Pow(support.Tsfn(P.Phi0, sinph0, PE.E), op.B)
	} else {
		op.B = 1. / com
		op.A = P.K0
		op.E, D, F = 1., 1., 1.
	}

	if alp || gam {
		if alp {
			gamma0 = support.Aasin(math.Sin(alphaC) / D)
			if !gam {
				gamma = alphaC
			}
		} else {
			gamma0 = gamma
			s := D * math.Sin(gamma0)
			if math.Abs(s) > 1+1e-14 {
				return merror.New(merror.InvalidArg+": %s", "gamma")
			}
			alphaC = support.Aasin(s)
		}
		if math.Abs(math.Abs(P.Phi0)-support.PiOverTwo) <= omercTol {
			return merror.New(merror.InvalidArg+": %s", "lat_0")
		}
		P.Lam0 = lamc - support.Aasin(.5*(F-1./F)*math.Tan(gamma0))/op.B
	} else {
		H = math.Pow(support.Tsfn(phi1, math.Sin(phi1), PE.E), op.B)
		L = math.Pow(support.Tsfn(phi2, math.Sin(phi2), PE.E), op.B)
		F = op.E / H
		p = (L - H) / (L + H)
		if p == 0 {
			return merror.New(merror.InvalidArg+": %s", "eccentricity")
		}
		J = op.E * op.E
		J = (J - L*H) / (J + L*H)
		if con = lam1 - lam2; con < -math.Pi {
			lam2 -= support.TwoPi
		} else if con > math.Pi {
			lam2 += support.TwoPi
		}
		P.Lam0 = support.Adjlon(.5*(lam1+lam2) -
			math.Atan(J*math.Tan(.5*op.B*(lam1-lam2))/p)/op.B)
		denom := F - 1./F
		if denom == 0 {
			return merror.New(merror.InvalidArg+": %s", "eccentricity")
		}
		gamma0 = math.Atan(2. * math.Sin(op.B*support.Adjlon(lam1-P.Lam0)) / denom)
		alphaC = support.Aasin(D * math.Sin(gamma0))
		gamma = alphaC
	}

	op.singam, op.cosgam = math.Sincos(gamma0)
	op.sinrot, op.cosrot = math.Sincos(gamma)
	op.rB = 1. / op.B
	op.ArB = op.A * op.rB
	op.BrA = 1. / op.ArB
	op.AB = op.A * op.B
	if noOff {
		op.u0 = 0
	} else {
		op.u0 = math.Abs(op.ArB * math.Atan(math.Sqrt(D*D-1.)/math.Cos(alphaC)))
		if P.Phi0 < 0. {
			op.u0 = -op.u0
		}
	}
	F = 0.5 * gamma0
	op.vPoleN = op.ArB * math.Log(math.Tan(support.PiOverFour-F))
	op.vPoleS = op.ArB * math.Log(math.Tan(support.PiOverFour+F))
	return nil
}

// Fwd goes forward
func (op *Omerc) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	var u, v float64

	if math.Abs(math.Abs(lp.Phi)-support.PiOverTwo) > eps10 {
		W := op.E / math.Pow(support.Tsfn(lp.Phi, math.Sin(lp.Phi), op.System.Ellipsoid.E), op.B)
		oneDivW := 1. / W
		S := .5 * (W - oneDivW)
		T := .5 * (W + oneDivW)
		V := math.Sin(op.B * lp.Lam)
		U := (S*op.singam - V*op.cosgam) / T
		if math.Abs(math.Abs(U)-1.0) < eps10 {
			return core.CoordXY{}, errOutsideDomain
		}
		v = 0.5 * op.ArB * math.Log((1.-U)/(1.+U))
		temp := math.Cos(op.B * lp.Lam)
		if math.Abs(temp) < omercTol {
			u = op.A * lp.Lam
		} else {
			u = op.ArB * math.Atan2(S*op.cosgam+V*op.singam, temp)
		}
	} else {
		if lp.Phi > 0 {
			v = op.vPoleN
		} else {
			v = op.vPoleS
		}
		u = op.ArB * lp.Phi
	}

	if op.noRot {
		return core.CoordXY{X: u, Y: v}, nil
	}
	u -= op.u0
	return core.CoordXY{
		X: v*op.cosrot + u*op.sinrot,
		Y: u*op.cosrot - v*op.sinrot,
	}, nil
}

// Inv goes backward
func (op *Omerc) Inv(xy core.CoordXY) (core.CoordLP, error) {
	var u, v float64
	var lp core.CoordLP

	if op.noRot {
		v = xy.Y
		u = xy.X
	} else {
		v = xy.X*op.cosrot - xy.Y*op.sinrot
		u = xy.Y*op.cosrot + xy.X*op.sinrot + op.u0
	}
	Qp := math.Exp(-op.BrA * v)
	if Qp == 0 {
		return lp, errOutsideDomain
	}
	Sp := .5 * (Qp - 1./Qp)
	Tp := .5 * (Qp + 1./Qp)
	Vp := math.Sin(op.BrA * u)
	Up := (Vp*op.cosgam + Sp*op.singam) / Tp
	if math.Abs(math.Abs(Up)-1.) < eps10 {
		lp.Lam = 0.
		if Up < 0. {
			lp.Phi = -support.PiOverTwo
		} else {
			lp.Phi = support.PiOverTwo
		}
		return lp, nil
	}
	t := op.E / math.Sqrt((1.+Up)/(1.-Up))
	phi, err := support.Phi2(math.Pow(t, 1./op.B), op.System.Ellipsoid.E)
	if err != nil {
		return lp, errOutsideDomain
	}
	lp.Phi = phi
	lp.Lam = -op.rB * math.Atan2(Sp*op.cosgam-Vp*op.singam, math.Cos(op.BrA*u))
	return lp, nil
}
