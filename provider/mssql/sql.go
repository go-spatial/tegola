package mssql

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/go-spatial/geom"
	"github.com/go-spatial/tegola/config"
)

// quoteIdent quotes one identifier for SQL Server.
func quoteIdent(name string) string {
	return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
}

// quoteTable quotes a table name that may carry a database and schema
// (schema.table, database.schema.table). Parts already in brackets are kept.
func quoteTable(name string) string {
	var (
		parts   []string
		part    strings.Builder
		bracket bool
	)
	for _, r := range name {
		switch {
		case r == '[':
			bracket = true
		case r == ']':
			bracket = false
		case r == '.' && !bracket:
			parts = append(parts, part.String())
			part.Reset()
			continue
		}
		part.WriteRune(r)
	}
	parts = append(parts, part.String())
	for i, p := range parts {
		if strings.HasPrefix(p, "[") && strings.HasSuffix(p, "]") {
			continue
		}
		parts[i] = quoteIdent(p)
	}
	return strings.Join(parts, ".")
}

// bboxPredicate is the spatial filter for a tile. Filter() answers from the
// spatial index alone when there is one, and falls back to an exact test
// when there is not; either way it returns every row that can be in the box.
//
// A geography polygon has to wind counter clockwise (interior on the left),
// which the order below gives for a box that does not cross the antimeridian.
func bboxPredicate(l *Layer, srid uint64, ext *geom.Extent) string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	minx, miny, maxx, maxy := f(ext.MinX()), f(ext.MinY()), f(ext.MaxX()), f(ext.MaxY())
	wkt := "POLYGON((" +
		minx + " " + miny + "," +
		maxx + " " + miny + "," +
		maxx + " " + maxy + "," +
		minx + " " + maxy + "," +
		minx + " " + miny + "))"
	return fmt.Sprintf("%s.Filter(%s::STGeomFromText('%s', %d)) = 1", quoteIdent(l.geomField), l.geomDatatype, wkt, srid)
}

// geometryExpr is the select expression that returns the geometry as WKB.
// Curves (circular arcs, compound curves, curve polygons) are turned into
// lines first; WKB readers outside SQL Server do not know them.
func geometryExpr(alias string, l *Layer) string {
	col := quoteIdent(l.geomField)
	if alias != "" {
		col = alias + "." + col
	}
	return col + ".STCurveToLine().STAsBinary()"
}

// tableSQL builds the query for a layer configured with a table name. It
// keeps the !BBOX! token for replaceTokens.
func tableSQL(l *Layer) string {
	var b strings.Builder
	b.WriteString("SELECT l.")
	b.WriteString(quoteIdent(l.idField))
	b.WriteString(", ")
	b.WriteString(geometryExpr("l", l))
	b.WriteString(" AS ")
	b.WriteString(quoteIdent(l.geomField))
	for _, f := range l.fields {
		b.WriteString(", l.")
		b.WriteString(quoteIdent(f))
	}
	table := quoteTable(l.tablename)
	b.WriteString(" FROM ")
	b.WriteString(table)
	b.WriteString(" l WHERE l.")
	b.WriteString(quoteIdent(l.geomField))
	b.WriteString(" IS NOT NULL AND ")
	if l.branchVersioned {
		// A branch versioned table (every Utility Network class) keeps each
		// edit as a new row. The current state of the default branch is the
		// newest row of each object in branch 0, unless that row is a delete.
		id := quoteIdent(l.idField)
		b.WriteString("l.[GDB_BRANCH_ID] = 0 AND l.[GDB_IS_DELETE] = 0 AND l.[GDB_FROM_DATE] = (SELECT MAX(m.[GDB_FROM_DATE]) FROM ")
		b.WriteString(table)
		b.WriteString(" m WHERE m.")
		b.WriteString(id)
		b.WriteString(" = l.")
		b.WriteString(id)
		b.WriteString(" AND m.[GDB_BRANCH_ID] = 0) AND ")
	}
	b.WriteString(config.BboxToken)
	return b.String()
}

// replaceTokens fills in the tile tokens of a layer's query. The bounding box
// is already in the layer's coordinate system.
func replaceTokens(qtext string, l *Layer, srid uint64, z, x, y uint, ext *geom.Extent) string {
	// the width of a pixel in the layer's units, for queries that drop or
	// generalize small features
	pixel := (ext.MaxX() - ext.MinX()) / 256
	return strings.NewReplacer(
		config.BboxToken, bboxPredicate(l, srid, ext),
		config.ZoomToken, strconv.FormatUint(uint64(z), 10),
		config.ZToken, strconv.FormatUint(uint64(z), 10),
		config.XToken, strconv.FormatUint(uint64(x), 10),
		config.YToken, strconv.FormatUint(uint64(y), 10),
		config.PixelWidthToken, strconv.FormatFloat(pixel, 'f', -1, 64),
		config.PixelHeightToken, strconv.FormatFloat(pixel, 'f', -1, 64),
		config.IdFieldToken, quoteIdent(l.idField),
		config.GeomFieldToken, quoteIdent(l.geomField),
	).Replace(qtext)
}
