// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package proj

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-spatial/proj/core"
	"github.com/go-spatial/proj/internal/registry"
	"github.com/go-spatial/proj/support"
)

// CRS is a coordinate reference system: a geographic system (longitude
// and latitude in degrees) or a projected one (easting and northing in
// the system's linear unit), together with its datum.
//
// A CRS is immutable and safe for concurrent use.
//
// Axis order is always the GIS order: longitude before latitude and
// easting before northing, whatever order the authority defines, except
// where the definition's PROJ string carries +axis (the south and west
// oriented systems such as EPSG:5513, Krovak); those keep the directions
// the PROJ string gives them, as PROJ does.
//
// Geographic coordinates are in degrees even when the authority's unit is
// the grad (EPSG:4807 and the other Paris grads systems).
type CRS struct {
	name  string
	id    string // "EPSG:4326", or "" when not from the registry
	def   string // PROJ string
	sys   *core.System
	conv  *core.ConvertLPToXY // nil for geographic systems
	geog  bool
	datum datum
	notes []string // what the definition left out (see Transformer.Accuracy)
	flags registry.Flags
	area  *Bounds

	// datum operations from the registry (see datumops.go)
	datumKey string           // "EPSG:6269", or ""
	wgsOps   *registry.OpList // candidates to WGS 84, nil when none known
	onWGS84  bool             // the datum is WGS 84
	// candidates to WGS 84 with every grid of the PROJ data installed,
	// nil when the same as wgsOps
	wgsGridOps *registry.OpList
	gridLabel  string // set when PROJ knows a grid-based operation to WGS 84

	// geographic axis order (see setGeogAxis)
	axisIndex [2]int
	axisSign  [2]float64
	axisSwap  bool
}

// Bounds is a rectangle; for a geographic system it is in degrees and
// MinX may be greater than MaxX when the rectangle crosses the
// antimeridian.
type Bounds struct {
	MinX, MinY, MaxX, MaxY float64
}

// ErrUnknownCRS is returned (wrapped) when a code is not in the registry.
var ErrUnknownCRS = errors.New("proj: unknown CRS")

// ErrUnsupportedCRS is returned (wrapped) when a CRS is known but cannot
// be used, because PROJ cannot write it as a PROJ string or because this
// package lacks its projection method.
var ErrUnsupportedCRS = errors.New("proj: unsupported CRS")

// FromEPSG returns the CRS with the given EPSG code. Geographic and
// projected systems are supported.
func FromEPSG(code int) (*CRS, error) {
	return FromAuthority("EPSG", code)
}

// FromAuthority returns the CRS with the given code of the authority
// "EPSG" or "ESRI" (any case).
func FromAuthority(auth string, code int) (*CRS, error) {
	e, ok := registry.LookupInt(auth, code)
	if !ok {
		return nil, fmt.Errorf("%w: %s:%d", ErrUnknownCRS, strings.ToUpper(auth), code)
	}
	return fromEntry(e)
}

func fromEntry(e *registry.Entry) (*CRS, error) {
	if e.Proj == "" {
		return nil, fmt.Errorf("%w: %s (%s): %s", ErrUnsupportedCRS, e.ID(), e.Name, e.Err)
	}
	c, err := newCRS(e.Proj)
	if err != nil {
		return nil, fmt.Errorf("%w: %s (%s): %v", ErrUnsupportedCRS, e.ID(), e.Name, err)
	}
	c.name = e.Name
	c.id = e.ID()
	c.setDatumFrom(e, e.ID())
	if e.HasArea {
		c.area = &Bounds{e.West, e.South, e.East, e.North}
	}
	return c, nil
}

// setDatumFrom takes the datum operations of a registry entry: its
// candidate operations to WGS 84 replace the +towgs84 of its PROJ
// string. label names the entry in notes.
func (c *CRS) setDatumFrom(e *registry.Entry, label string) {
	c.flags = e.Flags
	c.datumKey = e.DatumKey
	if l, ok := e.ToWGS84(); ok {
		if len(l.Ops) == 0 && l.Flags == 0 {
			c.onWGS84 = true
		} else {
			c.wgsOps = l
		}
	}
	if l, ok := e.ToWGS84Grids(); ok {
		c.wgsGridOps = l
	}
	if e.Flags&registry.GridNeeded != 0 {
		// the note depends on the grids a Transformer has (gridNotes)
		c.gridLabel = label
	}
	if e.Flags&registry.NotHelmert != 0 {
		c.notes = append(c.notes, label+": a grid-free transformation to WGS 84 that is not made of Helmert steps is left out of the candidates")
	}
	if e.Flags&registry.BallparkOnly != 0 {
		c.notes = append(c.notes, label+": no transformation to WGS 84 is known; coordinates are taken as they are (ballpark)")
	}
}

// FromProjString returns the CRS described by a PROJ string such as
// "+proj=utm +zone=33 +datum=WGS84".
func FromProjString(s string) (*CRS, error) {
	c, err := newCRS(s)
	if err != nil {
		return nil, err
	}
	c.name = s
	return c, nil
}

// Parse returns the CRS described by s, which may be an authority code
// ("EPSG:4326", "ESRI:102100", "urn:ogc:def:crs:EPSG::2229", or a bare
// number taken as EPSG), a PROJ string, or WKT1 in the OGC or Esri
// flavour.
func Parse(s string) (*CRS, error) {
	t := strings.TrimSpace(s)
	switch {
	case t == "":
		return nil, errors.New("proj: empty CRS definition")
	case strings.HasPrefix(t, "+") || strings.HasPrefix(t, "proj="):
		return FromProjString(t)
	case isWKT(t):
		return FromWKT(t)
	}
	if auth, code, ok := parseCode(t); ok {
		return FromAuthority(auth, code)
	}
	return nil, fmt.Errorf("proj: cannot recognise CRS definition %q", s)
}

// parseCode reads "AUTH:CODE", "AUTH::CODE", OGC URNs and bare numbers.
func parseCode(s string) (string, int, bool) {
	u := strings.ToUpper(s)
	if strings.HasPrefix(u, "URN:OGC:DEF:CRS:") {
		// urn:ogc:def:crs:EPSG:<version>:<code>
		parts := strings.Split(u[len("URN:OGC:DEF:CRS:"):], ":")
		if len(parts) >= 2 {
			code, err := strconv.Atoi(parts[len(parts)-1])
			return parts[0], code, err == nil
		}
		return "", 0, false
	}
	if i := strings.Index(u, ":"); i > 0 {
		code, err := strconv.Atoi(strings.TrimLeft(u[i+1:], ":"))
		return strings.TrimSpace(u[:i]), code, err == nil
	}
	code, err := strconv.Atoi(u)
	return "EPSG", code, err == nil
}

// newCRS builds a CRS from a PROJ string.
func newCRS(s string) (*CRS, error) {
	ps, err := support.NewProjString(s)
	if err != nil {
		return nil, err
	}
	name, _ := ps.GetAsString("proj")
	geog := false
	switch name {
	case "longlat", "latlong", "lonlat", "latlon":
		geog = true
	case "":
		return nil, errors.New("proj: no +proj in definition")
	}
	sys, opx, err := core.NewSystem(ps)
	if err != nil {
		return nil, err
	}
	c := &CRS{def: s, sys: sys, geog: geog}
	if !geog {
		conv, ok := opx.(*core.ConvertLPToXY)
		if !ok {
			return nil, fmt.Errorf("%w: +proj=%s is not a projection", ErrUnsupportedCRS, name)
		}
		c.conv = conv
	} else {
		c.axisIndex, c.axisSign = [2]int{0, 1}, [2]float64{1, 1}
		if sys.Axis != "" && !strings.HasPrefix(sys.Axis, "en") {
			if err := c.setGeogAxis(sys.Axis); err != nil {
				return nil, err
			}
			c.axisSwap = true
		}
	}
	c.datum = newDatum(sys)
	if c.datum.gridSet {
		c.notes = append(c.notes, "grid shift skipped (+nadgrids="+c.datum.grids+")")
	}
	return c, nil
}

// setGeogAxis reads +axis for a geographic system: coordinate i of the
// CRS is axisSign[i] times longitude (index 0) or latitude (index 1).
func (c *CRS) setGeogAxis(axis string) error {
	if len(axis) < 2 {
		return fmt.Errorf("proj: bad +axis=%s", axis)
	}
	var seen [2]bool
	for i := 0; i < 2; i++ {
		switch axis[i] {
		case 'e':
			c.axisIndex[i], c.axisSign[i] = 0, 1
		case 'w':
			c.axisIndex[i], c.axisSign[i] = 0, -1
		case 'n':
			c.axisIndex[i], c.axisSign[i] = 1, 1
		case 's':
			c.axisIndex[i], c.axisSign[i] = 1, -1
		default:
			return fmt.Errorf("proj: bad +axis=%s", axis)
		}
		seen[c.axisIndex[i]] = true
	}
	if !seen[0] || !seen[1] {
		return fmt.Errorf("proj: bad +axis=%s", axis)
	}
	return nil
}

// Name returns the CRS's name: the authority's name for registry entries,
// the WKT name for WKT, otherwise the PROJ string.
func (c *CRS) Name() string { return c.name }

// ID returns the authority code ("EPSG:2229"), or "" when the CRS did
// not come from the registry.
func (c *CRS) ID() string { return c.id }

// ProjString returns the PROJ string the CRS is built from. For registry
// entries the datum is written as +towgs84 (see the registry package).
func (c *CRS) ProjString() string { return c.def }

// IsGeographic reports whether coordinates are longitude and latitude.
func (c *CRS) IsGeographic() bool { return c.geog }

// AreaOfUse returns the authority's area of use in degrees (WGS 84), if
// the CRS came from the registry and it has one.
func (c *CRS) AreaOfUse() (Bounds, bool) {
	if c.area == nil {
		return Bounds{}, false
	}
	return *c.area, true
}

// String returns the ID, or the name when there is none.
func (c *CRS) String() string {
	if c.id != "" {
		return c.id + " (" + c.name + ")"
	}
	return c.name
}
