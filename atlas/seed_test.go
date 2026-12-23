package atlas_test

import (
	"context"
	"errors"
	"testing"

	"github.com/go-spatial/tegola/atlas"
	"github.com/go-spatial/tegola/cache"
	"github.com/go-spatial/tegola/cache/memory"
	"github.com/go-spatial/tegola/provider"
	"github.com/go-spatial/tegola/provider/test"
)

// noLayersErrProvider errors when it is asked for a tile without layers, like mvt_postgis does
type noLayersErrProvider struct {
	*test.TileProvider
}

func (noLayersErrProvider) MVTForLayers(_ context.Context, _ provider.Tile, _ provider.Params, layers []provider.Layer) ([]byte, error) {
	if len(layers) == 0 {
		return nil, errors.New("no layers requested")
	}
	return []byte("tile"), nil
}

func TestSeedMapTile(t *testing.T) {
	type tcase struct {
		layers []atlas.Layer
		cached bool
	}

	fn := func(tc tcase) func(*testing.T) {
		return func(t *testing.T) {
			ctx := context.Background()

			m := atlas.NewWebMercatorMap("seed-map")
			m.Layers = tc.layers
			m.SetMVTProvider("test", noLayersErrProvider{})

			c, err := memory.New(nil)
			if err != nil {
				t.Fatalf("unexpected error creating cache: %v", err)
			}
			a := &atlas.Atlas{}
			a.SetCache(c)

			if err := a.SeedMapTile(ctx, m, 4, 1, 1); err != nil {
				t.Fatalf("unexpected error seeding: %v", err)
			}

			_, hit, err := c.Get(ctx, &cache.Key{MapName: m.Name, Z: 4, X: 1, Y: 1})
			if err != nil {
				t.Fatalf("unexpected error reading cache: %v", err)
			}
			if hit != tc.cached {
				t.Errorf("cached, expected %v got %v", tc.cached, hit)
			}
		}
	}

	tests := map[string]tcase{
		"no layers": {},
		"layers":    {layers: []atlas.Layer{testLayer1}, cached: true},
	}

	for name, tc := range tests {
		t.Run(name, fn(tc))
	}
}
