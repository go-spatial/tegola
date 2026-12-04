// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package grid

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// This file ports PROJ's generic grids (GTiffGenericGridShiftSet in
// grids.cpp) and the horizontal part of the gridshift method
// (transformations/gridshift.cpp): HORIZONTAL_OFFSET and
// GEOGRAPHIC_3D_OFFSET grids in geographic coordinates, with
// ELLIPSOIDAL_HEIGHT_OFFSET grids for the height, bilinear or
// biquadratic interpolation.

// GGrid is one grid (IFD) of a generic grid file. Values are held per
// sample as PROJ reads them: float32 after the offset and scale.
type GGrid struct {
	Name          string
	Ext           Extent
	width, height int
	vals          [][]float32 // per sample, row y from the south
	md            metadata
	first         *GGrid // the file's first grid, for metadata it lacks
	children      []*GGrid
	gridName      string
	hasNoData     bool
	noData        float32
	// what decides whether PROJ's fast read path (which does not look
	// for nodata) is taken
	block256, contig, float32Data, scaled bool
	bottomUp                              bool
}

func (g *GGrid) metadataItem(key string, sample int) string {
	v := g.md.item(sample, key)
	if v == "" && g.first != nil {
		return g.first.md.item(sample, key)
	}
	return v
}

func (g *GGrid) typ() string { return g.metadataItem("TYPE", -1) }

// GSet is the content of one generic grid file.
type GSet struct {
	Name  string
	grids []*GGrid
}

// OpenGeneric reads a generic grid file (GeoTIFF) held in memory.
func OpenGeneric(name string, data []byte) (*GSet, error) {
	t, err := parseTIFF(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %v (only GeoTIFF grids are supported)", name, err)
	}
	s := &GSet{Name: name}
	named := map[string]*GGrid{}
	for ifdIdx, d := range t.ifds {
		hg, im, md, err := t.nextGrid(name, d)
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
		g := &GGrid{Name: name, Ext: hg.Ext, width: hg.width, height: hg.height, md: md,
			block256: im.blockW == 256 && im.blockH == 256, contig: im.planar == planarContig || im.samples == 1,
			float32Data: im.format == sampleFloat && im.bits == 32, scaled: md.scale != nil}
		if s, ok := d.strings[tagGDALNoData]; ok {
			if v, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				g.noData, g.hasNoData = float32(v), true
			}
		}
		if m := d.floats[tagModelTransform]; len(m) == 16 {
			g.bottomUp = -m[5] < 0
		} else if ps := d.floats[tagModelPixelScale]; len(ps) == 3 {
			g.bottomUp = ps[1] < 0
		}
		if err := t.loadSamples(g, im); err != nil {
			return nil, fmt.Errorf("%s: %v", name, err)
		}
		g.gridName = md.item(-1, "grid_name")
		if len(s.grids) > 0 && md.item(-1, "TYPE") == "" && s.grids[0].md.item(-1, "TYPE") != "" {
			g.first = s.grids[0]
		}
		s.insert(g, md.item(-1, "parent_grid_name"), named)
	}
	if len(s.grids) == 0 {
		return nil, fmt.Errorf("%s: no grid", name)
	}
	return s, nil
}

// loadSamples decodes every sample of an IFD (GTiffGrid::readValue).
func (t *tiffFile) loadSamples(g *GGrid, im *image) error {
	n := im.width * im.height
	g.vals = make([][]float32, im.samples)
	for s := range g.vals {
		g.vals[s] = make([]float32, n)
	}
	bpr, bpc := im.blocksPerRow(), im.blocksPerCol()
	nblocks := bpr * bpc
	spp := im.samples
	planes := 1
	if im.planar == planarSeparate {
		spp, planes = 1, im.samples
	}
	for p := 0; p < planes; p++ {
		for b := 0; b < nblocks; b++ {
			buf, err := t.readBlock(im, b+p*nblocks)
			if err != nil {
				return err
			}
			bx, by := b%bpr, b/bpr
			for yy := 0; yy < im.blockH; yy++ {
				yTIFF := by*im.blockH + yy
				if yTIFF >= im.height {
					break
				}
				y := im.height - 1 - yTIFF
				if g.bottomUp {
					y = yTIFF
				}
				for xx := 0; xx < im.blockW; xx++ {
					x := bx*im.blockW + xx
					if x >= im.width {
						break
					}
					for k := 0; k < spp; k++ {
						sample := p + k
						raw := im.value(buf, (yy*im.blockW+xx)*spp+k, t.bo)
						v := float32(raw)
						if (!g.hasNoData || float32(raw) != g.noData) && sample < len(g.md.scale) {
							v = float32(raw*g.md.scale[sample] + g.md.offset[sample])
						}
						g.vals[sample][y*im.width+x] = v
					}
				}
			}
		}
	}
	return nil
}

func (s *GSet) insert(g *GGrid, parentName string, named map[string]*GGrid) {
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
	typ := g.typ()
	for _, p := range s.grids {
		if typ != "" && p.typ() != typ {
			continue
		}
		if p.Ext.contains(&g.Ext) {
			p.insertGrid(g)
			return
		}
	}
	s.grids = append(s.grids, g)
}

func (g *GGrid) insertGrid(sub *GGrid) {
	for _, c := range g.children {
		if c.Ext.contains(&sub.Ext) {
			c.insertGrid(sub)
			return
		}
	}
	g.children = append(g.children, sub)
}

func (g *GGrid) gridAt(x, y float64) *GGrid {
	for _, c := range g.children {
		if isPointInExtent(x, y, &c.Ext, 0) {
			return c.gridAt(x, y)
		}
	}
	return g
}

// gridAt is GenericShiftGridSet::gridAt with a type.
func (s *GSet) gridAt(typ string, x, y float64) *GGrid {
	for _, g := range s.grids {
		if g.typ() != typ {
			continue
		}
		if isPointInExtent(x, y, &g.Ext, 0) {
			return g.gridAt(x, y)
		}
	}
	return nil
}

// gridInfo is gridshift's per grid GridInfo.
type gridInfo struct {
	idxX, idxY, idxZ int
	eastingNorthing  bool
	bilinear         bool
	ok               bool
	idxXYZ           [3]int
	nsamples         int
	sampleContiguous bool // the requested samples are consecutive
}

// GridShift is one +proj=gridshift step, horizontal (and height) only.
type GridShift struct {
	sets          []*GSet
	mainType      string
	auxType       string
	mainIsGeog3D  bool
	hasHorizontal bool
	hasGeog3D     bool
	skipZ         bool
	interpolation string
	infos         map[*GGrid]*gridInfo
}

// NewGridShift prepares a gridshift step over the grid files, as
// checkGridTypes does. interpolation is the +interpolation parameter
// ("" when absent).
func NewGridShift(sets []*GSet, skipZ bool, interpolation string) (*GridShift, error) {
	q := &GridShift{sets: sets, skipZ: skipZ, interpolation: interpolation, infos: map[*GGrid]*gridInfo{}}
	var hasEllH, hasV2V, hasG2V bool
	var offX, offY string
	n := 0
	for _, s := range sets {
		for _, g := range s.grids {
			n++
			switch t := g.typ(); t {
			case "HORIZONTAL_OFFSET":
				q.hasHorizontal = true
				if offX == "" {
					offX = g.metadataItem("constant_offset", 0)
				}
				if offY == "" {
					offY = g.metadataItem("constant_offset", 1)
				}
			case "GEOGRAPHIC_3D_OFFSET":
				q.hasGeog3D = true
			case "ELLIPSOIDAL_HEIGHT_OFFSET":
				hasEllH = true
			case "VERTICAL_OFFSET_VERTICAL_TO_VERTICAL":
				hasV2V = true
			case "VERTICAL_OFFSET_GEOGRAPHIC_TO_VERTICAL":
				hasG2V = true
			case "":
				return nil, errors.New("missing TYPE metadata item in grid(s)")
			default:
				return nil, errors.New("unhandled value for TYPE metadata item in grid(s)")
			}
			if !g.Ext.Geographic {
				return nil, errors.New("grids in projected coordinates are not supported")
			}
		}
	}
	if offX != "" || offY != "" {
		return nil, errors.New("grids with a constant offset are not supported")
	}
	if hasV2V || hasG2V {
		return nil, errors.New("vertical grids are not supported")
	}
	switch {
	case q.hasGeog3D:
		q.mainIsGeog3D = true
		q.mainType = "GEOGRAPHIC_3D_OFFSET"
	case !q.hasHorizontal:
		return nil, errors.New("no horizontal offset grid")
	default:
		q.mainType = "HORIZONTAL_OFFSET"
	}
	if q.hasHorizontal && hasEllH {
		q.auxType = "ELLIPSOIDAL_HEIGHT_OFFSET"
	}
	// gridInfo of every grid, now, so that Apply only reads
	for _, s := range sets {
		for _, g := range s.grids {
			q.setInfo(g, g.typ())
		}
	}
	return q, nil
}

// setInfo computes the GridInfo of a grid and its subgrids, which are
// found (and read) with the type of their top level grid.
func (q *GridShift) setInfo(g *GGrid, typ string) {
	q.infos[g] = q.info(g, typ)
	for _, c := range g.children {
		q.setInfo(c, typ)
	}
}

// info is the start of grid_interpolate: which samples, which
// interpolation.
func (q *GridShift) info(g *GGrid, typ string) *gridInfo {
	gi := &gridInfo{idxX: -1, idxY: -1, idxZ: -1}
	spp := len(g.vals)
	for i := 0; i < spp; i++ {
		desc := g.metadataItem("DESCRIPTION", i)
		unit := g.metadataItem("UNITTYPE", i)
		switch desc {
		case "latitude_offset":
			gi.idxY = i
			if unit != "" && unit != "arc-second" {
				return gi
			}
		case "longitude_offset":
			gi.idxX = i
			if unit != "" && unit != "arc-second" {
				return gi
			}
		case "ellipsoidal_height_offset", "geoid_undulation", "hydroid_height", "vertical_offset":
			gi.idxZ = i
			if unit != "" && unit != "metre" {
				return gi
			}
		}
	}
	if spp >= 2 && gi.idxY < 0 && gi.idxX < 0 && typ == "HORIZONTAL_OFFSET" {
		gi.idxX, gi.idxY = 1, 0
	}
	if (typ == "HORIZONTAL_OFFSET" || typ == "GEOGRAPHIC_3D_OFFSET") && (gi.idxY < 0 || gi.idxX < 0) {
		return gi
	}
	if (typ == "ELLIPSOIDAL_HEIGHT_OFFSET" || typ == "GEOGRAPHIC_3D_OFFSET") && gi.idxZ < 0 {
		return gi
	}
	interp := q.interpolation
	if interp == "" {
		interp = g.metadataItem("interpolation_method", -1)
	}
	if interp == "" {
		interp = "bilinear"
	}
	if interp != "bilinear" && interp != "biquadratic" {
		return gi
	}
	if q.skipZ {
		gi.idxZ = -1
	}
	gi.bilinear = interp == "bilinear" || g.width < 3 || g.height < 3
	if gi.idxX == 1 && gi.idxY == 0 {
		gi.idxXYZ = [3]int{0, 1, gi.idxZ}
	} else {
		gi.idxXYZ = [3]int{gi.idxX, gi.idxY, gi.idxZ}
	}
	switch {
	case gi.idxX >= 0 && gi.idxY >= 0:
		gi.nsamples = 2
		if gi.idxZ >= 0 {
			gi.nsamples = 3
		}
		gi.sampleContiguous = gi.idxXYZ[1] == gi.idxXYZ[0]+1 &&
			(gi.nsamples == 2 || gi.idxXYZ[2] == gi.idxXYZ[0]+2)
	case gi.idxZ >= 0:
		gi.nsamples = 1
		gi.sampleContiguous = true
	}
	gi.ok = true
	return gi
}

// isNodataAt reports whether PROJ would see nodata among the window of
// nodes (x0, y0) to (x0+nx-1, y0+ny-1), for the samples read. PROJ's
// fast path (one 256x256 block, contiguous float32 samples, no nodata
// value, no scale) does not look; the general path does.
func (g *GGrid) isNodataAt(gi *gridInfo, x0, y0, nx, ny int, samples []int) bool {
	tiffRow := func(y int) int {
		if g.bottomUp {
			return y
		}
		return g.height - 1 - y
	}
	if g.block256 && g.contig && g.float32Data && x0/256 == (x0+nx-1)/256 &&
		tiffRow(y0)/256 == tiffRow(y0+ny-1)/256 && !g.hasNoData && !g.scaled && gi.sampleContiguous {
		return false
	}
	for y := y0; y < y0+ny; y++ {
		for x := x0; x < x0+nx; x++ {
			for _, s := range samples {
				v := g.vals[s][y*g.width+x]
				if (g.hasNoData && v == g.noData) || v != v {
					return true
				}
			}
		}
	}
	return false
}

// interpolate is gridshift's grid_interpolate. It returns the shifts in
// radians (and metres for z), whether the interpolation is biquadratic,
// and ok false outside the grid or on nodata.
func (g *GGrid) interpolate(gi *gridInfo, x, y float64) (vx, vy, vz float64, biquadratic, ok bool) {
	if gi == nil || !gi.ok {
		return 0, 0, 0, false, false
	}
	biquadratic = !gi.bilinear
	e := &g.Ext
	fx := (x - e.West) / e.ResX
	var ix, iy int
	if !math.IsNaN(fx) {
		ix = int(math.Floor(fx))
	}
	fy := (y - e.South) / e.ResY
	if !math.IsNaN(fy) {
		iy = int(math.Floor(fy))
	}
	frx := fx - float64(ix)
	fry := fy - float64(iy)
	if ix < 0 {
		if ix == -1 && frx > 1-10*relTolerance {
			ix++
			frx = 0
		} else {
			return 0, 0, 0, biquadratic, false
		}
	} else if in := ix + 1; in >= g.width {
		if in == g.width && frx < 10*relTolerance {
			ix--
			frx = 1
		} else {
			return 0, 0, 0, biquadratic, false
		}
	}
	if iy < 0 {
		if iy == -1 && fry > 1-10*relTolerance {
			iy++
			fry = 0
		} else {
			return 0, 0, 0, biquadratic, false
		}
	} else if in := iy + 1; in >= g.height {
		if in == g.height && fry < 10*relTolerance {
			iy--
			fry = 1
		} else {
			return 0, 0, 0, biquadratic, false
		}
	}
	var samples [3]int
	ns := 0
	if gi.idxX >= 0 && gi.idxY >= 0 {
		samples[0], samples[1] = gi.idxX, gi.idxY
		ns = 2
	}
	if gi.idxZ >= 0 {
		samples[ns] = gi.idxZ
		ns++
	}
	at := func(s, x, y int) float64 { return float64(g.vals[s][y*g.width+x]) }
	if gi.bilinear {
		if ns > 0 && g.isNodataAt(gi, ix, iy, 2, 2, samples[:ns]) {
			return 0, 0, 0, biquadratic, false
		}
		m10 := frx
		m11 := m10
		m01 := 1 - frx
		m00 := m01
		m11 *= fry
		m01 *= fry
		fry = 1 - fry
		m00 *= fry
		m10 *= fry
		bil := func(s int) float64 {
			return m00*at(s, ix, iy) + m10*at(s, ix+1, iy) + m01*at(s, ix, iy+1) + m11*at(s, ix+1, iy+1)
		}
		if gi.idxX >= 0 && gi.idxY >= 0 {
			vx, vy = bil(gi.idxX), bil(gi.idxY)
		}
		if gi.idxZ >= 0 {
			vz = bil(gi.idxZ)
		}
	} else {
		if (frx <= 0.5 && ix > 0) || ix+2 == g.width {
			ix--
			frx++
		}
		if (fry <= 0.5 && iy > 0) || iy+2 == g.height {
			iy--
			fry++
		}
		if ns > 0 && g.isNodataAt(gi, ix, iy, 3, 3, samples[:ns]) {
			return 0, 0, 0, biquadratic, false
		}
		q := func(t, f0, f1, f2 float64) float64 {
			df0 := f1 - f0
			df1 := f2 - f1
			d2f0 := df1 - df0
			return f0 + t*df0 + 0.5*t*(t-1.0)*d2f0
		}
		biq := func(s int) float64 {
			var r [3]float64
			for j := 0; j <= 2; j++ {
				r[j] = q(frx, at(s, ix, iy+j), at(s, ix+1, iy+j), at(s, ix+2, iy+j))
			}
			return q(fry, r[0], r[1], r[2])
		}
		if gi.idxX >= 0 && gi.idxY >= 0 {
			vx, vy = biq(gi.idxX), biq(gi.idxY)
		}
		if gi.idxZ >= 0 {
			vz = biq(gi.idxZ)
		}
	}
	if gi.idxX >= 0 && gi.idxY >= 0 && !gi.eastingNorthing {
		const conv = 1. / 3600 / 180 * math.Pi
		vx *= conv
		vy *= conv
	}
	return vx, vy, vz, biquadratic, true
}

func (q *GridShift) findGrid(typ string, x, y float64) *GGrid {
	for _, s := range q.sets {
		if g := s.gridAt(typ, x, y); g != nil {
			return g
		}
	}
	return nil
}

func normalizeX(g *GGrid, x float64) float64 {
	e := &g.Ext
	if e.Geographic {
		eps := (e.ResX + e.ResY) * relTolerance
		if x < e.West-eps {
			x += 2 * math.Pi
		} else if x > e.East+eps {
			x -= 2 * math.Pi
		}
	}
	return x
}

func (q *GridShift) applyInternal(typ string, verticalOnly bool, x, y, z float64, inverse bool, g *GGrid) (float64, float64, float64, bool) {
	nx := normalizeX(g, x)
	ny := y
	sx, sy, sz, biq, ok := g.interpolate(q.infos[g], nx, ny)
	if !ok {
		return 0, 0, 0, false
	}
	if !inverse {
		return x + sx, y + sy, z + sz, true
	}
	if verticalOnly {
		return x, y, z - sz, true
	}
	gx, gy := nx-sx, ny-sy
	if !biq {
		const toltol = 1e-12 * 1e-12
		i := 10
		var dx, dy float64
		for {
			sx, sy, sz, biq, ok = g.interpolate(q.infos[g], gx, gy)
			if !ok {
				ng := q.findGrid(typ, gx, gy)
				if ng == nil || ng == g {
					break
				}
				g = ng
				nx = normalizeX(g, x)
				dx, dy = math.MaxFloat64, math.MaxFloat64
			} else {
				dx = gx + sx - nx
				dy = gy + sy - ny
				gx -= dx
				gy -= dy
			}
			i--
			if i == 0 || !(dx*dx+dy*dy > toltol) {
				break
			}
		}
		if i == 0 {
			return 0, 0, 0, false
		}
		// at a grid edge PROJ keeps the first approximation, and the last
		// height shift it computed (none when it failed)
		if !ok {
			sz = 0
		}
	}
	ox := gx
	if g.Ext.Geographic {
		ox = adjlon(gx)
	}
	return ox, gy, z - sz, true
}

// Apply runs the step on geographic coordinates (radians) and height
// (metres), forward or inverse, as gridshiftData::apply.
func (q *GridShift) Apply(x, y, z float64, inverse bool) (float64, float64, float64, bool) {
	typ := q.mainType
	foundGeog3D := false
	g := q.findGrid(typ, x, y)
	if g == nil {
		if q.mainIsGeog3D && q.hasHorizontal {
			typ = "HORIZONTAL_OFFSET"
			g = q.findGrid(typ, x, y)
		}
		if g == nil {
			return 0, 0, 0, false
		}
	} else if q.mainIsGeog3D {
		foundGeog3D = true
	}
	ox, oy, oz, ok := q.applyInternal(typ, !(q.hasGeog3D || q.hasHorizontal), x, y, z, inverse, g)
	if !ok {
		return 0, 0, 0, false
	}
	if !foundGeog3D && q.auxType != "" {
		g := q.findGrid(q.auxType, ox, oy)
		if g == nil {
			return 0, 0, 0, false
		}
		ox, oy, oz, ok = q.applyInternal(q.auxType, true, ox, oy, oz, inverse, g)
		if !ok {
			return 0, 0, 0, false
		}
	}
	return ox, oy, oz, true
}
