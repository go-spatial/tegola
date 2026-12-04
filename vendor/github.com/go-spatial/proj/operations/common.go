// Copyright (C) 2018, Michael P. Gerlek (Flaxen Consulting)
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package operations

import (
	"math"
	"strconv"
	"strings"

	"github.com/go-spatial/proj/core"
	"github.com/go-spatial/proj/merror"
	"github.com/go-spatial/proj/support"
)

type mode int

const (
	modeNPole mode = 0
	modeSPole      = 1
	modeEquit      = 2
	modeObliq      = 3
)

const tol7 = 1.e-7
const tol10 = 1.0e-10

const eps7 = 1.0e-7
const eps10 = 1.e-10

// Errors returned for a single coordinate. They are package-level values,
// so a coordinate that cannot be converted costs neither an allocation nor
// a log line (merror.New logs).
var (
	errTolerance     error = merror.Error{Message: merror.ToleranceCondition}
	errOutsideDomain error = merror.Error{Message: "coordinate outside the projection domain"}
	errNoConvergence error = merror.Error{Message: "iteration did not converge"}
)

// getAngle returns the value of an angular parameter in radians. The value
// may be decimal degrees or DMS ("30d30'N"), as in PROJ.
func getAngle(ps *support.ProjString, key string) (float64, bool) {
	s, ok := ps.GetAsString(key)
	if !ok || s == "" {
		return 0, false
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f * support.DegToRad, true
	}
	r, err := support.DMSToR(s)
	if err != nil {
		return 0, false
	}
	return r, true
}

// getFloat returns the value of a numeric parameter.
func getFloat(ps *support.ProjString, key string) (float64, bool) {
	return ps.GetAsFloat(key)
}

// getBool reports whether a flag parameter ("+south", "+no_uoff") is set.
// "+flag=false" and "+flag=0" count as not set.
func getBool(ps *support.ProjString, key string) bool {
	s, ok := ps.GetAsString(key)
	if !ok {
		return false
	}
	switch strings.ToLower(s) {
	case "false", "f", "0", "no":
		return false
	}
	return true
}

// genericInverse2D inverts fwd by Newton's method on the 2D Jacobian,
// estimated numerically, starting from lp. It is PROJ's
// pj_generic_inverse_2d.
func genericInverse2D(xy core.CoordXY, fwd func(core.CoordLP) (core.CoordXY, error),
	lp core.CoordLP, deltaXYTolerance float64) (core.CoordLP, error) {

	var derivLamX, derivLamY, derivPhiX, derivPhiY float64
	for i := 0; i < 15; i++ {
		xyApprox, err := fwd(lp)
		if err != nil {
			return lp, err
		}
		deltaX := xyApprox.X - xy.X
		deltaY := xyApprox.Y - xy.Y
		if math.Abs(deltaX) < deltaXYTolerance && math.Abs(deltaY) < deltaXYTolerance {
			return lp, nil
		}
		if i == 0 || math.Abs(deltaX) > 1e-6 || math.Abs(deltaY) > 1e-6 {
			// Compute Jacobian matrix (only if we aren't close to the final
			// result to speed things a bit)
			dLam := 1e-6
			if lp.Lam > 0 {
				dLam = -1e-6
			}
			xy2, err := fwd(core.CoordLP{Lam: lp.Lam + dLam, Phi: lp.Phi})
			if err != nil {
				return lp, err
			}
			derivXLam := (xy2.X - xyApprox.X) / dLam
			derivYLam := (xy2.Y - xyApprox.Y) / dLam
			dPhi := 1e-6
			if lp.Phi > 0 {
				dPhi = -1e-6
			}
			xy2, err = fwd(core.CoordLP{Lam: lp.Lam, Phi: lp.Phi + dPhi})
			if err != nil {
				return lp, err
			}
			derivXPhi := (xy2.X - xyApprox.X) / dPhi
			derivYPhi := (xy2.Y - xyApprox.Y) / dPhi
			// Inverse of Jacobian matrix
			det := derivXLam*derivYPhi - derivXPhi*derivYLam
			if det != 0 {
				derivLamX = derivYPhi / det
				derivLamY = -derivXPhi / det
				derivPhiX = -derivYLam / det
				derivPhiY = derivXLam / det
			}
		}
		// Limit the amplitude of correction to avoid overshoots due to
		// bad initial guess
		deltaLam := math.Max(math.Min(deltaX*derivLamX+deltaY*derivLamY, 0.3), -0.3)
		lp.Lam = math.Max(math.Min(lp.Lam-deltaLam, math.Pi), -math.Pi)
		deltaPhi := math.Max(math.Min(deltaX*derivPhiX+deltaY*derivPhiY, 0.3), -0.3)
		lp.Phi = math.Max(math.Min(lp.Phi-deltaPhi, support.PiOverTwo), -support.PiOverTwo)
	}
	return lp, errNoConvergence
}

// aasin is asin that clamps arguments just outside [-1, 1], as PROJ's
// aasin; ok is false when the argument is clearly outside.
func aasin(v float64) (float64, bool) {
	if av := math.Abs(v); av >= 1 {
		return math.Copysign(math.Pi/2, v), av <= 1.00000000000001
	}
	return math.Asin(v), true
}
