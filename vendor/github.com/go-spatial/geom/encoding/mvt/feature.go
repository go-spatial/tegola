package mvt

import (
	"context"
	"fmt"
	"log"

	"github.com/go-spatial/geom"
	vectorTile "github.com/go-spatial/geom/encoding/mvt/vector_tile"
	"github.com/go-spatial/geom/encoding/wkt"
	"github.com/go-spatial/geom/winding"
)

var (
	ErrNilFeature          = fmt.Errorf("feature is nil")
	ErrUnknownGeometryType = fmt.Errorf("unknown geometry type")
	ErrNilGeometryType     = fmt.Errorf("geometry is nil")
)

// TODO: Need to put in validation for the Geometry, as current the system
// does not check to make sure that the geometry is following the rules as
// laid out by the spec (i.e. polygons must not have the same start and end
// point).

// Feature describes a feature of a Layer. A layer will contain multiple features
// each of which has a geometry describing the interesting thing, and the metadata
// associated with it.
type Feature struct {
	ID       *uint64
	Tags     map[string]interface{}
	Geometry geom.Geometry
}

func (f Feature) String() string {
	g, err := wkt.EncodeString(f.Geometry)
	if err != nil {
		return fmt.Sprintf("encoding error for geom geom, %v", err)
	}

	if f.ID != nil {
		return fmt.Sprintf("{Feature: %v, GEO: %v, Tags: %+v}", *f.ID, g, f.Tags)
	}

	return fmt.Sprintf("{Feature: GEO: %v, Tags: %+v}", g, f.Tags)
}

// NewFeatures returns one or more features for the given Geometry
func NewFeatures(geo geom.Geometry, tags map[string]interface{}) (f []Feature) {
	if geo == nil {
		return f // return empty feature set for a nil geometry
	}

	if g, ok := geo.(geom.Collection); ok {
		geos := g.Geometries()
		for i := range geos {
			f = append(f, NewFeatures(geos[i], tags)...)
		}
		return f
	}

	f = append(f, Feature{
		Tags:     tags,
		Geometry: geo,
	})

	return f
}

// VTileFeature will return a vectorTile.Feature that would represent the Feature
func (f *Feature) VTileFeature(ctx context.Context, keys []string, vals []interface{}) (tf *vectorTile.Tile_Feature, err error) {
	return f.vTileFeature(ctx, newTagIndex(keys, vals))
}

func (f *Feature) vTileFeature(ctx context.Context, ix *tagIndex) (tf *vectorTile.Tile_Feature, err error) {
	tf = new(vectorTile.Tile_Feature)
	tf.Id = f.ID

	if tf.Tags, err = ix.tags(f); err != nil {
		return tf, err
	}

	geo, gtype, err := encodeGeometry(ctx, f.Geometry)
	if err != nil {
		return tf, err
	}

	if len(geo) == 0 {
		return nil, nil
	}

	tf.Geometry = geo
	tf.Type = &gtype

	return tf, nil
}

// These values came from: https://github.com/mapbox/vector-tile-spec/tree/master/2.1
const (
	cmdMoveTo    uint32 = 1
	cmdLineTo    uint32 = 2
	cmdClosePath uint32 = 7

	maxCmdCount uint32 = 0x1FFFFFFF
)

type Command uint32

// NewCommand return a new command encoder
func NewCommand(cmd uint32, count int) Command {
	return Command((cmd & 0x7) | (uint32(count) << 3))
}

//ID encodes the ID of the command
func (c Command) ID() uint32 {
	return uint32(c) & 0x7
}

//Count encode the count of elements in the command
func (c Command) Count() int {
	return int(uint32(c) >> 3)
}

func (c Command) String() string {
	switch c.ID() {
	case cmdMoveTo:
		return fmt.Sprintf("move Command with count %v", c.Count())
	case cmdLineTo:
		return fmt.Sprintf("line To command with count %v", c.Count())
	case cmdClosePath:
		return fmt.Sprintf("close path command with count %v", c.Count())
	default:
		return fmt.Sprintf("unknown command (%v) with count %v", c.ID(), c.Count())
	}
}

// encodeZigZag does the ZigZag encoding for small ints.
func encodeZigZag(i int64) uint32 {
	return uint32((i << 1) ^ (i >> 31))
}

// cursor reprsents the current position, this is needed to encode the geometry.
// the origin (0,0) is the top-left of the Tile.
type cursor struct {
	// The coordinates — these should be int64, when they were float64 they
	// introduced a slight drift in the coordinates.
	x int64
	y int64
}

// NewCursor creates a new cursor for drawing and MVT tile
func NewCursor() *cursor {
	return &cursor{}
}

// GetDeltaPointAndUpdate returns the delta of for the given point from the current
// cursor position
func (c *cursor) GetDeltaPointAndUpdate(p geom.Point) (dx, dy int64) {
	delta := c.moveCursorPoints([2]int64{int64(p.X()), int64(p.Y())})
	return delta[0][0], delta[0][1]
}

func (c *cursor) moveCursorPoints(pts ...[2]int64) (deltas [][2]int64) {
	deltas = make([][2]int64, len(pts))
	for i := range pts {
		deltas[i][0] = pts[i][0] - c.x
		deltas[i][1] = pts[i][1] - c.y
		c.x, c.y = pts[i][0], pts[i][1]
	}
	return deltas
}

func (c *cursor) encodeZigZagPt(pts [][2]int64) []uint32 {
	g := make([]uint32, 0, (2 * len(pts)))
	for _, dp := range pts {
		g = append(g, encodeZigZag(dp[0]), encodeZigZag(dp[1]))
	}
	return g
}

func (c *cursor) encodeCmd(cmd uint32, points [][2]float64) []uint32 {
	if len(points) == 0 {
		return []uint32{}
	}
	// new slice to hold our encode bytes. 2 bytes for each point pluse a command byte.
	g := make([]uint32, 0, (2*len(points))+1)
	// add the command integer
	g = append(g, cmd)

	// range through our points
	for _, p := range points {
		dx, dy := c.GetDeltaPointAndUpdate(geom.Point(p))
		// encode our delta point
		g = append(g, encodeZigZag(dx), encodeZigZag(dy))
	}

	return g
}

func (c *cursor) encodeLinearRing(order winding.Order, wo winding.Winding, ring [][2]float64) []uint32 {

	iring := make([][2]int64, len(ring))
	for i := range iring {
		// the process of truncating the float can cause the winding order to flip!
		iring[i][0], iring[i][1] = int64(ring[i][0]), int64(ring[i][1])
	}
	ringWinding := order.OfInt64Points(iring...)

	if ringWinding.IsColinear() {
		return []uint32{}
	}

	if ringWinding != wo {
		if debug {
			log.Printf("(0) RING WKT:\n%v", wkt.MustEncode(geom.LineString(ring)))
			log.Printf("(1) winding order: \n\tpts: %v\n\two : %v", ringWinding, wo)
		}
		// need to reverse the points in the ring
		for i := len(iring)/2 - 1; i >= 0; i-- {
			opp := len(iring) - 1 - i
			iring[i], iring[opp] = iring[opp], iring[i]
		}
		if debug {
			log.Printf("(2) RING WKT:\n%v", wkt.MustEncode(geom.LineString(ring)))
			log.Printf("(2) winding order: \n\tpts: %v\n\two : %v", ringWinding, wo)
		}
	}

	deltas := c.moveCursorPoints(iring...)

	// 3 is for the three commands that it takes to describe a ring: move to, line to, and close
	g := make([]uint32, 0, (2*len(iring))+3)

	// move to first point
	g = append(g,
		uint32(NewCommand(cmdMoveTo, 1)),
		encodeZigZag(deltas[0][0]),
		encodeZigZag(deltas[0][1]),
	)

	// line to each of the other points
	g = append(g, uint32(NewCommand(cmdLineTo, len(deltas)-1)))
	g = append(g, c.encodeZigZagPt(deltas[1:])...)

	// Close path
	g = append(g, uint32(NewCommand(cmdClosePath, 1)))

	return g
}

func (c *cursor) encodePolygon(geo geom.Polygon) []uint32 {
	g := []uint32{}

	lines := geo.LinearRings()
	for i := range lines {
		// bail if number of points is less than two
		if len(lines[i]) < 2 {
			if i != 0 {
				continue
			}
			return g
		}

		// https://github.com/mapbox/vector-tile-spec/tree/master/2.1#4344-polygon-geometry-type
		// An exterior ring is DEFINED as a linear ring having a positive area
		// as calculated by applying the surveyor's formula to the vertices of
		// the polygon in tile coordinates. In the tile coordinate system (with
		// the Y axis positive down and X axis positive to the right) this makes
		// the exterior ring's winding order appear clockwise.
		//
		// An interior ring is DEFINED as a linear ring having a negative area as
		// calculated by applying the surveyor's formula to the vertices of the
		// polygon in tile coordinates. In the tile coordinate system (with the
		// Y axis positive down and X axis positive to the right) this makes the
		// interior ring's winding order appear counterclockwise.
		order := winding.Order{YPositiveDown: true}
		wo := winding.CounterClockwise
		if i == 0 {
			wo = winding.Clockwise
		}
		g = append(g, c.encodeLinearRing(order, wo, lines[i])...)
	}
	return g
}

// MoveTo encodes a move to command for the given points
func (c *cursor) MoveTo(points ...[2]float64) []uint32 {
	return c.encodeCmd(uint32(NewCommand(cmdMoveTo, len(points))), points)
}

// LineTo encodes a line to command for the given points
func (c *cursor) LineTo(points ...[2]float64) []uint32 {
	return c.encodeCmd(uint32(NewCommand(cmdLineTo, len(points))), points)
}

// ClosePath encodes a close path command
func (c *cursor) ClosePath() uint32 {
	return uint32(NewCommand(cmdClosePath, 1))
}

// encodeGeometry will take a geom.Geometry and encode it according to the
// mapbox vector_tile spec.
func encodeGeometry(ctx context.Context, geometry geom.Geometry) (g []uint32, vtyp vectorTile.Tile_GeomType, err error) {
	if geometry == nil {
		return nil, vectorTile.Tile_UNKNOWN, ErrNilGeometryType
	}

	c := NewCursor()

	switch t := geometry.(type) {
	case geom.Point:
		g = append(g, c.MoveTo(t)...)
		return g, vectorTile.Tile_POINT, nil

	case geom.MultiPoint:
		g = append(g, c.MoveTo(t.Points()...)...)
		return g, vectorTile.Tile_POINT, nil

	case geom.LineString:
		points := t.Vertices()
		g = append(g, c.MoveTo(points[0])...)
		g = append(g, c.LineTo(points[1:]...)...)
		return g, vectorTile.Tile_LINESTRING, nil

	case geom.MultiLineString:
		lines := t.LineStrings()
		for _, l := range lines {
			points := geom.LineString(l).Vertices()
			g = append(g, c.MoveTo(points[0])...)
			g = append(g, c.LineTo(points[1:]...)...)
		}
		return g, vectorTile.Tile_LINESTRING, nil

	case geom.Polygon:
		g = append(g, c.encodePolygon(t)...)
		return g, vectorTile.Tile_POLYGON, nil

	case geom.MultiPolygon:
		polygons := t.Polygons()
		for _, p := range polygons {
			g = append(g, c.encodePolygon(p)...)
		}
		return g, vectorTile.Tile_POLYGON, nil

	case *geom.MultiPolygon:
		if t == nil {
			return g, vectorTile.Tile_POLYGON, nil
		}

		polygons := t.Polygons()
		for _, p := range polygons {
			g = append(g, c.encodePolygon(p)...)
		}
		return g, vectorTile.Tile_POLYGON, nil

	default:
		return nil, vectorTile.Tile_UNKNOWN, ErrUnknownGeometryType
	}
}

// keyvalMapsFromFeatures returns a key map and value map, to help with the translation
// to mapbox tile format. In the Tile format, the Tile contains a mapping of all the unique
// keys and values, and then each feature contains a vector map to these two. This is an
// intermediate data structure to help with the construction of the three mappings.
func keyvalMapsFromFeatures(features []Feature) (keyMap []string, valMap []interface{}, err error) {
	keys := map[string]struct{}{}
	vals := map[interface{}]struct{}{}
	for _, f := range features {
		for k, v := range f.Tags {
			if _, seen := keys[k]; !seen {
				keys[k] = struct{}{}
				keyMap = append(keyMap, k)
			}
			if v == nil {
				// ignore nil types
				continue
			}
			vk, ok := tagValueKey(v)
			if !ok {
				return keyMap, valMap, fmt.Errorf("unsupported type for value(%v) with key(%v) in tags for feature %v.", v, k, f)
			}
			if _, seen := vals[vk]; !seen {
				vals[vk] = struct{}{}
				valMap = append(valMap, v)
			}
		}
	}
	return keyMap, valMap, nil
}

// keyvalTagsMap will return the tags map as expected by the mapbox tile spec. It takes
// a keyMap and a valueMap that list the the order of the expected keys and values. It will
// return a vector map that refers to these two maps.
func keyvalTagsMap(keyMap []string, valueMap []interface{}, f *Feature) (tags []uint32, err error) {
	return newTagIndex(keyMap, valueMap).tags(f)
}

// stringerKey keeps a fmt.Stringer's text apart from a plain string of the
// same text: the two are different values in a tile.
type stringerKey string

// tagValueKey returns a map key under which two tag values are the same
// value of a tile: the same type and value, or for fmt.Stringers the same
// text. It reports false for a type a tile cannot hold.
func tagValueKey(v interface{}) (interface{}, bool) {
	switch tv := v.(type) {
	case string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, bool:
		return tv, true
	case fmt.Stringer:
		return stringerKey(tv.String()), true
	}
	return nil, false
}

// tagIndex finds the position of a key or a value in the tables of a layer
// without searching them: a search for each tag of each feature made the
// encoding of a layer of many distinct values quadratic.
type tagIndex struct {
	keys map[string]uint32
	vals map[interface{}]uint32
}

func newTagIndex(keyMap []string, valueMap []interface{}) *tagIndex {
	ix := &tagIndex{keys: make(map[string]uint32, len(keyMap)), vals: make(map[interface{}]uint32, len(valueMap))}
	for i, k := range keyMap {
		if _, seen := ix.keys[k]; !seen {
			ix.keys[k] = uint32(i)
		}
	}
	for i, v := range valueMap {
		if vk, ok := tagValueKey(v); ok {
			if _, seen := ix.vals[vk]; !seen {
				ix.vals[vk] = uint32(i)
			}
		}
	}
	return ix
}

// tags returns the tags of a feature as the tile holds them: pairs of the
// positions of each key and value.
func (ix *tagIndex) tags(f *Feature) (tags []uint32, err error) {
	if f == nil {
		return nil, ErrNilFeature
	}
	for key, val := range f.Tags {
		kidx, ok := ix.keys[key]
		if !ok {
			log.Printf("did not find key (%v) in keymap.", key)
			return tags, fmt.Errorf("did not find key (%v) in keymap.", key)
		}
		// if val is nil we skip it for now
		// https://github.com/mapbox/vector-tile-spec/issues/62
		if val == nil {
			continue
		}
		vk, ok := tagValueKey(val)
		if !ok {
			return tags, fmt.Errorf("value (%[1]v) of type (%[1]T) for key (%[2]v) is not supported.", val, key)
		}
		vidx, ok := ix.vals[vk]
		if !ok {
			return tags, fmt.Errorf("did not find a value: %v in valuemap.", val)
		}
		tags = append(tags, kidx, vidx)
	}
	return tags, nil
}
