# fgdb

A pure Go reader for Esri File Geodatabases (`.gdb`), ported from the read
side of GDAL's OpenFileGDB driver. Standard library only, no cgo.

## What it reads

- File geodatabases from ArcGIS 10 onwards and the v9 (9.2 and 9.3)
  format, as a directory, a `.zip` holding one, or any `fs.FS`.
- Every field type: integers (16, 32 and 64 bit), Float32 and Float64,
  strings, XML, GUID and GlobalID, Binary, raster references, DateTime,
  and the newer Date, Time, DateTimeWithOffset and BigInteger
  (`int64`) types. 64 bit ObjectIDs, sparse or not.
- Every shape type: points, multipoints, polylines and polygons with Z
  and M, curves (circular arcs, Bezier and elliptic arcs), multipatch, and
  general shapes. Polygon rings are organized as OGR does.
- The catalog: tables and feature classes with their feature datasets,
  fields, aliases, defaults, domains, subtypes, spatial reference and
  extent; coded value and range domains; relationship classes.
- Attribute indexes (`.atx`) for equality and range lookups, and the
  spatial index (`.spx`) for bounding box queries, with a fallback to a
  scan when an index is missing or unusable.

## API

```go
db, err := fgdb.Open("roads.gdb")          // or OpenFS(fsys)
defer db.Close()

for _, ti := range db.Tables() {           // AllTables() adds system tables
	fmt.Println(ti.Name, ti.FeatureDataset)
}

t, err := db.Table("roads")
fmt.Println(t.RowCount(), t.GeometryType)  // t.SRS is nil without one

// Every row, in FID order.
for row, err := range t.Rows() {
	if err != nil { return err }
	name := row.Values[t.FieldIndex("NAME")]   // nil is NULL
	g := row.Geometry(t)                       // nil for a NULL shape
	wkb := g.WKB(fgdb.WKBOptions{Linearize: true})
	_, _ = name, wkb
}

// Rows whose bounding box meets a box (through the .spx when usable).
for row, err := range t.Query(fgdb.Envelope{MinX: 0, MinY: 0, MaxX: 10, MaxY: 10}) { ... }
// The same, decoding only the geometry and the fields listed (cheaper on a wide table).
for row, err := range t.QueryFields(env, []int{t.FieldIndex("ASSETGROUP")}) { ... }

// Attribute filter (through an .atx index when there is one).
for row, err := range t.Find("STATUS", fgdb.OpEQ, "OPEN") { ... }

r, err := t.Row(42)                         // one row by FID
```

`DB.Domains`, `DB.Domain`, `DB.Relationships` and `DB.FeatureDatasets`
describe the catalog. `Table.Fields`, `Table.Subtypes`, `Table.Extent`,
`Table.Indexes`, `Table.IndexLookup` and `Table.SpatialIndexLookup` give
the details. Values are typed: `int16`, `int32`, `int64`, `float32`,
`float64`, `string` (also XML and GUIDs as upper case `{...}`), `[]byte`,
`time.Time`, and `nil` for NULL. A `*Table` may be used from several
goroutines.

## Not supported

- Writing, editing, transactions and the free list.
- Tables in the Compressed Data Format (`.cdf`): opening one is an error.
- Rasters (raster fields are returned as references only).
- SQL, and LIKE patterns in attribute filters (`Find` handles equality,
  ranges, NOT NULL and case insensitive equality).
- An exact geometry test in `Query`: it tests bounding boxes, as OGR
  does without GEOS.
- A lone `.gdbtable` outside its geodatabase.
- Identifying a spatial reference without an Esri or EPSG code through
  the PROJ database (only WGS 84 and Web Mercator are recognized).

## Tests

`go test ./...` runs the read tests of GDAL's `ogr_openfilegdb.py`, ported
by name, plus a comparison of every fixture with golden files written by
GDAL (`go generate`, which needs `ogrinfo` and `ogr2ogr`; the tests do
not). `TestLocalSamples` compares other geodatabases with GDAL live when
`FGDB_LOCAL_SAMPLES` lists them. `go test -bench .` measures scans and
queries. See `testdata/README.md`.

## Attribution

This is a port of the OpenFileGDB driver of GDAL
(<https://gdal.org>), written by Even Rouault, Copyright (c) 2014, Even
Rouault <even dot rouault at spatialys.com>, with parts by other GDAL
contributors, and of its tests. GDAL is distributed under the MIT
licence; `LICENSE` holds its text and the copyright notices of the
ported files. Each ported file names the GDAL file it comes from.
