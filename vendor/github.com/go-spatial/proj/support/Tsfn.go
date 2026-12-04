// Copyright (C) 2018, Michael P. Gerlek (Flaxen Consulting)
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package support

import (
	"math"
)

// Tsfn is to "determine small t": ts(phi) of Snyder (1987), Eq. (7-10),
// that is exp(-psi) with psi the isometric latitude.
//
// This is the formulation of current PROJ, which is accurate near the
// poles; PROJ 5 used tan(pi/4 - phi/2) / ((1-e sin)/(1+e sin))^(e/2).
func Tsfn(phi, sinphi, e float64) float64 {
	cosphi := math.Cos(phi)
	// exp(-asinh(tan(phi))) = 1 / (tan(phi) + sec(phi))
	//                       = cos(phi) / (1 + sin(phi)) good for phi > 0
	//                       = (1 - sin(phi)) / cos(phi) good for phi < 0
	f := (1 - sinphi) / cosphi
	if sinphi > 0 {
		f = cosphi / (1 + sinphi)
	}
	return math.Exp(e*math.Atanh(e*sinphi)) * f
}
