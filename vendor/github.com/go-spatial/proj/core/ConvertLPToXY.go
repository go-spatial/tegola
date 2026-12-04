// Copyright (C) 2018, Michael P. Gerlek (Flaxen Consulting)
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package core

import (
	"math"

	"github.com/go-spatial/proj/merror"
	"github.com/go-spatial/proj/support"
)

// IConvertLPToXY is for 2D LP->XY conversions
//
// This interface requires you support a forward LP-to-XY
// function and an inverse XY-to-LP function. This is
// the only conversion type we support today; someday,
// there will be more interfaces like this, for different
// input/output types.
//
// (Yes, sometimes my interface names still start with "I".
// Everyone has their own personal moral failings, and this
// is one of mine.)
type IConvertLPToXY interface {
	IOperation
	Forward(*CoordLP) (*CoordXY, error)
	Inverse(*CoordXY) (*CoordLP, error)
}

// IAlgorithm is implemented by the projection algorithms in the
// operations package.
//
// Fwd and Inv work on a single coordinate, passed and returned by value,
// so that they do not allocate. They see the coordinates the way the
// PROJ.4 "fwd" and "inv" functions do: Fwd gets the longitude relative to
// the central meridian and the latitude, in radians, and returns x and y
// in units of the semimajor axis, without false easting and northing
// (unless the algorithm sets System.Right to IOUnitsProjected, in which
// case it returns metres). Inv is the reverse.
//
// Fwd and Inv must not modify the algorithm object: one object is used by
// many goroutines at once.
type IAlgorithm interface {
	IOperation
	Fwd(lp CoordLP) (CoordXY, error)
	Inv(xy CoordXY) (CoordLP, error)
}

// ConvertLPToXY is a specific kind of operation, which satisfies
// the IConvertLPToXY interfaces.
//
// Wrapping an operation in this type allows us to provide hooks
// for the algorithm's forward and inverse functions -- for example,
// the Forward function needs to be preceeded and suceeded,
// respectively, by calls to forwardPrepare and forwardFinalize.
type ConvertLPToXY struct {
	Operation
	Algorithm IAlgorithm

	// axis handling, from System.Axis: output i takes input axisIndex[i]
	// (0 easting, 1 northing) multiplied by axisSign[i]
	axisIndex [2]int
	axisSign  [2]float64
	axisENU   bool
}

// NewConvertLPToXY makes a new ConvertLPToXT operation and its associated
// algorithm object, and returns the operation as an IOperation.
func NewConvertLPToXY(sys *System, desc *OperationDescription) (IOperation, error) {

	if !desc.IsConvertLPToXY() {
		return nil, merror.New(merror.NotYetSupported)
	}

	op := &ConvertLPToXY{}
	op.Description = desc
	op.System = sys

	f := desc.creatorFunc.(ConvertLPToXYCreatorFuncType)
	obj, err := f(sys, desc)
	if err != nil {
		return nil, err
	}
	op.Algorithm = obj

	if err := op.setupAxis(); err != nil {
		return nil, err
	}

	return op, nil
}

func (op *ConvertLPToXY) setupAxis() error {
	axis := op.System.Axis
	if axis == "" {
		axis = "enu"
	}
	op.axisENU = axis[0] == 'e' && axis[1] == 'n'
	used := [2]bool{}
	for i := 0; i < 2; i++ {
		switch axis[i] {
		case 'e':
			op.axisIndex[i], op.axisSign[i] = 0, 1
		case 'w':
			op.axisIndex[i], op.axisSign[i] = 0, -1
		case 'n':
			op.axisIndex[i], op.axisSign[i] = 1, 1
		case 's':
			op.axisIndex[i], op.axisSign[i] = 1, -1
		default:
			return merror.New(merror.Axis)
		}
		if used[op.axisIndex[i]] {
			return merror.New(merror.Axis)
		}
		used[op.axisIndex[i]] = true
	}
	return nil
}

//---------------------------------------------------------------------

// Forward is the hook-providing entry point to the algorithm.
//
// The input is not modified.
func (op *ConvertLPToXY) Forward(lp *CoordLP) (*CoordXY, error) {
	xy, err := op.Fwd(*lp)
	if err != nil {
		return nil, err
	}
	return &xy, nil
}

// Inverse is the hook-providing entry point to the inverse algorithm.
//
// The input is not modified.
func (op *ConvertLPToXY) Inverse(xy *CoordXY) (*CoordLP, error) {
	lp, err := op.Inv(*xy)
	if err != nil {
		return nil, err
	}
	return &lp, nil
}

// Fwd is the allocation-free form of Forward: it converts a geographic
// coordinate (radians, longitude relative to Greenwich) into a projected
// one (in the units of the system, with false easting and northing and
// axis order applied). It is safe for concurrent use.
func (op *ConvertLPToXY) Fwd(lp CoordLP) (CoordXY, error) {
	lp, err := op.forwardPrepare(lp)
	if err != nil {
		return CoordXY{}, err
	}

	xy, err := op.Algorithm.Fwd(lp)
	if err != nil {
		return CoordXY{}, err
	}
	if xy.X == math.MaxFloat64 || math.IsInf(xy.X, 0) || math.IsNaN(xy.X) || math.IsNaN(xy.Y) {
		return CoordXY{}, errCoordinate
	}

	return op.forwardFinalize(xy), nil
}

// Inv is the allocation-free form of Inverse. It is safe for concurrent
// use.
func (op *ConvertLPToXY) Inv(xy CoordXY) (CoordLP, error) {
	xy, err := op.inversePrepare(xy)
	if err != nil {
		return CoordLP{}, err
	}

	lp, err := op.Algorithm.Inv(xy)
	if err != nil {
		return CoordLP{}, err
	}
	if lp.Lam == math.MaxFloat64 || math.IsInf(lp.Lam, 0) || math.IsNaN(lp.Lam) || math.IsNaN(lp.Phi) {
		return CoordLP{}, errCoordinate
	}

	return op.inverseFinalize(lp), nil
}

// forwardPrepare is called just before calling Fwd()
func (op *ConvertLPToXY) forwardPrepare(lp CoordLP) (CoordLP, error) {

	sys := op.System

	if math.MaxFloat64 == lp.Lam || math.IsNaN(lp.Lam) || math.IsNaN(lp.Phi) {
		return lp, errCoordinate
	}

	/* Check validity of angular input coordinates */
	if sys.Left == IOUnitsAngular {

		/* check for latitude or longitude over-range */
		var t float64
		if lp.Phi < 0 {
			t = -lp.Phi - support.PiOverTwo
		} else {
			t = lp.Phi - support.PiOverTwo
		}
		if t > epsLat || lp.Lam > 10 || lp.Lam < -10 {
			return lp, errLatOrLon
		}

		/* Clamp latitude to -90..90 degree range */
		if lp.Phi > support.PiOverTwo {
			lp.Phi = support.PiOverTwo
		}
		if lp.Phi < -support.PiOverTwo {
			lp.Phi = -support.PiOverTwo
		}

		/* If input latitude is geocentrical, convert to geographical */
		if sys.Geoc {
			lp = GeocentricLatitude(sys, DirectionInverse, lp)
		}

		/* Ensure longitude is in the -pi:pi range */
		if !sys.Over {
			lp.Lam = support.Adjlon(lp.Lam)
		}

		/* Distance from central meridian, taking system zero meridian into account */
		lp.Lam = (lp.Lam - sys.FromGreenwich) - sys.Lam0

		/* Ensure longitude is in the -pi:pi range */
		if !sys.Over {
			lp.Lam = support.Adjlon(lp.Lam)
		}
	}

	return lp, nil
}

// forwardFinalize is called just after calling Fwd()
func (op *ConvertLPToXY) forwardFinalize(coo CoordXY) CoordXY {

	sys := op.System

	switch sys.Right {

	/* Handle false eastings/northings and non-metric linear units */

	/* Classic proj.4 functions return plane coordinates in units of the semimajor axis */
	case IOUnitsClassic:
		coo.X *= sys.Ellipsoid.A
		coo.Y *= sys.Ellipsoid.A
		fallthrough

	/* to continue processing in common with PJ_IO_UNITS_PROJECTED */
	case IOUnitsProjected:
		coo.X = sys.FromMeter * (coo.X + sys.X0)
		coo.Y = sys.FromMeter * (coo.Y + sys.Y0)
	}

	if !op.axisENU {
		v := [2]float64{coo.X, coo.Y}
		coo.X = op.axisSign[0] * v[op.axisIndex[0]]
		coo.Y = op.axisSign[1] * v[op.axisIndex[1]]
	}

	return coo
}

// inversePrepare is called just before calling Inv()
func (op *ConvertLPToXY) inversePrepare(coo CoordXY) (CoordXY, error) {

	sys := op.System

	if coo.X == math.MaxFloat64 || math.IsNaN(coo.X) || math.IsNaN(coo.Y) ||
		math.IsInf(coo.X, 0) || math.IsInf(coo.Y, 0) {
		return coo, errInvalidXY
	}

	if !op.axisENU {
		var v [2]float64
		v[op.axisIndex[0]] = op.axisSign[0] * coo.X
		v[op.axisIndex[1]] = op.axisSign[1] * coo.Y
		coo.X, coo.Y = v[0], v[1]
	}

	/* Handle remaining possible input types */
	switch sys.Right {

	case IOUnitsWhatever:
		return coo, nil

		/* de-scale and de-offset */
	case IOUnitsCartesian:
		coo.X = sys.ToMeter*coo.X - sys.X0
		coo.Y = sys.ToMeter*coo.Y - sys.Y0

		return coo, nil

	case IOUnitsProjected, IOUnitsClassic:

		coo.X = sys.ToMeter*coo.X - sys.X0
		coo.Y = sys.ToMeter*coo.Y - sys.Y0
		if sys.Right == IOUnitsProjected {
			return coo, nil
		}

		/* Classic proj.4 functions expect plane coordinates in units of the semimajor axis  */
		/* Multiplying by ra, rather than dividing by a because the CalCOFI projection       */
		/* stomps on a and hence (apparently) depends on this to roundtrip correctly         */
		/* (CalCOFI avoids further scaling by stomping - but a better solution is possible)  */
		coo.X *= sys.Ellipsoid.Ra
		coo.Y *= sys.Ellipsoid.Ra
		return coo, nil
	}

	/* Should not happen, so we could return pj_coord_err here */
	return coo, nil
}

// inverseFinalize is called just after calling Inv()
func (op *ConvertLPToXY) inverseFinalize(coo CoordLP) CoordLP {

	sys := op.System

	// if left is not in radians return the value as is.
	if sys.Left != IOUnitsAngular {
		return coo
	}

	if sys.Right != IOUnitsAngular {
		/* Distance from central meridian, taking system zero meridian into account */
		coo.Lam = coo.Lam + sys.FromGreenwich + sys.Lam0

		/* adjust longitude to central meridian */
		if !sys.Over {
			coo.Lam = support.Adjlon(coo.Lam)
		}
	}

	/* If input latitude was geocentrical, convert back to geocentrical */
	if sys.Geoc {
		coo = GeocentricLatitude(sys, DirectionForward, coo)
	}

	return coo
}

// Errors returned for a single coordinate. They are package-level values,
// so a coordinate that cannot be converted costs neither an allocation nor
// a log line (merror.New logs).
var (
	errCoordinate error = merror.Error{Message: merror.CoordinateError}
	errLatOrLon   error = merror.Error{Message: merror.LatOrLonExceededLimit}
	errInvalidXY  error = merror.Error{Message: merror.InvalidXOrY}
)
