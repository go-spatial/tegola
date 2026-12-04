// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package support

import "math"

// AuxLat names an auxiliary latitude, for AuxLatCoeffs.
type AuxLat int

// The auxiliary latitudes, in PROJ's order.
const (
	AuxGeographic AuxLat = iota
	AuxParametric
	AuxGeocentric
	AuxRectifying
	AuxConformal
	AuxAuthalic
	auxNumber
)

// AuxOrder is the order of the series in the third flattening n.
const AuxOrder = 6

// auxCoeffs and auxPtrs are Karney's coefficients ("On auxiliary
// latitudes", 2023), as in PROJ's latitudes.cpp.
var auxCoeffs = [...]float64{
	3.0 / 2.0, -27.0 / 32.0, 269.0 / 512.0, 21.0 / 16.0, -55.0 / 32.0,
	6759.0 / 4096.0, 151.0 / 96.0, -417.0 / 128.0, 1097.0 / 512.0,
	-15543.0 / 2560.0, 8011.0 / 2560.0, 293393.0 / 61440.0,
	2.0, -2.0 / 3.0, -2.0, 116.0 / 45.0, 26.0 / 45.0, -2854.0 / 675.0,
	7.0 / 3.0, -8.0 / 5.0, -227.0 / 45.0, 2704.0 / 315.0, 2323.0 / 945.0,
	56.0 / 15.0, -136.0 / 35.0, -1262.0 / 105.0, 73814.0 / 2835.0,
	4279.0 / 630.0, -332.0 / 35.0, -399572.0 / 14175.0, 4174.0 / 315.0,
	-144838.0 / 6237.0, 601676.0 / 22275.0,
	4.0 / 3.0, 4.0 / 45.0, -16.0 / 35.0, -2582.0 / 14175.0,
	60136.0 / 467775.0, 28112932.0 / 212837625.0, 46.0 / 45.0,
	152.0 / 945.0, -11966.0 / 14175.0, -21016.0 / 51975.0,
	251310128.0 / 638512875.0, 3044.0 / 2835.0, 3802.0 / 14175.0,
	-94388.0 / 66825.0, -8797648.0 / 10945935.0, 6059.0 / 4725.0,
	41072.0 / 93555.0, -1472637812.0 / 638512875.0, 768272.0 / 467775.0,
	455935736.0 / 638512875.0, 4210684958.0 / 1915538625.0,
	-3.0 / 2.0, 9.0 / 16.0, -3.0 / 32.0, 15.0 / 16.0, -15.0 / 32.0,
	135.0 / 2048.0, -35.0 / 48.0, 105.0 / 256.0, 315.0 / 512.0,
	-189.0 / 512.0, -693.0 / 1280.0, 1001.0 / 2048.0,
	1.0 / 2.0, -2.0 / 3.0, 5.0 / 16.0, 41.0 / 180.0, -127.0 / 288.0,
	7891.0 / 37800.0, 13.0 / 48.0, -3.0 / 5.0, 557.0 / 1440.0,
	281.0 / 630.0, -1983433.0 / 1935360.0, 61.0 / 240.0, -103.0 / 140.0,
	15061.0 / 26880.0, 167603.0 / 181440.0, 49561.0 / 161280.0,
	-179.0 / 168.0, 6601661.0 / 7257600.0, 34729.0 / 80640.0,
	-3418889.0 / 1995840.0, 212378941.0 / 319334400.0,
	-2.0, 2.0 / 3.0, 4.0 / 3.0, -82.0 / 45.0, 32.0 / 45.0, 4642.0 / 4725.0,
	5.0 / 3.0, -16.0 / 15.0, -13.0 / 9.0, 904.0 / 315.0, -1522.0 / 945.0,
	-26.0 / 15.0, 34.0 / 21.0, 8.0 / 5.0, -12686.0 / 2835.0, 1237.0 / 630.0,
	-12.0 / 5.0, -24832.0 / 14175.0, -734.0 / 315.0, 109598.0 / 31185.0,
	444337.0 / 155925.0,
	-1.0 / 2.0, 2.0 / 3.0, -37.0 / 96.0, 1.0 / 360.0, 81.0 / 512.0,
	-96199.0 / 604800.0, -1.0 / 48.0, -1.0 / 15.0, 437.0 / 1440.0,
	-46.0 / 105.0, 1118711.0 / 3870720.0, -17.0 / 480.0, 37.0 / 840.0,
	209.0 / 4480.0, -5569.0 / 90720.0, -4397.0 / 161280.0, 11.0 / 504.0,
	830251.0 / 7257600.0, -4583.0 / 161280.0, 108847.0 / 3991680.0,
	-20648693.0 / 638668800.0,
	-4.0 / 3.0, -4.0 / 45.0, 88.0 / 315.0, 538.0 / 4725.0,
	20824.0 / 467775.0, -44732.0 / 2837835.0, 34.0 / 45.0, 8.0 / 105.0,
	-2482.0 / 14175.0, -37192.0 / 467775.0, -12467764.0 / 212837625.0,
	-1532.0 / 2835.0, -898.0 / 14175.0, 54968.0 / 467775.0,
	100320856.0 / 1915538625.0, 6007.0 / 14175.0, 24496.0 / 467775.0,
	-5884124.0 / 70945875.0, -23356.0 / 66825.0, -839792.0 / 19348875.0,
	570284222.0 / 1915538625.0,
}

var auxPtrs = [...]int{
	0, 0, 0, 0, 12, 33, 54, 54, 54, 54, 54, 54, 54,
	54, 54, 54, 54, 54, 54, 66, 66, 66, 66, 87, 87, 108,
	108, 108, 129, 129, 129, 150, 150, 150, 150, 150, 150,
}

// AuxLatCoeffs returns the coefficients of the series converting the
// auxiliary latitude in into the auxiliary latitude out, for an ellipsoid
// of third flattening n. It panics if the conversion is not available
// (the series cover conversions to and from the geographic, rectifying,
// conformal and authalic latitudes).
func AuxLatCoeffs(n float64, in, out AuxLat) [AuxOrder]float64 {
	var F [AuxOrder]float64
	k := int(auxNumber)*int(out) + int(in)
	o := auxPtrs[k]
	if o == auxPtrs[k+1] {
		panic("unsupported conversion between auxiliary latitudes")
	}
	d, n2 := n, n*n
	if in <= AuxRectifying && out <= AuxRectifying {
		for l := 0; l < AuxOrder; l++ {
			m := (AuxOrder - l - 1) / 2 // order of polynomial in n^2
			F[l] = d * Polyval(n2, auxCoeffs[o:], m)
			o += m + 1
			d *= n
		}
	} else {
		for l := 0; l < AuxOrder; l++ {
			m := AuxOrder - l - 1 // order of polynomial in n
			F[l] = d * Polyval(n, auxCoeffs[o:], m)
			o += m + 1
			d *= n
		}
	}
	return F
}

// Polyval evaluates the polynomial p[0] + p[1] x + ... + p[N] x^N.
func Polyval(x float64, p []float64, N int) float64 {
	if N < 0 {
		return 0
	}
	y := p[N]
	for N > 0 {
		N--
		y = y*x + p[N]
	}
	return y
}

// Clenshaw evaluates sum(F[k] sin((2k+2) zeta)) given sin and cos of zeta.
func Clenshaw(szeta, czeta float64, F []float64) float64 {
	var u0, u1 float64                         // accumulators for sum
	X := 2 * (czeta - szeta) * (czeta + szeta) // 2 * cos(2*zeta)
	for K := len(F); K > 0; {
		K--
		t := X*u0 - u1 + F[K]
		u1 = u0
		u0 = t
	}
	return 2 * szeta * czeta * u0 // sin(2*zeta) * u0
}

// AuxLatConvert converts the auxiliary latitude zeta with the series F.
func AuxLatConvert(zeta float64, F []float64) float64 {
	return zeta + Clenshaw(math.Sin(zeta), math.Cos(zeta), F)
}

// AuxLatConvertSC is AuxLatConvert given the sine and cosine of zeta.
func AuxLatConvertSC(zeta, szeta, czeta float64, F []float64) float64 {
	return zeta + Clenshaw(szeta, czeta, F)
}

// RectifyingRadius returns the rectifying radius, in units of the
// semimajor axis, for the third flattening n.
func RectifyingRadius(n float64) float64 {
	coeffRad := []float64{1, 1.0 / 4, 1.0 / 64, 1.0 / 256}
	return Polyval(n*n, coeffRad, 3) / (1 + n)
}

// Authalic converts between geographic and authalic latitudes, as PROJ's
// pj_authalic_lat functions do: by series when the ellipsoid is not too
// flattened (|n| < 0.01), by the exact q function and Newton's method
// otherwise.
type Authalic struct {
	e, es, oneEs, n float64
	Qp              float64 // q at the pole
	toGeo           [AuxOrder]float64
	fromGeo         [AuxOrder]float64
	series          bool
}

// NewAuthalic returns the conversions for an ellipsoid of eccentricity e.
func NewAuthalic(e float64) *Authalic {
	es := e * e
	a := &Authalic{e: e, es: es, oneEs: 1 - es}
	f := es / (1 + math.Sqrt(1-es))
	a.n = f / (2 - f)
	a.Qp = a.Q(1.0)
	a.series = math.Abs(a.n) < 0.01
	a.toGeo = AuxLatCoeffs(a.n, AuxAuthalic, AuxGeographic)
	if a.series {
		a.fromGeo = AuxLatCoeffs(a.n, AuxGeographic, AuxAuthalic)
	}
	return a
}

// Q is the function q(phi) of Snyder (1987), Eq. (3-12), given sin(phi).
func (a *Authalic) Q(sinphi float64) float64 {
	const epsilon = 1e-7
	if a.e >= epsilon {
		eSinphi := a.e * sinphi
		oneMinus := 1.0 - eSinphi*eSinphi
		/* avoid zero division, fail gracefully */
		if oneMinus == 0.0 {
			return math.Inf(1)
		}
		return a.oneEs * (sinphi/oneMinus + math.Atanh(eSinphi)/a.e)
	}
	return 2 * sinphi
}

// Lat returns the authalic latitude of the geographic latitude phi.
func (a *Authalic) Lat(phi, sinphi, cosphi float64) float64 {
	if a.series {
		return AuxLatConvertSC(phi, sinphi, cosphi, a.fromGeo[:])
	}
	ratio := a.Q(sinphi) / a.Qp
	if math.Abs(ratio) > 1 {
		/* Rounding error. */
		ratio = math.Copysign(1, ratio)
	}
	return math.Asin(ratio)
}

// Inverse returns the geographic latitude of the authalic latitude beta.
func (a *Authalic) Inverse(beta float64) float64 {
	phi := AuxLatConvert(beta, a.toGeo[:])
	if a.series {
		return phi
	}
	q := math.Sin(beta) * a.Qp
	qDivOneMinusEs := q / a.oneEs
	for i := 0; i < 10; i++ {
		sinphi, cosphi := math.Sincos(phi)
		oneMinusEsSin2Phi := 1 - a.es*(sinphi*sinphi)
		dphi := (oneMinusEsSin2Phi * oneMinusEsSin2Phi) / (2 * cosphi) *
			(qDivOneMinusEs - sinphi/oneMinusEsSin2Phi - math.Atanh(a.e*sinphi)/a.e)
		if !(math.Abs(dphi) >= 1e-15) {
			break
		}
		phi += dphi
	}
	return phi
}
