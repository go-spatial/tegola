// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package operations

import (
	"github.com/go-spatial/proj/core"
)

func init() {
	for _, name := range []string{"longlat", "latlong", "lonlat", "latlon"} {
		core.RegisterConvertLPToXY(name,
			"Lat/long (Geodetic alias)",
			"\n\tGeographic",
			NewLongLat,
		)
	}
}

// LongLat implements core.IAlgorithm for geographic coordinate systems.
// Its Fwd and Inv are the identity: it exists so that a geographic
// definition (+proj=longlat and its aliases) parses into a System that
// carries the ellipsoid, datum, prime meridian and axis order. Code that
// transforms between coordinate reference systems handles geographic
// systems directly and does not pass them through ConvertLPToXY.
type LongLat struct {
	core.Operation
}

// NewLongLat returns a new LongLat
func NewLongLat(system *core.System, desc *core.OperationDescription) (core.IAlgorithm, error) {
	op := &LongLat{}
	op.System = system
	return op, nil
}

// Fwd goes forward
func (op *LongLat) Fwd(lp core.CoordLP) (core.CoordXY, error) {
	return core.CoordXY{X: lp.Lam, Y: lp.Phi}, nil
}

// Inv goes backward
func (op *LongLat) Inv(xy core.CoordXY) (core.CoordLP, error) {
	return core.CoordLP{Lam: xy.X, Phi: xy.Y}, nil
}
