// Package fgdb is a tegola provider for Esri file geodatabases (.gdb
// directories and zips of them), read with the pure Go
// github.com/go-spatial/fgdb.
//
// It is a standard provider: the features of a tile are found through the
// feature class's spatial index and tegola reprojects, clips and encodes
// them. A feature class may be in any coordinate reference system.
package fgdb

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	gdb "github.com/go-spatial/fgdb"
	"github.com/go-spatial/geom"
	"github.com/go-spatial/tegola/basic"
	"github.com/go-spatial/tegola/dict"
	"github.com/go-spatial/tegola/internal/log"
	"github.com/go-spatial/tegola/provider"
)

// Name is the provider type in the config.
const Name = "fgdb"

// config keys
const (
	ConfigKeyFilePath  = "filepath"
	ConfigKeyLayers    = "layers"
	ConfigKeyLayerName = "name"
	ConfigKeyTablename = "tablename"
	ConfigKeyFields    = "fields"
	ConfigKeySRID      = "srid"
	ConfigKeySRS       = "srs"
	ConfigKeyOnlyField = "only_field"
	ConfigKeyOnlyValue = "only_values"
)

// AllFields in a layer's fields asks for every field as a tag.
const AllFields = "*"

func init() {
	provider.Register(provider.TypeStd.Prefix()+Name, NewTileProvider, Cleanup)
}

var providers []*Provider

// Cleanup closes the geodatabases of every provider.
func Cleanup() {
	for _, p := range providers {
		p.Close()
	}
	providers = nil
}

// Provider serves layers from one file geodatabase.
type Provider struct {
	db     *gdb.DB
	layers map[string]*Layer
}

// Layer is one feature class served as a layer.
type Layer struct {
	name      string
	tablename string
	table     *gdb.Table
	geomType  geom.Geometry
	srid      uint64
	// fields are the indexes of the tag fields in a row
	fields []int
	// read is fields and, when the layer is filtered, the filter's field
	read []int
	// onlyField is the index of the field the layer is filtered by (-1
	// for none) and only the values of it that are served
	onlyField int
	only      map[int64]bool
}

func (l Layer) Name() string            { return l.name }
func (l Layer) GeomType() geom.Geometry { return l.geomType }
func (l Layer) SRID() uint64            { return l.srid }

// NewTileProvider creates a provider from its config:
//
//	filepath (string): [Required] the .gdb directory, or a .zip holding one
//	layers (map array): [Optional] without layers, every feature class is
//		served under its own name with all of its fields
//
//		name (string): [Required] the name of the layer
//		tablename (string): [Optional] the feature class; defaults to name
//		fields ([]string): [Optional] fields to add as tags; ["*"] for all
//		only_field (string), only_values ([]int): [Optional] serve only the
//			features whose only_field holds one of only_values, for example
//			a layer of a few subtypes to show at low zoom
//		srid (int): [Optional] the SRID of the feature class, in place of the
//			one the geodatabase gives
//		srs (string): [Optional] a definition of the coordinate reference
//			system (WKT, PROJ string or "EPSG:2231"), in place of the one
//			the geodatabase gives
func NewTileProvider(config dict.Dicter, maps []provider.Map) (provider.Tiler, error) {
	path, err := config.String(ConfigKeyFilePath, nil)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, fmt.Errorf("fgdb: %q is required", ConfigKeyFilePath)
	}
	db, err := gdb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("fgdb: %w", err)
	}
	p := &Provider{db: db, layers: map[string]*Layer{}}

	var layerConfs []dict.Dicter
	if _, has := config.Interface(ConfigKeyLayers); has {
		if layerConfs, err = config.MapSlice(ConfigKeyLayers); err != nil {
			db.Close()
			return nil, err
		}
	}
	if len(layerConfs) == 0 {
		// every feature class
		for _, ti := range db.Tables() {
			t, err := db.Table(ti.Name)
			if err != nil {
				log.Warnf("fgdb: %v: %v", ti.Name, err)
				continue
			}
			if t.GeomField < 0 {
				continue
			}
			l, err := newLayer(ti.Name, ti.Name, t, []string{AllFields}, 0, "")
			if err != nil {
				log.Warnf("fgdb: %v", err)
				continue
			}
			p.layers[l.name] = l
		}
		if len(p.layers) == 0 {
			db.Close()
			return nil, fmt.Errorf("fgdb: %v has no feature class that can be served", path)
		}
	}
	for i, lc := range layerConfs {
		name, err := lc.String(ConfigKeyLayerName, nil)
		if err != nil || name == "" {
			db.Close()
			return nil, fmt.Errorf("fgdb: layer %v has no %q", i, ConfigKeyLayerName)
		}
		if _, dup := p.layers[name]; dup {
			db.Close()
			return nil, fmt.Errorf("fgdb: layer name %q is used twice", name)
		}
		tablename := name
		if tablename, err = lc.String(ConfigKeyTablename, &tablename); err != nil {
			db.Close()
			return nil, err
		}
		fields, err := lc.StringSlice(ConfigKeyFields)
		if err != nil {
			var missing dict.ErrKeyRequired
			if !errors.As(err, &missing) {
				db.Close()
				return nil, fmt.Errorf("fgdb: layer %q: %w", name, err)
			}
		}
		srid := 0
		if srid, err = lc.Int(ConfigKeySRID, &srid); err != nil {
			db.Close()
			return nil, err
		}
		srs := ""
		if srs, err = lc.String(ConfigKeySRS, &srs); err != nil {
			db.Close()
			return nil, err
		}
		t, err := db.Table(tablename)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("fgdb: layer %q: %w", name, err)
		}
		l, err := newLayer(name, tablename, t, fields, uint64(srid), srs)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("fgdb: %w", err)
		}
		onlyField := ""
		if onlyField, err = lc.String(ConfigKeyOnlyField, &onlyField); err != nil {
			db.Close()
			return nil, err
		}
		if onlyField != "" {
			values, err := lc.IntSlice(ConfigKeyOnlyValue)
			if err != nil {
				db.Close()
				return nil, fmt.Errorf("fgdb: layer %q: %w", name, err)
			}
			if err := l.setOnly(onlyField, values); err != nil {
				db.Close()
				return nil, fmt.Errorf("fgdb: %w", err)
			}
		}
		p.layers[name] = l
	}
	providers = append(providers, p)
	return p, nil
}

func newLayer(name, tablename string, t *gdb.Table, fields []string, srid uint64, srs string) (*Layer, error) {
	if t.GeomField < 0 {
		return nil, fmt.Errorf("layer %q: %v has no geometry", name, tablename)
	}
	l := &Layer{name: name, tablename: tablename, table: t, onlyField: -1}
	defer func() { l.read = l.fields }()
	var err error
	if l.geomType, err = geomTypeFor(t.GeometryType); err != nil {
		return nil, fmt.Errorf("layer %q: %w", name, err)
	}
	if l.srid, err = sridFor(t, srid, srs); err != nil {
		return nil, fmt.Errorf("layer %q: %w", name, err)
	}
	for _, f := range fields {
		if f == AllFields {
			l.fields = l.fields[:0]
			for i, fd := range t.Fields {
				if i == t.GeomField || i == t.OIDField || !taggable(fd.Type) {
					continue
				}
				l.fields = append(l.fields, i)
			}
			break
		}
		i := t.FieldIndex(f)
		if i < 0 {
			return nil, fmt.Errorf("layer %q: %v has no field %q", name, tablename, f)
		}
		if i == t.GeomField {
			continue
		}
		l.fields = append(l.fields, i)
	}
	return l, nil
}

// sridFor finds the SRID tegola reprojects the feature class from. A
// coordinate reference system that no registry knows by code is registered
// from the geodatabase's own definition.
func sridFor(t *gdb.Table, srid uint64, srs string) (uint64, error) {
	switch {
	case srs != "" && srid != 0:
		return srid, basic.RegisterCRS(srid, srs)
	case srs != "":
		return basic.RegisterCRSDefinition(srs)
	case srid != 0:
		if !basic.KnownSRID(srid) {
			return 0, fmt.Errorf("srid %v is not an EPSG or Esri code; define it with %q", srid, ConfigKeySRS)
		}
		return srid, nil
	}
	if t.SRS == nil {
		return 0, fmt.Errorf("the feature class has no spatial reference; set %q or %q", ConfigKeySRID, ConfigKeySRS)
	}
	if t.SRS.Code > 0 && basic.KnownSRID(uint64(t.SRS.Code)) {
		return uint64(t.SRS.Code), nil
	}
	if t.SRS.WKT == "" {
		return 0, fmt.Errorf("the spatial reference has no usable code (%v) and no definition; set %q", t.SRS.Code, ConfigKeySRS)
	}
	id, err := basic.RegisterCRSDefinition(t.SRS.WKT)
	if err != nil {
		return 0, fmt.Errorf("the spatial reference can not be used (set %q): %w", ConfigKeySRS, err)
	}
	return id, nil
}

func geomTypeFor(t gdb.GeomType) (geom.Geometry, error) {
	switch t {
	case gdb.GeomPoint:
		return geom.Point{}, nil
	case gdb.GeomMultiPoint:
		return geom.MultiPoint{}, nil
	case gdb.GeomLineString, gdb.GeomCircularString, gdb.GeomCompoundCurve:
		return geom.LineString{}, nil
	case gdb.GeomMultiLineString, gdb.GeomMultiCurve:
		return geom.MultiLineString{}, nil
	case gdb.GeomPolygon, gdb.GeomCurvePolygon, gdb.GeomTriangle:
		return geom.Polygon{}, nil
	case gdb.GeomMultiPolygon, gdb.GeomMultiSurface, gdb.GeomPolyhedralSurface, gdb.GeomTIN:
		return geom.MultiPolygon{}, nil
	}
	return nil, fmt.Errorf("geometry type %v is not supported", t)
}

func taggable(t gdb.FieldType) bool {
	switch t {
	case gdb.FieldGeometry, gdb.FieldBinary, gdb.FieldRaster:
		return false
	}
	return true
}

// Close closes the geodatabase.
func (p *Provider) Close() error { return p.db.Close() }

// Layers returns the layers, by name.
func (p *Provider) Layers() ([]provider.LayerInfo, error) {
	ls := make([]provider.LayerInfo, 0, len(p.layers))
	for _, l := range p.layers {
		ls = append(ls, *l)
	}
	sort.Slice(ls, func(i, j int) bool { return ls[i].Name() < ls[j].Name() })
	return ls, nil
}

// LayerFields returns the tag fields of a layer, for TileJSON.
func (p *Provider) LayerFields(ctx context.Context, layerName string) (map[string]any, error) {
	l, ok := p.layers[layerName]
	if !ok {
		return nil, fmt.Errorf("fgdb: no layer %q", layerName)
	}
	fields := make(map[string]any, len(l.fields))
	for _, i := range l.fields {
		f := l.table.Fields[i]
		switch f.Type {
		case gdb.FieldInt16, gdb.FieldInt32, gdb.FieldFloat32, gdb.FieldFloat64:
			fields[f.Name] = "Number"
		default:
			fields[f.Name] = "String"
		}
	}
	return fields, nil
}

// TileFeatures sends every feature of the layer in the tile to fn.
func (p *Provider) TileFeatures(ctx context.Context, layer string, tile provider.Tile, params provider.Params, fn func(f *provider.Feature) error) error {
	l, ok := p.layers[layer]
	if !ok {
		return fmt.Errorf("fgdb: no layer %q", layer)
	}
	ext, tileSRID := tile.BufferedExtent()
	if l.srid != tileSRID {
		var err error
		if ext, err = basic.TransformExtent(tileSRID, l.srid, ext); err != nil {
			return fmt.Errorf("fgdb: layer %q: %w", layer, err)
		}
	}
	t := l.table
	env := gdb.Envelope{MinX: ext.MinX(), MinY: ext.MinY(), MaxX: ext.MaxX(), MaxY: ext.MaxY()}
	n := 0
	for row, err := range t.QueryFields(env, l.read) {
		if err != nil {
			return fmt.Errorf("fgdb: layer %q: %w", layer, err)
		}
		if n++; n&0xff == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if l.onlyField >= 0 {
			v, _ := tagValue(row.Values[l.onlyField])
			if code, isInt := v.(int64); !isInt || !l.only[code] {
				continue
			}
		}
		g, err := toGeom(row.Geometry(t))
		if err != nil {
			log.Debugf("fgdb: layer %v: feature %v: %v", layer, row.FID, err)
			continue
		}
		if g == nil {
			continue
		}
		f := provider.Feature{ID: uint64(row.FID), Geometry: g, SRID: l.srid, Tags: make(map[string]any, len(l.fields))}
		for _, i := range l.fields {
			if tag, ok := tagValue(row.Values[i]); ok {
				f.Tags[t.Fields[i].Name] = tag
			}
		}
		if err := fn(&f); err != nil {
			return err
		}
	}
	return nil
}

// tagValue turns a field value into something a vector tile can hold.
func tagValue(v any) (any, bool) {
	switch v := v.(type) {
	case nil:
		return nil, false
	case int64, float64, string:
		return v, true
	case int16:
		return int64(v), true
	case int32:
		return int64(v), true
	case float32:
		return float64(v), true
	case time.Time:
		return v.Format(time.RFC3339), true
	}
	return nil, false
}

// setOnly makes the layer serve only the features whose field holds one of
// values.
func (l *Layer) setOnly(field string, values []int) error {
	i := l.table.FieldIndex(field)
	if i < 0 {
		return fmt.Errorf("layer %q: %v has no field %q", l.name, l.tablename, field)
	}
	switch l.table.Fields[i].Type {
	case gdb.FieldInt16, gdb.FieldInt32, gdb.FieldInt64:
	default:
		return fmt.Errorf("layer %q: %q is %q for an integer field, and %v is not one", l.name, ConfigKeyOnlyField, field, field)
	}
	l.onlyField, l.only = i, make(map[int64]bool, len(values))
	for _, v := range values {
		l.only[int64(v)] = true
	}
	l.read = append(append([]int{}, l.fields...), i)
	return nil
}

// toGeom converts a geodatabase geometry, with its curves made into lines
// and without Z and M, which a vector tile does not hold. It returns nil
// for an empty geometry.
func toGeom(g *gdb.Geometry) (geom.Geometry, error) {
	if g == nil || g.IsEmpty() {
		return nil, nil
	}
	if g.HasCurves() {
		g = g.Linearize(0)
	}
	switch g.Type {
	case gdb.GeomPoint:
		return geom.Point{g.Points[0].X, g.Points[0].Y}, nil
	case gdb.GeomMultiPoint:
		mp := make(geom.MultiPoint, 0, len(g.Parts))
		for _, p := range g.Parts {
			if len(p.Points) > 0 {
				mp = append(mp, [2]float64{p.Points[0].X, p.Points[0].Y})
			}
		}
		return mp, nil
	case gdb.GeomLineString:
		return geom.LineString(line(g, false)), nil
	case gdb.GeomMultiLineString:
		ml := make(geom.MultiLineString, 0, len(g.Parts))
		for _, p := range g.Parts {
			if ln := line(p, false); len(ln) > 1 {
				ml = append(ml, ln)
			}
		}
		return ml, nil
	case gdb.GeomPolygon, gdb.GeomTriangle:
		return geom.Polygon(rings(g)), nil
	case gdb.GeomMultiPolygon, gdb.GeomPolyhedralSurface, gdb.GeomTIN:
		mp := make(geom.MultiPolygon, 0, len(g.Parts))
		for _, p := range g.Parts {
			if r := rings(p); len(r) > 0 {
				mp = append(mp, r)
			}
		}
		return mp, nil
	}
	return nil, fmt.Errorf("geometry type %v is not supported", strings.ToLower(g.Type.String()))
}

// line returns the vertices of a line. A ring is returned without its
// closing point, as geom holds rings.
func line(g *gdb.Geometry, ring bool) [][2]float64 {
	pts := g.Points
	if ring && len(pts) > 1 && pts[0].X == pts[len(pts)-1].X && pts[0].Y == pts[len(pts)-1].Y {
		pts = pts[:len(pts)-1]
	}
	ln := make([][2]float64, len(pts))
	for i, p := range pts {
		ln[i] = [2]float64{p.X, p.Y}
	}
	return ln
}

func rings(g *gdb.Geometry) [][][2]float64 {
	rs := make([][][2]float64, 0, len(g.Parts))
	for _, p := range g.Parts {
		if r := line(p, true); len(r) > 2 {
			rs = append(rs, r)
		}
	}
	return rs
}
