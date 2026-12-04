// Copyright (C) 2018, Michael P. Gerlek (Flaxen Consulting)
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
	core.RegisterConvertLPToXY("eqc",
		"Equidistant Cylindrical (Plate Carree)",
		"\n\tCyl, Sph&Ell\n\tlat_ts=[, lat_0=0]",
		NewEqc,
	)
}

// Eqc implements core.IAlgorithm for the equidistant cylindrical
// projection: the spherical form (EPSG method 1029) and, on an
// ellipsoid, the ellipsoidal form (EPSG method 1028), as current PROJ.
type Eqc struct {
	core.Operation
	rc float64   // spherical: cos(lat_ts); ellipsoidal: nu1 cos(lat_ts)
	m0 float64   // meridional arc at lat_0 (ellipsoidal)
	en []float64 // meridional arc coefficients (ellipsoidal)
}

// NewEqc creates a new Plate Carree system
func NewEqc(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &Eqc{}
	op.System = system
	P := system
	es := P.Ellipsoid.Es

	phi1, _ := getAngle(P.ProjString, "lat_ts")
	cosPhi1 := math.Cos(phi1)
	if cosPhi1 <= 0 {
		return nil, merror.New(merror.LatTSLargerThan90)
	}
	if es != 0 {
		sinPhi1 := math.Sin(phi1)
		op.rc = cosPhi1 / math.Sqrt(1-es*sinPhi1*sinPhi1)
		op.en = support.Enfn(es)
		op.m0 = support.Mlfn(P.Phi0, math.Sin(P.Phi0), math.Cos(P.Phi0), op.en)
	} else {
		op.rc = cosPhi1
	}
	return op, nil
}

// Fwd goes forward
func (op *Eqc) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	if op.en != nil {
		return core.CoordXY{
			X: op.rc * lp.Lam,
			Y: support.Mlfn(lp.Phi, math.Sin(lp.Phi), math.Cos(lp.Phi), op.en) - op.m0,
		}, nil
	}
	return core.CoordXY{X: op.rc * lp.Lam, Y: lp.Phi - op.System.Phi0}, nil
}

// Inv goes backward
func (op *Eqc) Inv(xy core.CoordXY) (core.CoordLP, error) {
	if op.en != nil {
		phi, err := support.InvMlfn(xy.Y+op.m0, op.System.Ellipsoid.Es, op.en)
		if err != nil {
			return core.CoordLP{}, err
		}
		return core.CoordLP{Lam: xy.X / op.rc, Phi: phi}, nil
	}
	return core.CoordLP{Lam: xy.X / op.rc, Phi: xy.Y + op.System.Phi0}, nil
}
