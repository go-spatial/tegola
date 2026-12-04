package fgdb_test

import (
	"context"
	"testing"

	"github.com/go-spatial/geom"
	"github.com/go-spatial/tegola/dict"
	"github.com/go-spatial/tegola/provider"
	"github.com/go-spatial/tegola/provider/fgdb"
)

// count returns the features of each layer in the world tile, and checks
// that every geometry is of a kind the encoder takes.
func count(t *testing.T, config dict.Dict) map[string]int {
	t.Helper()
	p, err := fgdb.NewTileProvider(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fgdb.Cleanup()
	layers, err := p.Layers()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	tile := provider.NewTile(0, 0, 0, 64, 3857)
	for _, l := range layers {
		got[l.Name()] = 0
		err := p.TileFeatures(context.Background(), l.Name(), tile, nil, func(f *provider.Feature) error {
			got[l.Name()]++
			switch g := f.Geometry.(type) {
			case geom.Point, geom.MultiPoint, geom.LineString:
			case geom.MultiLineString:
				for _, ln := range g {
					if len(ln) < 2 {
						t.Errorf("%v: feature %v: a line of %v points", l.Name(), f.ID, len(ln))
					}
				}
			case geom.Polygon:
				for _, r := range g {
					if len(r) < 3 {
						t.Errorf("%v: feature %v: a ring of %v points", l.Name(), f.ID, len(r))
					}
				}
			case geom.MultiPolygon:
				if len(g) == 0 {
					t.Errorf("%v: feature %v: empty multipolygon", l.Name(), f.ID)
				}
			default:
				t.Errorf("%v: feature %v: geometry %T", l.Name(), f.ID, g)
			}
			if f.SRID == 0 {
				t.Errorf("%v: feature %v has no SRID", l.Name(), f.ID)
			}
			return nil
		})
		if err != nil {
			t.Errorf("%v: %v", l.Name(), err)
		}
	}
	return got
}

func TestAllFeatureClasses(t *testing.T) {
	tests := map[string]map[string]int{
		"testdata/featuredataset.gdb": {"standalone": 0, "fd1_lyr1": 0, "fd1_lyr2": 0, "fd2_lyr": 0},
		"testdata/curves.gdb":         {"polygon": 5, "line": 9},
	}
	for path, want := range tests {
		got := count(t, dict.Dict{"filepath": path})
		if len(got) != len(want) {
			t.Errorf("%v: layers %v, want %v", path, got, want)
			continue
		}
		for name, n := range want {
			if got[name] != n {
				t.Errorf("%v: layer %v: %v features, want %v", path, name, got[name], n)
			}
		}
	}
}

func TestConfiguredLayer(t *testing.T) {
	got := count(t, dict.Dict{
		"filepath": "testdata/curves.gdb",
		"layers": []map[string]any{
			{"name": "arcs", "tablename": "line", "fields": []string{"*"}},
		},
	})
	if len(got) != 1 || got["arcs"] != 9 {
		t.Errorf("got %v", got)
	}
}

func TestErrors(t *testing.T) {
	for name, config := range map[string]dict.Dict{
		"no file":     {"filepath": "testdata/none.gdb"},
		"no table":    {"filepath": "testdata/curves.gdb", "layers": []map[string]any{{"name": "nothing"}}},
		"no field":    {"filepath": "testdata/curves.gdb", "layers": []map[string]any{{"name": "line", "fields": []string{"nothing"}}}},
		"twice":       {"filepath": "testdata/curves.gdb", "layers": []map[string]any{{"name": "line"}, {"name": "line"}}},
		"unknown srs": {"filepath": "testdata/curves.gdb", "layers": []map[string]any{{"name": "line", "srid": 999999999}}},
	} {
		if _, err := fgdb.NewTileProvider(config, nil); err == nil {
			t.Errorf("%v: no error", name)
			fgdb.Cleanup()
		}
	}
}
