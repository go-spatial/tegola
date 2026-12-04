package mssql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-spatial/geom"
	"github.com/go-spatial/geom/encoding/wkb"
	"github.com/go-spatial/tegola/dict"
	"github.com/go-spatial/tegola/provider"
)

// fakeDB is a database/sql driver that records the queries it is given and
// answers each with the same rows, or with those answer gives for the query.
type fakeDB struct {
	queries []string
	cols    []string
	types   []string
	rows    [][]driver.Value
	answer  func(q string) (cols []string, rows [][]driver.Value)
}

func (f *fakeDB) Connect(context.Context) (driver.Conn, error) { return &fakeConn{f}, nil }
func (f *fakeDB) Driver() driver.Driver                        { return nil }

type fakeConn struct{ db *fakeDB }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *fakeConn) Close() error                        { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c *fakeConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.db.queries = append(c.db.queries, q)
	if c.db.answer != nil {
		cols, rows := c.db.answer(q)
		return &fakeRows{cols: cols, types: make([]string, len(cols)), rows: rows}, nil
	}
	return &fakeRows{cols: c.db.cols, types: c.db.types, rows: c.db.rows}, nil
}

type fakeRows struct {
	cols  []string
	types []string
	rows  [][]driver.Value
	i     int
}

func (r *fakeRows) Columns() []string                       { return r.cols }
func (r *fakeRows) Close() error                            { return nil }
func (r *fakeRows) ColumnTypeDatabaseTypeName(i int) string { return r.types[i] }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

func mustWKB(t *testing.T, g geom.Geometry) []byte {
	t.Helper()
	b, err := wkb.EncodeBytes(g)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTileFeatures(t *testing.T) {
	guid := make([]byte, 16)
	binary.LittleEndian.PutUint32(guid, 0x01020304)
	when := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	db := &fakeDB{
		cols:  []string{"OBJECTID", "Shape", "ASSETGROUP", "NAME", "RATING", "GLOBALID", "EDITED", "BLOB", "EMPTY"},
		types: []string{"INT", "VARBINARY", "SMALLINT", "NVARCHAR", "DECIMAL", "UNIQUEIDENTIFIER", "DATETIME2", "VARBINARY", "NVARCHAR"},
		rows: [][]driver.Value{
			{int64(7), mustWKB(t, geom.Point{-105, 39.7}), int64(3), "Switch 7", []byte("12.50"), guid, when, []byte{1, 2}, nil},
			// no geometry: skipped
			{int64(8), nil, int64(3), "Switch 8", nil, nil, nil, nil, nil},
			{int64(9), mustWKB(t, geom.LineString{{-105, 39.7}, {-105.1, 39.8}}), int64(4), "Line 9", nil, nil, nil, nil, nil},
		},
	}
	l, err := newLayer(dict.Dict{
		ConfigKeyLayerName: "devices",
		ConfigKeyTablename: "dbo.ElectricDevice",
		ConfigKeyFields:    []string{"ASSETGROUP", "NAME"},
		ConfigKeySRID:      4326,
	}, 3857)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{db: sql.OpenDB(db), layers: map[string]*Layer{l.name: l}, queryTimeout: time.Second}
	defer p.Close()

	var got []provider.Feature
	tile := provider.NewTile(12, 853, 1554, 64, 3857)
	err = p.TileFeatures(context.Background(), "devices", tile, nil, func(f *provider.Feature) error {
		got = append(got, *f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []provider.Feature{
		{ID: 7, SRID: 4326, Geometry: geom.Point{-105, 39.7}, Tags: map[string]any{
			"ASSETGROUP": int64(3), "NAME": "Switch 7", "RATING": 12.5,
			"GLOBALID": "01020304-0000-0000-0000-000000000000", "EDITED": "2026-12-03T10:00:00Z",
		}},
		{ID: 9, SRID: 4326, Geometry: geom.LineString{{-105, 39.7}, {-105.1, 39.8}}, Tags: map[string]any{
			"ASSETGROUP": int64(4), "NAME": "Line 9",
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("features, expected\n%#v\ngot\n%#v", want, got)
	}

	if len(db.queries) != 1 {
		t.Fatalf("queries, expected 1 got %v", len(db.queries))
	}
	q := db.queries[0]
	for _, part := range []string{
		"SELECT l.[OBJECTID], l.[Shape].STCurveToLine().STAsBinary() AS [Shape], l.[ASSETGROUP], l.[NAME] FROM [dbo].[ElectricDevice] l",
		"l.[Shape] IS NOT NULL AND [Shape].Filter(geometry::STGeomFromText('POLYGON((-105.0",
		"', 4326)) = 1",
	} {
		if !strings.Contains(q, part) {
			t.Errorf("query does not contain %q:\n%v", part, q)
		}
	}
	if strings.Contains(q, "!") {
		t.Errorf("query has a token left in it:\n%v", q)
	}
}

func TestTableSQL(t *testing.T) {
	type tcase struct {
		layer    dict.Dict
		expected string
	}
	tests := map[string]tcase{
		"defaults": {
			layer:    dict.Dict{ConfigKeyLayerName: "a", ConfigKeyTablename: "dbo.Parcel"},
			expected: "SELECT l.[OBJECTID], l.[Shape].STCurveToLine().STAsBinary() AS [Shape] FROM [dbo].[Parcel] l WHERE l.[Shape] IS NOT NULL AND !BBOX!",
		},
		"names that need quoting": {
			layer: dict.Dict{ConfigKeyLayerName: "a", ConfigKeyTablename: "gis.[my.schema].oddname",
				ConfigKeyGeomIDField: "fid", ConfigKeyGeomField: "geom", ConfigKeyFields: []string{"a b"}},
			expected: "SELECT l.[fid], l.[geom].STCurveToLine().STAsBinary() AS [geom], l.[a b] FROM [gis].[my.schema].[oddname] l WHERE l.[geom] IS NOT NULL AND !BBOX!",
		},
		"branch versioned": {
			layer: dict.Dict{ConfigKeyLayerName: "a", ConfigKeyTablename: "un.ElectricLine", ConfigKeyBranchVersioned: true},
			expected: "SELECT l.[OBJECTID], l.[Shape].STCurveToLine().STAsBinary() AS [Shape] FROM [un].[ElectricLine] l WHERE l.[Shape] IS NOT NULL AND " +
				"l.[GDB_BRANCH_ID] = 0 AND l.[GDB_IS_DELETE] = 0 AND l.[GDB_FROM_DATE] = (SELECT MAX(m.[GDB_FROM_DATE]) FROM [un].[ElectricLine] m " +
				"WHERE m.[OBJECTID] = l.[OBJECTID] AND m.[GDB_BRANCH_ID] = 0) AND !BBOX!",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			l, err := newLayer(tc.layer, 3857)
			if err != nil {
				t.Fatal(err)
			}
			if l.sql != tc.expected {
				t.Errorf("sql, expected\n%v\ngot\n%v", tc.expected, l.sql)
			}
		})
	}
}

func TestReplaceTokens(t *testing.T) {
	ext := geom.NewExtent([2]float64{3100000.5, 1690000}, [2]float64{3100256.5, 1690256})
	l := &Layer{idField: "OBJECTID", geomField: "Shape", geomDatatype: datatypeGeography, srid: 4326}
	got := replaceTokens("SELECT !ID_FIELD!, !GEOM_FIELD! FROM t WHERE !BBOX! AND minzoom <= !ZOOM! AND len > !PIXEL_WIDTH! -- !Z!/!X!/!Y!", l, l.srid, 14, 3411, 6213, ext)
	want := "SELECT [OBJECTID], [Shape] FROM t WHERE [Shape].Filter(geography::STGeomFromText('POLYGON((3100000.5 1690000,3100256.5 1690000,3100256.5 1690256,3100000.5 1690256,3100000.5 1690000))', 4326)) = 1 AND minzoom <= 14 AND len > 1 -- 14/3411/6213"
	if got != want {
		t.Errorf("query, expected\n%v\ngot\n%v", want, got)
	}
}

func TestNewLayerErrors(t *testing.T) {
	tests := map[string]dict.Dict{
		"no name":                {ConfigKeyTablename: "t"},
		"no table and no sql":    {ConfigKeyLayerName: "a"},
		"both table and sql":     {ConfigKeyLayerName: "a", ConfigKeyTablename: "t", ConfigKeySQL: "SELECT 1"},
		"bad geometry type":      {ConfigKeyLayerName: "a", ConfigKeyTablename: "t", ConfigKeyGeomType: "circle"},
		"bad datatype":           {ConfigKeyLayerName: "a", ConfigKeyTablename: "t", ConfigKeyGeomDatatype: "sdebinary"},
		"branch flag on a query": {ConfigKeyLayerName: "a", ConfigKeySQL: "SELECT 1", ConfigKeyBranchVersioned: true},
	}
	for name, lc := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := newLayer(lc, 3857); err == nil {
				t.Error("error, expected one got nil")
			}
		})
	}
}

func TestSessionInitSQL(t *testing.T) {
	if got, want := sessionInitSQL(true, 5000), "SET TRANSACTION ISOLATION LEVEL READ UNCOMMITTED; SET LOCK_TIMEOUT 5000;"; got != want {
		t.Errorf("expected %q got %q", want, got)
	}
	if got, want := sessionInitSQL(false, 100), "SET LOCK_TIMEOUT 100;"; got != want {
		t.Errorf("expected %q got %q", want, got)
	}
}

func TestCheckColumns(t *testing.T) {
	db := &fakeDB{answer: func(q string) ([]string, [][]driver.Value) {
		return []string{"OBJECTID", "SHAPE", "assetgroup", "GDB_BRANCH_ID", "GDB_FROM_DATE", "GDB_IS_DELETE"}, nil
	}}
	p := &Provider{db: sql.OpenDB(db), queryTimeout: time.Second}
	defer p.Close()
	tests := map[string]struct {
		layer dict.Dict
		err   string
	}{
		"all there, any case": {dict.Dict{ConfigKeyFields: []string{"ASSETGROUP"}, ConfigKeyBranchVersioned: true}, ""},
		"no field":            {dict.Dict{ConfigKeyFields: []string{"ASSETTYPE"}}, `no column "ASSETTYPE" (fields)`},
		"no id":               {dict.Dict{ConfigKeyGeomIDField: "FID"}, `no column "FID" (id_fieldname)`},
		"no geometry":         {dict.Dict{ConfigKeyGeomField: "geom"}, `no column "geom" (geometry_fieldname)`},
	}
	for name, tc := range tests {
		tc.layer[ConfigKeyLayerName] = "l"
		tc.layer[ConfigKeyTablename] = "dbo.t"
		tc.layer[ConfigKeySRID] = 4326
		l, err := newLayer(tc.layer, 3857)
		if err != nil {
			t.Fatalf("%v: %v", name, err)
		}
		err = p.checkColumns(l)
		switch {
		case tc.err == "" && err != nil:
			t.Errorf("%v: %v", name, err)
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%v: error %v, expected one with %q", name, err, tc.err)
		}
	}

	// a table that is not branch versioned
	db.answer = func(q string) ([]string, [][]driver.Value) { return []string{"OBJECTID", "Shape"}, nil }
	l, err := newLayer(dict.Dict{ConfigKeyLayerName: "l", ConfigKeyTablename: "dbo.t", ConfigKeyBranchVersioned: true}, 3857)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.checkColumns(l); err == nil || !strings.Contains(err.Error(), "not branch versioned") {
		t.Errorf("error %v, expected not branch versioned", err)
	}
}

// A table that is empty when the provider starts is served empty, and its
// SRID is read once it has a row.
func TestEmptyTable(t *testing.T) {
	var srid [][]driver.Value
	db := &fakeDB{answer: func(q string) ([]string, [][]driver.Value) {
		if strings.Contains(q, ".STSrid") {
			return []string{"srid"}, srid
		}
		return []string{"OBJECTID", "Shape"}, [][]driver.Value{{int64(1), mustWKB(t, geom.Point{3140000, 1690000})}}
	}}
	l, err := newLayer(dict.Dict{ConfigKeyLayerName: "l", ConfigKeyTablename: "dbo.t"}, 3857)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{db: sql.OpenDB(db), layers: map[string]*Layer{"l": l}, queryTimeout: time.Second}
	defer p.Close()
	tile := provider.NewTile(12, 853, 1554, 64, 3857)
	count := func() (n int) {
		t.Helper()
		err := p.TileFeatures(context.Background(), "l", tile, nil, func(f *provider.Feature) error {
			n++
			if f.SRID != 2232 {
				t.Errorf("feature SRID %v, expected 2232", f.SRID)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Errorf("empty table: %v features", n)
	}
	srid = [][]driver.Value{{int64(2232)}}
	if n := count(); n != 1 {
		t.Errorf("table with a row: %v features, expected 1", n)
	}
	if got := db.queries[len(db.queries)-1]; !strings.Contains(got, "', 2232)) = 1") {
		t.Errorf("the tile query does not use the table's SRID:\n%v", got)
	}
}
