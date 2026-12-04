// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

// Package grid reads PROJ's horizontal shift grids (GeoTIFF, as in the
// proj-data package) and applies them as PROJ's hgridshift does. It is a
// port of the parts of PROJ's src/grids.cpp that deal with horizontal
// grids in GeoTIFF files: the file layout, the GDAL metadata (channel
// descriptions, units, positive direction, offsets and scales), the
// hierarchy of subgrids, bilinear interpolation and the iterative
// inverse.
package grid

import (
	"errors"
	"fmt"
	"math"
)

// Extent of a grid, in radians for a geographic grid, as PROJ's
// ExtentAndRes: the coordinates of the first and last nodes.
type Extent struct {
	West, South, East, North float64
	ResX, ResY               float64
	Geographic               bool
}

func (e *Extent) fullWorldLongitude() bool {
	return e.Geographic && e.East-e.West+e.ResX >= 2*math.Pi-1e-10
}

func (e *Extent) contains(o *Extent) bool {
	return o.West >= e.West && o.East <= e.East && o.South >= e.South && o.North <= e.North
}

// HGrid is one horizontal shift grid (one IFD of a file) with its
// subgrids. Shifts are held per node in radians as float32, east
// positive, exactly as PROJ computes them from the file.
type HGrid struct {
	Name          string
	Ext           Extent
	width, height int
	lon, lat      []float32 // row y from the south, column x from the west
	children      []*HGrid
	gridName      string
	typ           string
}

// Set is the content of one grid file: its top level grids.
type Set struct {
	Name  string
	grids []*HGrid
}

const relTolerance = 1e-5 // REL_TOLERANCE_HGRIDSHIFT

func isPointInExtent(x, y float64, e *Extent, eps float64) bool {
	if !(y+eps >= e.South && y-eps <= e.North) {
		return false
	}
	if e.fullWorldLongitude() {
		return true
	}
	if e.Geographic {
		if x+eps < e.West {
			x += 2 * math.Pi
		} else if x-eps > e.East {
			x -= 2 * math.Pi
		}
	}
	return x+eps >= e.West && x-eps <= e.East
}

func (g *HGrid) gridAt(lon, lat float64) *HGrid {
	for _, c := range g.children {
		eps := (c.Ext.ResX + c.Ext.ResY) * relTolerance
		if isPointInExtent(lon, lat, &c.Ext, eps) {
			return c.gridAt(lon, lat)
		}
	}
	return g
}

// GridAt returns the grid of the set that holds the point (radians), or
// nil.
func (s *Set) GridAt(lon, lat float64) *HGrid {
	for _, g := range s.grids {
		eps := (g.Ext.ResX + g.Ext.ResY) * relTolerance
		if isPointInExtent(lon, lat, &g.Ext, eps) {
			return g.gridAt(lon, lat)
		}
	}
	return nil
}

// Grids returns the top level grids of the set.
func (s *Set) Grids() []*HGrid { return s.grids }

// Children returns the subgrids of the grid.
func (g *HGrid) Children() []*HGrid { return g.children }

// Size returns the number of nodes in longitude and latitude.
func (g *HGrid) Size() (int, int) { return g.width, g.height }

// valueAt returns the shifts at node (x, y), y counted from the south.
func (g *HGrid) valueAt(x, y int) (lon, lat float32) {
	i := y*g.width + x
	return g.lon[i], g.lat[i]
}

// Open reads a horizontal shift grid file held in memory. Only GeoTIFF
// files are recognised.
func Open(name string, data []byte) (*Set, error) {
	t, err := parseTIFF(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %v (only GeoTIFF grids are supported)", name, err)
	}
	s := &Set{Name: name}
	// as in GTiffHGridShiftSet::open, these carry over from one IFD to
	// the next
	idxLat, idxLon := 0, 1
	conv := (math.Pi / 180.0) / 3600.0
	positiveEast := true
	named := map[string]*HGrid{}
	for ifdIdx, d := range t.ifds {
		g, im, md, err := t.nextGrid(name, d)
		if err != nil {
			if ifdIdx == 0 {
				return nil, fmt.Errorf("%s: %v", name, err)
			}
			break
		}
		if st := d.int1(tagSubfileType, 0); st != 0 && st != filetypePage {
			if ifdIdx == 0 {
				return nil, fmt.Errorf("%s: invalid subfileType", name)
			}
			continue
		}
		if im.samples < 2 {
			if ifdIdx == 0 {
				return nil, fmt.Errorf("%s: at least 2 samples per pixel needed", name)
			}
			continue
		}
		foundAny, foundLat, foundLon := false, false, false
		for i := 0; i < im.samples; i++ {
			desc := md.item(i, "DESCRIPTION")
			if desc != "" {
				foundAny = true
			}
			switch desc {
			case "latitude_offset":
				idxLat, foundLat = i, true
			case "longitude_offset":
				idxLon, foundLon = i, true
			}
		}
		if foundAny && !foundLat && !foundLon {
			if ifdIdx > 0 {
				continue
			}
			return nil, fmt.Errorf("%s: IFD 0 has channel descriptions, but no longitude_offset/latitude_offset channel", name)
		}
		if foundLat != foundLon {
			return nil, fmt.Errorf("%s: found only one of latitude_offset and longitude_offset", name)
		}
		if idxLat >= im.samples || idxLon >= im.samples {
			return nil, fmt.Errorf("%s: invalid sample index", name)
		}
		if foundLon {
			switch md.item(idxLon, "positive_value") {
			case "":
			case "west":
				positiveEast = false
			case "east":
				positiveEast = true
			default:
				return nil, fmt.Errorf("%s: unsupported value %q for positive_value", name, md.item(idxLon, "positive_value"))
			}
		}
		uLat, uLon := md.item(idxLat, "UNITTYPE"), md.item(idxLon, "UNITTYPE")
		if uLat != uLon {
			return nil, fmt.Errorf("%s: different unit for longitude and latitude offset", name)
		}
		switch uLat {
		case "":
		case "arc-second", "arc-seconds per year":
			conv = (math.Pi / 180.0) / 3600.0
		case "radian":
			conv = 1
		case "degree":
			conv = math.Pi / 180.0
		default:
			return nil, fmt.Errorf("%s: unsupported unit %s", name, uLat)
		}
		if err := t.loadShifts(g, im, md, d, idxLat, idxLon, conv, positiveEast); err != nil {
			return nil, fmt.Errorf("%s: %v", name, err)
		}
		g.gridName = md.item(-1, "grid_name")
		g.typ = md.item(-1, "TYPE")
		s.insert(g, md.item(-1, "parent_grid_name"), named)
	}
	if len(s.grids) == 0 {
		return nil, fmt.Errorf("%s: no horizontal shift grid", name)
	}
	return s, nil
}

// nextGrid reads the georeferencing of one IFD (GTiffDataset::nextGrid).
func (t *tiffFile) nextGrid(name string, d *ifd) (*HGrid, *image, metadata, error) {
	im, err := t.image(d)
	if err != nil {
		return nil, nil, metadata{}, err
	}
	if !im.supportedType() {
		return nil, nil, metadata{}, errors.New("unsupported combination of SampleFormat and BitsPerSample values")
	}
	spp := im.samples
	if im.planar == planarSeparate {
		spp = 1
	}
	if bs := im.blockW * im.blockH * spp * im.bytesPerSample(); bs == 0 || bs > 64*1024*2014 {
		return nil, nil, metadata{}, errors.New("unsupported block size")
	}
	md := parseMetadata(d.strings[tagGDALMetadata], im.samples)

	ext := Extent{Geographic: true}
	pixelIsArea := false
	if keys := d.ints[tagGeoKeyDirectory]; len(keys) > 0 {
		if len(keys) < 4 || len(keys)%4 != 0 {
			return nil, nil, md, errors.New("wrong number of values in GeoKeys tag")
		}
		if keys[0] != 1 {
			return nil, nil, md, errors.New("unsupported GeoTIFF major version")
		}
		for i := 4; i+3 < len(keys); i += 4 {
			switch keys[i] {
			case 1024: // GTModelTypeGeoKey
				switch keys[i+3] {
				case 1:
					ext.Geographic = false
				case 2:
				default:
					return nil, nil, md, errors.New("only GTModelTypeGeoKey = ModelTypeGeographic or ModelTypeProjected are supported")
				}
			case 1025: // GTRasterTypeGeoKey
				if keys[i+3] == 1 {
					pixelIsArea = true
				}
			}
		}
	}
	var hRes, vRes, west, north float64
	if m := d.floats[tagModelTransform]; len(m) == 16 {
		if m[1] != 0 || m[4] != 0 {
			return nil, nil, md, errors.New("rotational terms not supported in GeoTransformationMatrix tag")
		}
		west, hRes, north, vRes = m[3], m[0], m[7], -m[5]
	} else {
		ps := d.floats[tagModelPixelScale]
		if ps == nil {
			return nil, nil, md, errors.New("no GeoPixelScale tag")
		}
		if len(ps) != 3 {
			return nil, nil, md, errors.New("wrong number of values in GeoPixelScale tag")
		}
		hRes, vRes = ps[0], ps[1]
		tp := d.floats[tagModelTiepoint]
		if tp == nil {
			return nil, nil, md, errors.New("no GeoTiePoints tag")
		}
		if len(tp) != 6 {
			return nil, nil, md, errors.New("wrong number of values in GeoTiePoints tag")
		}
		west = tp[3] - tp[0]*hRes
		north = tp[4] + tp[1]*vRes
	}
	if pixelIsArea {
		west += 0.5 * hRes
		north -= 0.5 * vRes
	}
	mul := 1.0
	if ext.Geographic {
		mul = math.Pi / 180
	}
	ext.West = west * mul
	ext.North = north * mul
	ext.ResX = hRes * mul
	ext.ResY = math.Abs(vRes) * mul
	ext.East = (west + hRes*float64(im.width-1)) * mul
	ext.South = (north - vRes*float64(im.height-1)) * mul
	if vRes < 0 {
		ext.North, ext.South = ext.South, ext.North
	}
	if !((!ext.Geographic || (math.Abs(ext.West) <= 4*math.Pi && math.Abs(ext.East) <= 4*math.Pi &&
		math.Abs(ext.North) <= math.Pi+1e-5 && math.Abs(ext.South) <= math.Pi+1e-5)) &&
		ext.West < ext.East && ext.South < ext.North && ext.ResX > 1e-10 && ext.ResY > 1e-10) {
		return nil, nil, md, fmt.Errorf("inconsistent georeferencing for %s", name)
	}
	g := &HGrid{Name: name, Ext: ext, width: im.width, height: im.height}
	return g, im, md, nil
}

// loadShifts decodes the two shift channels of an IFD into the grid,
// converting them as GTiffGrid::readValue and GTiffHGrid::valueAt do.
func (t *tiffFile) loadShifts(g *HGrid, im *image, md metadata, d *ifd, idxLat, idxLon int, conv float64, positiveEast bool) error {
	n := im.width * im.height
	g.lat = make([]float32, n)
	g.lon = make([]float32, n)
	hasNoData := false
	var noData float32
	if s, ok := d.strings[tagGDALNoData]; ok {
		var v float64
		if _, err := fmt.Sscan(s, &v); err == nil {
			noData, hasNoData = float32(v), true
		}
	}
	bottomUp := false
	if m := d.floats[tagModelTransform]; len(m) == 16 {
		bottomUp = -m[5] < 0
	} else if ps := d.floats[tagModelPixelScale]; len(ps) == 3 {
		bottomUp = ps[1] < 0
	}
	read := func(raw float64, sample int) float32 {
		// GTiffGrid::readValue: the offset and scale apply unless the
		// value is the nodata value
		if (!hasNoData || float32(raw) != noData) && sample < len(md.scale) {
			return float32(raw*md.scale[sample] + md.offset[sample])
		}
		return float32(raw)
	}
	bpr, bpc := im.blocksPerRow(), im.blocksPerCol()
	nblocks := bpr * bpc
	spp := im.samples
	if im.planar == planarSeparate {
		spp = 1
	}
	for _, sample := range []int{idxLat, idxLon} {
		for b := 0; b < nblocks; b++ {
			id := b
			if im.planar == planarSeparate {
				id += sample * nblocks
			}
			buf, err := t.readBlock(im, id)
			if err != nil {
				return err
			}
			bx, by := b%bpr, b/bpr
			for yy := 0; yy < im.blockH; yy++ {
				yTIFF := by*im.blockH + yy
				if yTIFF >= im.height {
					break
				}
				yFromBottom := im.height - 1 - yTIFF
				if bottomUp {
					yFromBottom = yTIFF
				}
				for xx := 0; xx < im.blockW; xx++ {
					x := bx*im.blockW + xx
					if x >= im.width {
						break
					}
					k := yy*im.blockW + xx
					if im.planar == planarContig {
						k = k*spp + sample
					}
					v := read(im.value(buf, k, t.bo), sample)
					v = float32(float64(v) * conv)
					i := yFromBottom*im.width + x
					if sample == idxLat {
						g.lat[i] = v
					} else {
						if !positiveEast {
							v = -v
						}
						g.lon[i] = v
					}
				}
			}
		}
	}
	return nil
}

// insert places a grid in the hierarchy (insertIntoHierarchy).
func (s *Set) insert(g *HGrid, parentName string, named map[string]*HGrid) {
	if g.gridName != "" {
		named[g.gridName] = g
	}
	if parentName != "" {
		if p, ok := named[parentName]; ok && p.Ext.contains(&g.Ext) {
			p.children = append(p.children, g)
			return
		}
	} else if g.gridName != "" {
		s.grids = append(s.grids, g)
		return
	}
	for _, p := range s.grids {
		if g.typ != "" && p.typ != g.typ {
			continue
		}
		if p.Ext.contains(&g.Ext) {
			p.insertGrid(g)
			return
		}
	}
	s.grids = append(s.grids, g)
}

func (g *HGrid) insertGrid(sub *HGrid) {
	for _, c := range g.children {
		if c.Ext.contains(&sub.Ext) {
			c.insertGrid(sub)
			return
		}
	}
	g.children = append(g.children, sub)
}

// interpolate is pj_hgrid_interpolate: the bilinear interpolation of the
// shifts at t (radians from the grid's south west node). ok is false
// outside the grid.
func (g *HGrid) interpolate(tlam, tphi float64) (float64, float64, bool) {
	e := &g.Ext
	tlam /= e.ResX
	var ilam, iphi int
	if !math.IsNaN(tlam) {
		ilam = int(math.Floor(tlam))
	}
	tphi /= e.ResY
	if !math.IsNaN(tphi) {
		iphi = int(math.Floor(tphi))
	}
	flam := tlam - float64(ilam)
	fphi := tphi - float64(iphi)
	if ilam < 0 {
		if ilam == -1 && flam > 1-10*relTolerance {
			ilam++
			flam = 0
		} else {
			return 0, 0, false
		}
	} else if in := ilam + 1; in >= g.width {
		if in == g.width && flam < 10*relTolerance {
			ilam--
			flam = 1
		} else {
			return 0, 0, false
		}
	}
	if iphi < 0 {
		if iphi == -1 && fphi > 1-10*relTolerance {
			iphi++
			fphi = 0
		} else {
			return 0, 0, false
		}
	} else if in := iphi + 1; in >= g.height {
		if in == g.height && fphi < 10*relTolerance {
			iphi--
			fphi = 1
		} else {
			return 0, 0, false
		}
	}
	f00lon, f00lat := g.valueAt(ilam, iphi)
	f10lon, f10lat := g.valueAt(ilam+1, iphi)
	f01lon, f01lat := g.valueAt(ilam, iphi+1)
	f11lon, f11lat := g.valueAt(ilam+1, iphi+1)
	m10 := flam
	m11 := m10
	m01 := 1 - flam
	m00 := m01
	m11 *= fphi
	m01 *= fphi
	fphi = 1 - fphi
	m00 *= fphi
	m10 *= fphi
	vlam := m00*float64(f00lon) + m10*float64(f10lon) + m01*float64(f01lon) + m11*float64(f11lon)
	vphi := m00*float64(f00lat) + m10*float64(f10lat) + m01*float64(f01lat) + m11*float64(f11lat)
	return vlam, vphi, true
}

// findGrid returns the first grid of the sets that holds the point.
func findGrid(sets []*Set, lam, phi float64) *HGrid {
	for _, s := range sets {
		if g := s.GridAt(lam, phi); g != nil {
			return g
		}
	}
	return nil
}

// Apply shifts geographic coordinates (radians) through the grid files,
// forward or inverse, as PROJ's pj_hgrid_apply. ok is false when the
// point is outside every grid or the inverse does not converge.
func Apply(sets []*Set, lam, phi float64, inverse bool) (float64, float64, bool) {
	g := findGrid(sets, lam, phi)
	if g == nil {
		return math.NaN(), math.NaN(), false
	}
	return applyInternal(sets, g, lam, phi, inverse)
}

func applyInternal(sets []*Set, g *HGrid, lam, phi float64, inverse bool) (float64, float64, bool) {
	const maxIterations = 10
	const toltol = 1e-12 * 1e-12
	e := &g.Ext
	eps := (e.ResX + e.ResY) * relTolerance
	tblam := lam - e.West
	if tblam+eps < 0 {
		tblam += 2 * math.Pi
	} else if tblam-eps > e.East-e.West {
		tblam -= 2 * math.Pi
	}
	tbphi := phi - e.South
	tlam, tphi, ok := g.interpolate(tblam, tbphi)
	if !ok {
		return math.NaN(), math.NaN(), false
	}
	if !inverse {
		return lam + tlam, phi + tphi, true
	}
	tlam = tblam - tlam
	tphi = tbphi - tphi
	i := maxIterations
	var difLam, difPhi float64
	delOK := true
	for {
		dlam, dphi, ok := g.interpolate(tlam, tphi)
		delOK = ok
		if !ok {
			// possibly outside the first guess: try the grid there
			plam, pphi := tlam+e.West, tphi+e.South
			ng := findGrid(sets, plam, pphi)
			if ng == nil || ng == g {
				break
			}
			g = ng
			e = &g.Ext
			tlam, tphi = plam-e.West, pphi-e.South
			tblam = lam - e.West
			if tblam+eps < 0 {
				tblam += 2 * math.Pi
			} else if tblam-eps > e.East-e.West {
				tblam -= 2 * math.Pi
			}
			tbphi = phi - e.South
			difLam, difPhi = math.MaxFloat64, math.MaxFloat64
		} else {
			difLam = tlam + dlam - tblam
			difPhi = tphi + dphi - tbphi
			tlam -= difLam
			tphi -= difPhi
		}
		i--
		if i == 0 || !(difLam*difLam+difPhi*difPhi > toltol) {
			break
		}
	}
	if i == 0 {
		return math.NaN(), math.NaN(), false
	}
	_ = delOK // PROJ logs and uses the first approximation at a grid edge
	return adjlon(tlam + e.West), tphi + e.South, true
}

func adjlon(lon float64) float64 {
	if math.Abs(lon) < math.Pi+1e-12 {
		return lon
	}
	lon += math.Pi
	lon -= 2 * math.Pi * math.Floor(lon/(2*math.Pi))
	return lon - math.Pi
}
