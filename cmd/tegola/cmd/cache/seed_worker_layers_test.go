package cache

import (
	"context"
	"testing"

	"github.com/go-spatial/geom/slippy"
	"github.com/go-spatial/tegola/atlas"
	"github.com/go-spatial/tegola/cache"
	"github.com/go-spatial/tegola/cache/memory"
	"github.com/go-spatial/tegola/provider/test"
)

func TestSeedWorkerSkipsZoomsWithoutLayers(t *testing.T) {
	const mapName = "seed-worker-layers"

	ctx := context.Background()

	c, err := memory.New(nil)
	if err != nil {
		t.Fatalf("unexpected error creating cache: %v", err)
	}
	origCache := atlas.GetCache()
	atlas.SetCache(c)
	t.Cleanup(func() { atlas.SetCache(origCache) })

	m := atlas.NewWebMercatorMap(mapName)
	m.Layers = []atlas.Layer{
		{Name: "layer", ProviderLayerName: "test-layer", MinZoom: 2, MaxZoom: 3, Provider: &test.TileProvider{}},
	}
	atlas.AddMap(m)

	// zoom -> is the tile expected to be cached
	tests := map[slippy.Zoom]bool{1: false, 2: true, 3: true, 4: false}

	for z, expected := range tests {
		if err := seedWorker(true, 0)(ctx, MapTile{MapName: mapName, Tile: slippy.Tile{Z: z, X: 1, Y: 1}}); err != nil {
			t.Fatalf("zoom %v, unexpected error: %v", z, err)
		}
		_, hit, err := c.Get(ctx, &cache.Key{MapName: mapName, Z: uint(z), X: 1, Y: 1})
		if err != nil {
			t.Fatalf("unexpected error reading cache: %v", err)
		}
		if hit != expected {
			t.Errorf("zoom %v cached, expected %v got %v", z, expected, hit)
		}
	}
}
