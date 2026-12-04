// Copyright (C) 2018, Michael P. Gerlek (Flaxen Consulting)
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package support

import (
	"math"

	"github.com/go-spatial/proj/merror"
)

// errPhi2 is returned when the iteration does not converge. It is a
// package-level value so that a failing coordinate does not allocate or log.
var errPhi2 error = merror.Error{Message: merror.Phi2}

// Phi2 is to "determine latitude angle phi-2": it inverts Tsfn, returning
// the geographic latitude for ts = exp(-psi), psi being the isometric
// latitude.
//
// This is the algorithm of current PROJ (Karney's Newton iteration on
// tan(phi), converging to machine precision); the PROJ 5 version
// stopped at 1e-10 radians.
func Phi2(ts, e float64) (float64, error) {
	tanphi, ok := SinhPsi2TanPhi((1/ts-ts)/2, e)
	if !ok {
		return 0.0, errPhi2
	}
	return math.Atan(tanphi), nil
}

// SinhPsi2TanPhi returns tan(phi) for the given sinh(psi), psi being the
// isometric latitude, on an ellipsoid of eccentricity e. The second result
// is false if Newton's method did not converge.
func SinhPsi2TanPhi(taup, e float64) (float64, bool) {
	const numit = 5
	rooteps := math.Sqrt(2.220446049250313e-16)
	tol := rooteps / 10 // the criterion for Newton's method
	tmax := 2 / rooteps // threshold for large arg limit exact
	e2m := 1 - e*e
	stol := tol * math.Max(1.0, math.Abs(taup))
	tau := taup / e2m
	if math.Abs(taup) > 70 {
		tau = taup * math.Exp(e*math.Atanh(e))
	}
	if !(math.Abs(tau) < tmax) { // handles +/-inf and nan and e = 1
		return tau, true
	}
	i := numit
	for ; i > 0; i-- {
		tau1 := math.Sqrt(1 + tau*tau)
		sig := math.Sinh(e * math.Atanh(e*tau/tau1))
		taupa := math.Sqrt(1+sig*sig)*tau - sig*tau1
		dtau := (taup - taupa) * (1 + e2m*(tau*tau)) /
			(e2m * tau1 * math.Sqrt(1+taupa*taupa))
		tau += dtau
		if !(math.Abs(dtau) >= stol) { // backwards test to allow nans to succeed.
			break
		}
	}
	return tau, i != 0
}
