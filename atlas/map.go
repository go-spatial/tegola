package atlas

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/go-spatial/tegola/observability"

	"github.com/golang/protobuf/proto"

	"github.com/go-spatial/geom"
	"github.com/go-spatial/geom/encoding/mvt"
	"github.com/go-spatial/geom/planar/makevalid"
	"github.com/go-spatial/geom/slippy"
	"github.com/go-spatial/geom/winding"
	"github.com/go-spatial/tegola"
	"github.com/go-spatial/tegola/basic"
	"github.com/go-spatial/tegola/dict"
	"github.com/go-spatial/tegola/internal/convert"
	"github.com/go-spatial/tegola/internal/log"
	"github.com/go-spatial/tegola/maths/simplify"
	"github.com/go-spatial/tegola/maths/validate"
	"github.com/go-spatial/tegola/provider"
	"github.com/go-spatial/tegola/provider/debug"
)

// NewWebMercatorMap creates a new map with the necessary default values
func NewWebMercatorMap(name string) Map {
	return Map{
		Name: name,
		// default bounds
		Bounds:     tegola.WGS84Bounds,
		Layers:     []Layer{},
		SRID:       tegola.WebMercator,
		TileExtent: 4096,
		TileBuffer: uint64(tegola.DefaultTileBuffer),
	}
}

// Map defines a Web Mercator map
type Map struct {
	Name string
	// Contains an attribution to be displayed when the map is shown to a user.
	// 	This string is sanitized so it can't be abused as a vector for XSS or beacon tracking.
	Attribution string
	// The maximum extent of available map tiles in WGS:84
	// latitude and longitude values, in the order left, bottom, right, top.
	// Default: [-180, -85, 180, 85]
	Bounds *geom.Extent
	// The first value is the longitude, the second is latitude (both in
	// WGS:84 values), the third value is the zoom level.
	Center [3]float64
	Layers []Layer
	// Params holds configured query parameters
	Params []provider.QueryParameter

	SRID uint64
	// MVT output values
	TileExtent uint64
	TileBuffer uint64

	mvtProviderName string
	mvtProvider     provider.MVTTiler
}

// HasMVTProvider indicates if map is a mvt provider based map
func (m Map) HasMVTProvider() bool { return m.mvtProvider != nil }

// MVTProvider returns the mvt provider if this map is a mvt provider based map, otherwise nil
func (m Map) MVTProvider() provider.MVTTiler { return m.mvtProvider }

// MVTProviderName returns the mvt provider name if this map is a mvt provider based map, otherwise ""
func (m Map) MVTProviderName() string { return m.mvtProviderName }

// SetMVTProvider sets the map to be based on the passed in mvt provider, and returning the provider
func (m *Map) SetMVTProvider(name string, p provider.MVTTiler) provider.MVTTiler {
	m.mvtProviderName = name
	m.mvtProvider = p
	return p
}

func (m Map) Collectors(prefix string, config func(configKey string) map[string]interface{}) ([]observability.Collector, error) {
	if m.mvtProviderName != "" {
		collect, ok := m.mvtProvider.(observability.Observer)
		if !ok {
			return nil, nil
		}
		return collect.Collectors(prefix, config)
	}
	// not an mvtProvider, so need to ask each layer instead
	var collection []observability.Collector
	for i := range m.Layers {
		aCollection, err := m.Layers[i].Collectors(prefix, config)
		if err != nil {
			return nil, err
		}
		if len(aCollection) != 0 {
			collection = append(collection, aCollection...)
		}
	}
	return collection, nil
}

// AddDebugLayers returns a copy of a Map with the debug layers appended to the layer list
func (m Map) AddDebugLayers() Map {
	// can not modify the layers of an mvt provider based map
	if m.mvtProvider != nil {
		return m
	}

	// make an explicit copy of the layers
	layers := make([]Layer, len(m.Layers))
	copy(layers, m.Layers)
	m.Layers = layers

	// setup a debug provider
	debugProvider, _ := debug.NewTileProvider(dict.Dict{}, nil)

	m.Layers = append(layers, []Layer{
		{
			Name:              debug.LayerDebugTileOutline,
			ProviderLayerName: debug.LayerDebugTileOutline,
			Provider:          debugProvider,
			GeomType:          geom.LineString{},
			MinZoom:           0,
			MaxZoom:           MaxZoom,
		},
		{
			Name:              debug.LayerDebugTileCenter,
			ProviderLayerName: debug.LayerDebugTileCenter,
			Provider:          debugProvider,
			GeomType:          geom.Point{},
			MinZoom:           0,
			MaxZoom:           MaxZoom,
		},
	}...)

	return m
}

// FilterLayersByZoom returns a copy of a Map with a subset of layers that match the given zoom
func (m Map) FilterLayersByZoom(zoom slippy.Zoom) Map {
	var layers []Layer

	for i := range m.Layers {
		if slippy.Zoom(m.Layers[i].MinZoom) <= zoom && slippy.Zoom(m.Layers[i].MaxZoom) >= zoom {
			layers = append(layers, m.Layers[i])
			continue
		}
	}

	// overwrite the Map's layers with our subset
	m.Layers = layers

	return m
}

// FilterLayersByName returns a copy of a Map with a subset of layers that match the supplied list of layer names
func (m Map) FilterLayersByName(names ...string) Map {
	var layers []Layer

	nameStr := strings.Join(names, ",")
	for i := range m.Layers {
		// if we have a name set, use it for the lookup
		if m.Layers[i].Name != "" && nameStr == m.Layers[i].Name {
			layers = append(layers, m.Layers[i])
			continue
		} else if m.Layers[i].ProviderLayerName != "" && strings.Contains(nameStr, m.Layers[i].ProviderLayerName) { // default to using the ProviderLayerName for the lookup
			layers = append(layers, m.Layers[i])
			continue
		}
	}

	// overwrite the Map's layers with our subset
	m.Layers = layers

	return m
}

func (m Map) encodeMVTProviderTile(ctx context.Context, tile slippy.Tile, params provider.Params) ([]byte, error) {
	// get the list of our layers
	ptile := provider.NewTile(tile.Z, tile.X, tile.Y, uint(m.TileBuffer), uint(m.SRID))

	layers := make([]provider.Layer, len(m.Layers))
	for i := range m.Layers {
		layers[i] = provider.Layer{
			Name:    m.Layers[i].ProviderLayerName,
			MVTName: m.Layers[i].MVTName(),
		}
	}
	return m.mvtProvider.MVTForLayers(ctx, ptile, params, layers)
}

// encodeMVTTile will encode the given tile into mvt format
// TODO (arolek): support for max zoom
func (m Map) encodeMVTTile(ctx context.Context, tile slippy.Tile, params provider.Params) ([]byte, error) {
	// tile container
	var mvtTile mvt.Tile
	// wait group for concurrent layer fetching
	var wg sync.WaitGroup

	// layer stack
	mvtLayers := make([]*mvt.Layer, len(m.Layers))

	// set our WaitGroup count
	wg.Add(len(m.Layers))

	// iterate our layers
	for i, layer := range m.Layers {
		// go routine for fetching the layer concurrently
		go func(i int, l Layer) {
			mvtLayer := mvt.Layer{
				Name: l.MVTName(),
			}

			// on completion let the wait group know
			defer wg.Done()

			ptile := provider.NewTile(tile.Z, tile.X, tile.Y,
				uint(m.TileBuffer), uint(m.SRID))

			// fetch layer from data provider
			err := l.Provider.TileFeatures(ctx, l.ProviderLayerName, ptile, params, func(f *provider.Feature) error {
				// skip row if geometry collection empty.
				g, ok := f.Geometry.(geom.Collection)
				if ok && len(g.Geometries()) == 0 {
					return nil
				}

				geo := f.Geometry

				// check if the feature SRID and map SRID are different. If they are then reprojected
				if f.SRID != m.SRID {
					// TODO(arolek): support for additional projections
					g, err := basic.ToWebMercator(f.SRID, geo)
					if err != nil {
						return fmt.Errorf("unable to transform geometry to webmercator from SRID (%v) for feature %v due to error: %w", f.SRID, f.ID, err)
					}
					geo = g
				}

				// TODO: remove this geom conversion step once the simplify function uses geom types
				tegolaGeo, err := convert.ToTegola(geo)
				if err != nil {
					return err
				}

				// add default tags, but don't overwrite a tag that already exists
				for k, v := range l.DefaultTags {
					if _, ok := f.Tags[k]; !ok {
						f.Tags[k] = v
					}
				}

				// TODO (arolek): change out the tile type for VTile. tegola.Tile will be deprecated
				tegolaTile := tegola.TileFromSlippyTile(tile)

				sg := tegolaGeo
				// multiple ways to turn off simplification. check the atlas init() function
				// for how the second two conditions are set
				if !l.DontSimplify && simplifyGeometries && tile.Z < slippy.Zoom(simplificationMaxZoom) {
					sg = simplify.SimplifyGeometry(tegolaGeo, tegolaTile.ZEpislon())
				}

				// check if we need to clip and if we do build the clip region (tile extent)
				var clipRegion *geom.Extent
				if !l.DontClip {
					// CleanGeometry is expecting to operate in pixel coordinates so the clipRegion
					// will need to be in this same coordinate system. this will change when the new
					// make valid routing is implemented
					pbb, err := tegolaTile.PixelBufferedBounds()
					if err != nil {
						return fmt.Errorf("err calculating tile pixel buffer bounds: %w", err)
					}

					clipRegion = geom.NewExtent([2]float64{pbb[0], pbb[1]}, [2]float64{pbb[2], pbb[3]})
				}

				// TODO: remove this geom conversion step once the simplify function uses geom types
				geo, err = convert.ToGeom(sg)
				if err != nil {
					return err
				}

				// TODO(arolek): currently the validate.CleanGeometry method does not operate
				// well on geometries that are not scaled to tile coordinate space. this will change
				// with the adoption of the new make valid routine. once implemented, the clipRegion
				// calculation will need to be in the same coordinate space as the geometry the
				// make valid function will be operating on.
				ext, _ := ptile.Extent()
				geo = mvt.PrepareGeo(geo, ext, float64(mvt.DefaultExtent))

				switch geo.(type) {
				case geom.Polygon, geom.MultiPolygon:
					// polygons are made valid and clipped by geom's makevalid,
					// which works on a constrained Delaunay triangulation of
					// the rings and the clip region
					if !l.DontClean {
						geo, _, err = polygonCleaner.Makevalid(ctx, geo, clipRegion)
						if err != nil {
							return fmt.Errorf("err making geometry valid: %w", err)
						}
						if mp, ok := geo.(*geom.MultiPolygon); ok {
							if mp == nil || len(*mp) == 0 {
								// nothing of the polygon is in the tile
								return nil
							}
							geo = *mp
						}
					}

				default:
					// TODO: remove this geom conversion step once the validate function uses geom types
					sg, err = convert.ToTegola(geo)
					if err != nil {
						return err
					}

					if !l.DontClean {
						tegolaGeo, err = validate.CleanGeometry(ctx, sg, clipRegion)
						if err != nil {
							return fmt.Errorf("err making geometry valid: %w", err)
						}
					} else {
						tegolaGeo = sg
					}

					geo, err = convert.ToGeom(tegolaGeo)
					if err != nil {
						return nil
					}
				}

				if clipRegion != nil {
					// a provider may return points outside the tile: the
					// query box of a layer in another projection is wider
					// than the tile
					switch g := geo.(type) {
					case geom.Point:
						if !clipRegion.ContainsPoint(g) {
							return nil
						}
					case geom.MultiPoint:
						in := make(geom.MultiPoint, 0, len(g))
						for _, pt := range g {
							if clipRegion.ContainsPoint(pt) {
								in = append(in, pt)
							}
						}
						geo = in
					}
				}

				if isEmpty(geo) {
					// nothing of the feature is in the tile; a feature
					// without geometry is not a valid vector tile feature
					return nil
				}

				mvtLayer.AddFeatures(mvt.Feature{
					ID:       &f.ID,
					Tags:     f.Tags,
					Geometry: geo,
				})

				return nil
			})
			if err != nil {
				switch {
				case errors.Is(err, context.Canceled):
					// Do nothing if we were cancelled.

				// the underlying net.Dial function is not properly reporting
				// context.Canceled errors. Because of this, a string check on the error is performed.
				// there's an open issue for this and it appears it will be fixed eventually
				// but for now we have this check to avoid unnecessary logs
				// https://github.com/golang/go/issues/36208
				case strings.Contains(err.Error(), "operation was canceled"):
					// Do nothing, context was canceled

				default:
					// TODO (arolek): should we return an error to the response or just log the error?
					// we can't just write to the response as the WaitGroup is going to write to the response as well
					log.Errorf("err fetching tile (%v) features: %v", tile, err)
				}
				return
			}

			// add the layer to the slice position
			mvtLayers[i] = &mvtLayer
		}(i, layer)
	}

	// wait for the WaitGroup to finish
	wg.Wait()

	// stop processing if the context has an error. this check is necessary
	// otherwise the server continues processing even if the request was canceled
	// as the WaitGroup was not notified of the cancel
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// add layers to our tile
	err := mvtTile.AddLayers(mvtLayers...)
	if err != nil {
		return nil, err
	}

	// generate the MVT tile
	vtile, err := mvtTile.VTile(ctx)
	if err != nil {
		return nil, err
	}

	// encode our mvt tile
	return proto.Marshal(vtile)
}

// Encode will encode the given tile into mvt format
func (m Map) Encode(ctx context.Context, tile slippy.Tile, params provider.Params) ([]byte, error) {
	var (
		tileBytes []byte
		err       error
	)
	if m.HasMVTProvider() {
		tileBytes, err = m.encodeMVTProviderTile(ctx, tile, params)
	} else {
		tileBytes, err = m.encodeMVTTile(ctx, tile, params)
	}
	if err != nil {
		return nil, err
	}

	// buffer to store our compressed bytes
	var gzipBuf bytes.Buffer

	// compress the encoded bytes
	w := gzip.NewWriter(&gzipBuf)
	_, err = w.Write(tileBytes)
	if err != nil {
		return nil, err
	}

	// flush and close the writer
	if err = w.Close(); err != nil {
		return nil, err
	}

	// return encoded, gzipped tile
	return gzipBuf.Bytes(), nil
}

// polygonCleaner makes polygons valid and clips them. Tile coordinates have
// y pointing down.
var polygonCleaner = &makevalid.Makevalid{Order: winding.Order{YPositiveDown: true}}

// isEmpty reports whether the geometry has no coordinates.
func isEmpty(g geom.Geometry) bool {
	switch g := g.(type) {
	case nil:
		return true
	case geom.MultiPoint:
		return len(g) == 0
	case geom.LineString:
		return len(g) == 0
	case geom.MultiLineString:
		for _, ln := range g {
			if len(ln) != 0 {
				return false
			}
		}
		return true
	case geom.Polygon:
		return len(g) == 0
	case geom.MultiPolygon:
		return len(g) == 0
	}
	return false
}
