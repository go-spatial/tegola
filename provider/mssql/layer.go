package mssql

import "github.com/go-spatial/geom"

const (
	datatypeGeometry  = "geometry"
	datatypeGeography = "geography"
)

// Layer is one configured layer of the provider.
type Layer struct {
	name      string
	tablename string
	// sql is the query run for a tile, with tokens
	sql             string
	idField         string
	geomField       string
	geomDatatype    string
	geomType        geom.Geometry
	fields          []string
	srid            uint64
	srs             string
	branchVersioned bool
}

func (l Layer) Name() string            { return l.name }
func (l Layer) GeomType() geom.Geometry { return l.geomType }
func (l Layer) SRID() uint64            { return l.srid }
