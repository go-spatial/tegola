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
	core.RegisterConvertLPToXY("tmerczoned",
		"Transverse Mercator Zoned Grid System",
		"\n\tCyl, Ell\n\twidth=",
		NewTmercZoned,
	)
}

// TmercZoned implements core.IAlgorithm for the EPSG "Transverse Mercator
// Zoned Grid System" (UTM with the zone number in the easting).
type TmercZoned struct {
	core.Operation
	tmerc                core.IAlgorithm
	zoneWidth            float64
	perZoneEastingOffset float64
}

// NewTmercZoned returns a new TmercZoned
func NewTmercZoned(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	width, ok := getFloat(system.ProjString, "width")
	if !ok || width <= 0 {
		return nil, merror.New(merror.InvalidArg+": %s", "width")
	}
	op := &TmercZoned{zoneWidth: width * math.Pi / 180}
	op.System = system
	op.perZoneEastingOffset = 1000000 / system.Ellipsoid.A

	// The zone projection has its own origin at latitude 0.
	sub := *system
	sub.Phi0 = 0
	t, err := NewTmerc(&sub, desc)
	if err != nil {
		return nil, err
	}
	op.tmerc = t
	return op, nil
}

func (op *TmercZoned) centerLam(zone int) float64 {
	return (float64(zone) - 0.5) * op.zoneWidth
}

// Fwd goes forward
func (op *TmercZoned) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	if lp.Lam < 0 {
		lp.Lam += 2 * math.Pi
	}
	const eps = 1e-12
	zone := int(lp.Lam/op.zoneWidth+eps) + 1
	lp.Lam -= op.centerLam(zone)
	xy, err := op.tmerc.Fwd(lp)
	if err != nil {
		return xy, err
	}
	xy.X += float64(zone) * op.perZoneEastingOffset
	return xy, nil
}

// Inv goes backward
func (op *TmercZoned) Inv(xy core.CoordXY) (core.CoordLP, error) {
	zone := int(xy.X/op.perZoneEastingOffset + 0.5)
	xy.X -= float64(zone) * op.perZoneEastingOffset
	lp, err := op.tmerc.Inv(xy)
	if err != nil {
		return lp, err
	}
	lp.Lam += op.centerLam(zone)
	return lp, nil
}
