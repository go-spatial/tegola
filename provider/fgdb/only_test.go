package fgdb_test

import (
	"testing"

	gdb "github.com/go-spatial/fgdb"
	"github.com/go-spatial/tegola/dict"
	"github.com/go-spatial/tegola/provider/fgdb"
)

// TestOnlyValues serves a layer filtered on an integer field and checks its
// count against the rows of the table that hold the value.
func TestOnlyValues(t *testing.T) {
	const path = "testdata/test_spatial_index.gdb.zip"
	db, err := gdb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tested := false
	for _, ti := range db.Tables() {
		tbl, err := db.Table(ti.Name)
		if err != nil || tbl.GeomField < 0 || tbl.RowCount() == 0 {
			continue
		}
		for i, f := range tbl.Fields {
			if i == tbl.OIDField || (f.Type != gdb.FieldInt16 && f.Type != gdb.FieldInt32) {
				continue
			}
			// the value of the first row that has one, and how many rows share it
			var value int
			have, want, withGeom := false, 0, 0
			for row, err := range tbl.Rows() {
				if err != nil {
					t.Fatal(err)
				}
				if g := row.Geometry(tbl); g == nil || g.IsEmpty() {
					continue
				}
				withGeom++
				var v int
				switch x := row.Values[i].(type) {
				case int16:
					v = int(x)
				case int32:
					v = int(x)
				default:
					continue
				}
				if !have {
					value, have = v, true
				}
				if v == value {
					want++
				}
			}
			if !have {
				continue
			}
			got := count(t, dict.Dict{"filepath": path, "layers": []map[string]any{
				{"name": "some", "tablename": ti.Name, "only_field": f.Name, "only_values": []int{value}},
				{"name": "none", "tablename": ti.Name, "only_field": f.Name, "only_values": []int{}},
			}})
			if got["some"] != want || got["none"] != 0 {
				t.Errorf("%v.%v = %v: got %v, want some=%v none=0 (of %v)", ti.Name, f.Name, value, got, want, withGeom)
			}
			tested = true
		}
	}
	if !tested {
		t.Skip("the fixture has no integer field with values")
	}
	if _, err := count2(dict.Dict{"filepath": path, "layers": []map[string]any{{"name": "x", "tablename": db.Tables()[0].Name, "only_field": "no_such_field", "only_values": []int{1}}}}); err == nil {
		t.Error("a filter on a missing field was accepted")
	}
}

func count2(config dict.Dict) (any, error) {
	p, err := fgdb.NewTileProvider(config, nil)
	return p, err
}
