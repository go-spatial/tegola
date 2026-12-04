// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package support

import "math"

// GeodeticToGeocentric converts geodetic longitude and latitude (radians)
// and ellipsoidal height (metres) to earth-centred cartesian coordinates
// (metres) on the ellipsoid with semi-major axis a and squared
// eccentricity es. It follows PROJ's cart conversion.
func GeodeticToGeocentric(lam, phi, h, a, es float64) (x, y, z float64) {
	sinphi, cosphi := math.Sincos(phi)
	sinlam, coslam := math.Sincos(lam)
	N := a
	if es != 0 {
		N = a / math.Sqrt(1-es*sinphi*sinphi)
	}
	return (N + h) * cosphi * coslam,
		(N + h) * cosphi * sinlam,
		(N*(1-es) + h) * sinphi
}

// GeocentricToGeodetic is the inverse of GeodeticToGeocentric, using
// Bowring's method in the form of PROJ's cart conversion (non-iterative,
// sub-millimetre for terrestrial heights).
func GeocentricToGeodetic(x, y, z, a, es float64) (lam, phi, h float64) {
	ra := 1 / a
	xa, ya, za := x*ra, y*ra, z*ra
	pa := math.Sqrt(xa*xa + ya*ya)

	f := 1 - math.Sqrt(1-es)
	bDivA := 1 - f
	e2s := es / (1 - es) // second eccentricity squared

	pb := pa * bDivA
	norm := math.Sqrt(za*za + pb*pb)
	c, s := 1.0, 0.0
	if norm != 0 {
		c, s = pb/norm, za/norm
	}
	yPhi := za + e2s*bDivA*s*s*s
	xPhi := pa - es*c*c*c
	normPhi := math.Sqrt(yPhi*yPhi + xPhi*xPhi)
	cosphi, sinphi := 1.0, 0.0
	if normPhi != 0 {
		cosphi, sinphi = xPhi/normPhi, yPhi/normPhi
	}
	if xPhi <= 0 {
		// (x, y, z) very close to the centre: clamp to a pole
		phi, cosphi, sinphi = PiOverTwo, 0, 1
		if z < 0 {
			phi, sinphi = -PiOverTwo, -1
		}
	} else {
		phi = math.Atan(yPhi / xPhi)
	}
	lam = math.Atan2(ya, xa)
	if cosphi < 1e-6 {
		cs, ss, b2 := cosphi*cosphi, sinphi*sinphi, bDivA*bDivA
		r := a * math.Sqrt((cs+b2*b2*ss)/(cs+b2*ss))
		h = math.Abs(z) - r
	} else {
		N := a
		if es != 0 {
			N = a / math.Sqrt(1-es*sinphi*sinphi)
		}
		h = a*pa/cosphi - N
	}
	return lam, phi, h
}
