// Package mssql is a tegola provider for Microsoft SQL Server and Azure SQL,
// including Esri enterprise geodatabases stored there.
//
// SQL Server cannot encode vector tiles itself, so this is a standard
// provider: it selects the features of a tile as WKB and tegola clips and
// encodes them.
//
// The provider only reads. Every connection is set to READ UNCOMMITTED with a
// lock timeout, so a tile query neither takes shared locks nor waits behind a
// writer, and every query has a time limit.
package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	mssqldb "github.com/microsoft/go-mssqldb"

	"github.com/go-spatial/geom"
	"github.com/go-spatial/geom/encoding/wkb"
	"github.com/go-spatial/tegola"
	"github.com/go-spatial/tegola/basic"
	"github.com/go-spatial/tegola/dict"
	"github.com/go-spatial/tegola/internal/log"
	"github.com/go-spatial/tegola/provider"
)

// Name is the provider type in the config.
const Name = "mssql"

// config keys
const (
	ConfigKeyURI             = "uri"
	ConfigKeySRID            = "srid"
	ConfigKeySRS             = "srs"
	ConfigKeyMaxConn         = "max_connections"
	ConfigKeyLockTimeout     = "lock_timeout_ms"
	ConfigKeyQueryTimeout    = "query_timeout_ms"
	ConfigKeyReadUncommitted = "read_uncommitted"
	ConfigKeyLayers          = "layers"
	ConfigKeyLayerName       = "name"
	ConfigKeyTablename       = "tablename"
	ConfigKeySQL             = "sql"
	ConfigKeyFields          = "fields"
	ConfigKeyGeomField       = "geometry_fieldname"
	ConfigKeyGeomIDField     = "id_fieldname"
	ConfigKeyGeomType        = "geometry_type"
	ConfigKeyGeomDatatype    = "geometry_datatype"
	ConfigKeyBranchVersioned = "branch_versioned"
)

// defaults; the field names are the ones an Esri geodatabase uses
const (
	DefaultSRID          = tegola.WebMercator
	DefaultIDField       = "OBJECTID"
	DefaultGeomField     = "Shape"
	DefaultMaxConn       = 4
	DefaultLockTimeout   = 5000
	DefaultQueryTimeout  = 30000
	defaultGeomDatatype  = datatypeGeometry
	defaultReadUncommted = true
)

func init() {
	provider.Register(provider.TypeStd.Prefix()+Name, NewTileProvider, Cleanup)
}

var providers []*Provider

// Cleanup closes the connections of every provider.
func Cleanup() {
	for _, p := range providers {
		p.Close()
	}
	providers = nil
}

// Provider serves layers from one SQL Server database.
type Provider struct {
	db           *sql.DB
	layers       map[string]*Layer
	queryTimeout time.Duration
	// sridMu guards the srid of the layers, which is read late for a table
	// that was empty at the start
	sridMu sync.Mutex
}

// NewTileProvider creates a provider from its config:
//
//	uri (string): [Required] sqlserver://user:password@host:1433?database=name (go-mssqldb URL form)
//	srid (int): [Optional] default SRID of the layers; defaults to 3857
//	max_connections (int): [Optional] defaults to 4
//	lock_timeout_ms (int): [Optional] SET LOCK_TIMEOUT for every connection; defaults to 5000
//	query_timeout_ms (int): [Optional] time limit of one tile query; defaults to 30000
//	read_uncommitted (bool): [Optional] read without shared locks; defaults to true
//
//	layers (table array): [Required]
//		name (string): [Required] the layer name
//		tablename (string): [*Required] the table or view, with its schema (dbo.ElectricDevice)
//		sql (string): [*Required] a query in place of tablename. It must select the id
//			field and the geometry as WKB under the geometry field's name, and use !BBOX!:
//			SELECT OBJECTID, Shape.STAsBinary() AS Shape, name FROM dbo.t WHERE !BBOX!
//		geometry_fieldname (string): [Optional] defaults to Shape
//		id_fieldname (string): [Optional] defaults to OBJECTID
//		fields ([]string): [Optional] columns to add as tags (tablename layers)
//		srid (int): [Optional] SRID of the geometry column; read from the table if not given.
//			Any EPSG or Esri code is understood
//		srs (string): [Optional] definition of the SRID (WKT, PROJ string or "EPSG:2231"),
//			for an SRID that is not an EPSG or Esri code
//		geometry_type (string): [Optional] point, linestring, polygon, multipoint, multilinestring, multipolygon
//		geometry_datatype (string): [Optional] geometry (default) or geography
//		branch_versioned (bool): [Optional] the table is a branch versioned geodatabase
//			class (every Utility Network class is); serve the current state of the default version
//
// *Required: one of tablename and sql.
func NewTileProvider(config dict.Dicter, maps []provider.Map) (provider.Tiler, error) {
	uri, err := config.String(ConfigKeyURI, nil)
	if err != nil {
		return nil, err
	}
	srid := int(DefaultSRID)
	if srid, err = config.Int(ConfigKeySRID, &srid); err != nil {
		return nil, err
	}
	maxConn := DefaultMaxConn
	if maxConn, err = config.Int(ConfigKeyMaxConn, &maxConn); err != nil {
		return nil, err
	}
	lockTimeout := DefaultLockTimeout
	if lockTimeout, err = config.Int(ConfigKeyLockTimeout, &lockTimeout); err != nil {
		return nil, err
	}
	queryTimeout := DefaultQueryTimeout
	if queryTimeout, err = config.Int(ConfigKeyQueryTimeout, &queryTimeout); err != nil {
		return nil, err
	}
	readUncommitted := defaultReadUncommted
	if readUncommitted, err = config.Bool(ConfigKeyReadUncommitted, &readUncommitted); err != nil {
		return nil, err
	}

	connector, err := mssqldb.NewConnector(uri)
	if err != nil {
		// the error can quote the uri, which holds the password
		return nil, errors.New("mssql: the uri is not a valid connection string")
	}
	connector.SessionInitSQL = sessionInitSQL(readUncommitted, lockTimeout)
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(maxConn)

	p := &Provider{
		db:           db,
		layers:       map[string]*Layer{},
		queryTimeout: time.Duration(queryTimeout) * time.Millisecond,
	}
	layers, err := config.MapSlice(ConfigKeyLayers)
	if err != nil {
		db.Close()
		return nil, err
	}
	for i, lc := range layers {
		l, err := newLayer(lc, uint64(srid))
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("mssql: layer %v: %w", i, err)
		}
		if _, dup := p.layers[l.name]; dup {
			db.Close()
			return nil, fmt.Errorf("mssql: layer name %q is used twice", l.name)
		}
		if l.tablename != "" {
			if err = p.checkColumns(l); err != nil {
				db.Close()
				return nil, fmt.Errorf("mssql: layer %q: %w", l.name, err)
			}
		}
		if l.srid == 0 {
			l.srid, err = p.tableSRID(l)
			switch {
			case errors.Is(err, errNoGeometry):
				// an empty table; the SRID is read when it has a row
				log.Warnf("mssql: layer %v: %v has no geometry yet, so its SRID is not known; it is served empty until it has (or set %q)", l.name, l.tablename, ConfigKeySRID)
			case err != nil:
				db.Close()
				return nil, fmt.Errorf("mssql: layer %q: reading the SRID: %w", l.name, err)
			}
		}
		if l.srs != "" {
			if err = basic.RegisterCRS(l.srid, l.srs); err != nil {
				db.Close()
				return nil, fmt.Errorf("mssql: layer %q: %q: %w", l.name, ConfigKeySRS, err)
			}
		}
		if l.srid != 0 && !basic.KnownSRID(l.srid) {
			db.Close()
			return nil, fmt.Errorf("mssql: layer %q: srid %v is not an EPSG or Esri code; define it with %q", l.name, l.srid, ConfigKeySRS)
		}
		p.layers[l.name] = l
	}
	providers = append(providers, p)
	return p, nil
}

func sessionInitSQL(readUncommitted bool, lockTimeoutMS int) string {
	s := "SET LOCK_TIMEOUT " + strconv.Itoa(lockTimeoutMS) + ";"
	if readUncommitted {
		s = "SET TRANSACTION ISOLATION LEVEL READ UNCOMMITTED; " + s
	}
	return s
}

// newLayer reads a layer's config. srid is left at 0 for a table layer whose
// config does not give one.
func newLayer(lc dict.Dicter, defaultSRID uint64) (*Layer, error) {
	l := &Layer{}
	var err error
	if l.name, err = lc.String(ConfigKeyLayerName, nil); err != nil {
		return nil, err
	}
	if l.name == "" {
		return nil, errors.New("the layer has no name")
	}
	empty := ""
	if l.tablename, err = lc.String(ConfigKeyTablename, &empty); err != nil {
		return nil, err
	}
	if l.sql, err = lc.String(ConfigKeySQL, &empty); err != nil {
		return nil, err
	}
	if (l.tablename == "") == (l.sql == "") {
		return nil, fmt.Errorf("layer %q needs one of %q and %q", l.name, ConfigKeyTablename, ConfigKeySQL)
	}
	l.idField, l.geomField, l.geomDatatype = DefaultIDField, DefaultGeomField, defaultGeomDatatype
	if l.idField, err = lc.String(ConfigKeyGeomIDField, &l.idField); err != nil {
		return nil, err
	}
	if l.geomField, err = lc.String(ConfigKeyGeomField, &l.geomField); err != nil {
		return nil, err
	}
	if l.geomDatatype, err = lc.String(ConfigKeyGeomDatatype, &l.geomDatatype); err != nil {
		return nil, err
	}
	l.geomDatatype = strings.ToLower(l.geomDatatype)
	if l.geomDatatype != datatypeGeometry && l.geomDatatype != datatypeGeography {
		return nil, fmt.Errorf("layer %q: %q is %q; it has to be geometry or geography", l.name, ConfigKeyGeomDatatype, l.geomDatatype)
	}
	if l.fields, err = lc.StringSlice(ConfigKeyFields); err != nil {
		return nil, err
	}
	if l.branchVersioned, err = lc.Bool(ConfigKeyBranchVersioned, &l.branchVersioned); err != nil {
		return nil, err
	}
	gtype := ""
	if gtype, err = lc.String(ConfigKeyGeomType, &gtype); err != nil {
		return nil, err
	}
	if l.geomType, err = geomTypeFor(gtype); err != nil {
		return nil, fmt.Errorf("layer %q: %w", l.name, err)
	}
	srid := 0
	if srid, err = lc.Int(ConfigKeySRID, &srid); err != nil {
		return nil, err
	}
	l.srid = uint64(srid)
	if l.srs, err = lc.String(ConfigKeySRS, &l.srs); err != nil {
		return nil, err
	}
	if l.sql != "" {
		if l.branchVersioned {
			return nil, fmt.Errorf("layer %q: %q only applies to a %q layer; a query filters the branch itself", l.name, ConfigKeyBranchVersioned, ConfigKeyTablename)
		}
		if l.srid == 0 {
			l.srid = defaultSRID
		}
	} else {
		l.sql = tableSQL(l)
	}
	return l, nil
}

func geomTypeFor(name string) (geom.Geometry, error) {
	switch strings.ToLower(name) {
	case "", "geometry":
		return nil, nil
	case "point":
		return geom.Point{}, nil
	case "multipoint":
		return geom.MultiPoint{}, nil
	case "linestring":
		return geom.LineString{}, nil
	case "multilinestring":
		return geom.MultiLineString{}, nil
	case "polygon":
		return geom.Polygon{}, nil
	case "multipolygon":
		return geom.MultiPolygon{}, nil
	}
	return nil, fmt.Errorf("unsupported %v %q", ConfigKeyGeomType, name)
}

// errNoGeometry is returned by tableSRID for a table without a geometry.
var errNoGeometry = errors.New("the table has no geometry")

// checkColumns makes sure the table of a layer has the columns its query
// names, so that a wrong name is reported when the provider starts and not
// with every tile.
func (p *Provider) checkColumns(l *Layer) error {
	ctx, cancel := context.WithTimeout(context.Background(), p.queryTimeout)
	defer cancel()
	rows, err := p.db.QueryContext(ctx, "SELECT TOP 0 * FROM "+quoteTable(l.tablename))
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	has := make(map[string]bool, len(cols))
	for _, c := range cols {
		has[strings.ToUpper(c)] = true
	}
	need := func(col, key string) error {
		if !has[strings.ToUpper(col)] {
			return fmt.Errorf("%v has no column %q (%v)", l.tablename, col, key)
		}
		return nil
	}
	if err := need(l.idField, ConfigKeyGeomIDField); err != nil {
		return err
	}
	if err := need(l.geomField, ConfigKeyGeomField); err != nil {
		return err
	}
	for _, f := range l.fields {
		if err := need(f, ConfigKeyFields); err != nil {
			return err
		}
	}
	if l.branchVersioned {
		for _, c := range []string{"GDB_BRANCH_ID", "GDB_FROM_DATE", "GDB_IS_DELETE"} {
			if !has[c] {
				return fmt.Errorf("%v has no column %q: it is not branch versioned; remove %q", l.tablename, c, ConfigKeyBranchVersioned)
			}
		}
	}
	return rows.Err()
}

// layerSRID returns the SRID of a layer. For a layer whose table was empty
// when the provider started, it looks again; ok is false while the table
// still has no geometry.
func (p *Provider) layerSRID(l *Layer) (srid uint64, ok bool, err error) {
	p.sridMu.Lock()
	defer p.sridMu.Unlock()
	if l.srid != 0 {
		return l.srid, true, nil
	}
	srid, err = p.tableSRID(l)
	switch {
	case errors.Is(err, errNoGeometry):
		return 0, false, nil
	case err != nil:
		return 0, false, err
	case !basic.KnownSRID(srid):
		return 0, false, fmt.Errorf("srid %v is not an EPSG or Esri code; define it with %q", srid, ConfigKeySRS)
	}
	l.srid = srid
	return srid, true, nil
}

// tableSRID reads the SRID of the first geometry in the layer's table.
func (p *Provider) tableSRID(l *Layer) (uint64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), p.queryTimeout)
	defer cancel()
	col := quoteIdent(l.geomField)
	q := "SELECT TOP 1 " + col + ".STSrid FROM " + quoteTable(l.tablename) + " WHERE " + col + " IS NOT NULL"
	var srid sql.NullInt64
	err := p.db.QueryRowContext(ctx, q).Scan(&srid)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, errNoGeometry
	case err != nil:
		return 0, err
	case !srid.Valid || srid.Int64 <= 0:
		return 0, fmt.Errorf("the geometry has no SRID; set %q", ConfigKeySRID)
	}
	return uint64(srid.Int64), nil
}

// Close closes the provider's connections.
func (p *Provider) Close() error { return p.db.Close() }

// Layers returns the configured layers.
func (p *Provider) Layers() ([]provider.LayerInfo, error) {
	ls := make([]provider.LayerInfo, 0, len(p.layers))
	for _, l := range p.layers {
		ls = append(ls, *l)
	}
	return ls, nil
}

// LayerFields returns the tag fields of a layer, for TileJSON.
func (p *Provider) LayerFields(ctx context.Context, layerName string) (map[string]any, error) {
	l, ok := p.layers[layerName]
	if !ok {
		return nil, fmt.Errorf("mssql: no layer %q", layerName)
	}
	fields := make(map[string]any, len(l.fields))
	for _, f := range l.fields {
		fields[f] = ""
	}
	return fields, nil
}

// TileFeatures sends every feature of the layer in the tile to fn.
func (p *Provider) TileFeatures(ctx context.Context, layer string, tile provider.Tile, params provider.Params, fn func(f *provider.Feature) error) error {
	l, ok := p.layers[layer]
	if !ok {
		return fmt.Errorf("mssql: no layer %q", layer)
	}
	srid, ok, err := p.layerSRID(l)
	if err != nil {
		return fmt.Errorf("mssql: layer %q: %w", layer, err)
	}
	if !ok {
		// the table is still empty
		return nil
	}
	ext, tileSRID := tile.BufferedExtent()
	if srid != tileSRID {
		if ext, err = basic.TransformExtent(tileSRID, srid, ext); err != nil {
			return fmt.Errorf("mssql: layer %q: %w", layer, err)
		}
	}
	z, x, y := tile.ZXY()
	var args []any
	q := replaceTokens(l.sql, l, srid, uint(z), x, y, ext)
	q = params.ReplaceParams(q, &args)
	log.Debugf("mssql: layer %v: %v", layer, q)

	ctx, cancel := context.WithTimeout(ctx, p.queryTimeout)
	defer cancel()
	rows, err := p.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("mssql: layer %q: %w", layer, err)
	}
	defer rows.Close()

	cols, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("mssql: layer %q: %w", layer, err)
		}
		f := provider.Feature{SRID: srid, Tags: make(map[string]any, len(cols))}
		for i, c := range cols {
			v := vals[i]
			if v == nil {
				continue
			}
			switch {
			case strings.EqualFold(c.Name(), l.idField):
				if f.ID, err = provider.ConvertFeatureID(v); err != nil {
					return fmt.Errorf("mssql: layer %q: id field %q: %w", layer, l.idField, err)
				}
			case strings.EqualFold(c.Name(), l.geomField):
				b, ok := v.([]byte)
				if !ok {
					return fmt.Errorf("mssql: layer %q: geometry field %q is %T, not binary; select it with .STAsBinary()", layer, l.geomField, v)
				}
				if f.Geometry, err = wkb.DecodeBytes(b); err != nil {
					return fmt.Errorf("mssql: layer %q: feature %v: %w", layer, f.ID, err)
				}
			default:
				if tag, ok := tagValue(c.DatabaseTypeName(), v); ok {
					f.Tags[c.Name()] = tag
				}
			}
		}
		if f.Geometry == nil {
			continue
		}
		if err := fn(&f); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("mssql: layer %q: %w", layer, err)
	}
	return nil
}

// tagValue turns a column value into something a vector tile can hold:
// a string, an integer, a float or a bool. ok is false for types that have
// no useful form as a tag (binary, spatial).
func tagValue(dbType string, v any) (any, bool) {
	switch v := v.(type) {
	case int64, float64, bool, string:
		return v, true
	case int32:
		return int64(v), true
	case float32:
		return float64(v), true
	case time.Time:
		return v.Format(time.RFC3339), true
	case []byte:
		switch strings.ToUpper(dbType) {
		case "DECIMAL", "NUMERIC", "MONEY", "SMALLMONEY":
			if f, err := strconv.ParseFloat(string(v), 64); err == nil {
				return f, true
			}
			return string(v), true
		case "UNIQUEIDENTIFIER":
			var id mssqldb.UniqueIdentifier
			if err := id.Scan(v); err == nil {
				return id.String(), true
			}
		case "CHAR", "VARCHAR", "NCHAR", "NVARCHAR", "TEXT", "NTEXT", "XML":
			return string(v), true
		}
	}
	return nil, false
}
