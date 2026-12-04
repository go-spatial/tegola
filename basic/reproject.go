package basic

import (
	"fmt"
	"os"
	"sync"

	"github.com/go-spatial/geom"
	"github.com/go-spatial/proj"
)

// Reprojection between any two coordinate reference systems.
//
// A system is named by its SRID. The SRID is looked up among the systems
// registered with RegisterCRS, then as an EPSG code, then as an Esri code
// (Esri geodatabases use WKIDs such as 102100 that are not in EPSG).

var (
	crsLock sync.RWMutex
	// customCRS holds the systems registered by providers
	customCRS = map[uint64]*proj.CRS{}
	// transformers caches a transformer per pair of SRIDs; a
	// *proj.Transformer is safe for concurrent use
	transformers sync.Map // [2]uint64 -> *proj.Transformer
)

// RegisterCRS defines the coordinate reference system of an SRID from a WKT,
// a PROJ string or an authority code ("EPSG:2231"). Providers use it for
// systems their data defines itself, which no registry knows. A definition
// registered for an SRID takes precedence over the built in registries.
func RegisterCRS(srid uint64, definition string) error {
	crs, err := proj.Parse(definition)
	if err != nil {
		return fmt.Errorf("srid %v: %w", srid, err)
	}
	crsLock.Lock()
	customCRS[srid] = crs
	crsLock.Unlock()
	// drop transformers built from an earlier definition
	transformers.Range(func(k, _ any) bool {
		if pair := k.([2]uint64); pair[0] == srid || pair[1] == srid {
			transformers.Delete(k)
		}
		return true
	})
	return nil
}

// KnownSRID reports whether geometries in the SRID can be reprojected.
func KnownSRID(srid uint64) bool {
	_, err := crsFor(srid)
	return err == nil
}

func crsFor(srid uint64) (*proj.CRS, error) {
	crsLock.RLock()
	crs, ok := customCRS[srid]
	crsLock.RUnlock()
	if ok {
		return crs, nil
	}
	crs, err := proj.FromEPSG(int(srid))
	if err == nil {
		return crs, nil
	}
	if crs, esriErr := proj.FromAuthority("ESRI", int(srid)); esriErr == nil {
		return crs, nil
	}
	return nil, fmt.Errorf("srid %v: %w", srid, err)
}

func transformer(from, to uint64) (*proj.Transformer, error) {
	key := [2]uint64{from, to}
	if t, ok := transformers.Load(key); ok {
		return t.(*proj.Transformer), nil
	}
	src, err := crsFor(from)
	if err != nil {
		return nil, err
	}
	dst, err := crsFor(to)
	if err != nil {
		return nil, err
	}
	t, err := proj.NewTransformer(src, dst)
	if err != nil {
		return nil, fmt.Errorf("srid %v to %v: %w", from, to, err)
	}
	transformers.Store(key, t)
	return t, nil
}

// Transform returns a copy of the geometry reprojected from one SRID to
// another.
func Transform(from, to uint64, geometry geom.Geometry) (geom.Geometry, error) {
	if from == to {
		return CloneGeometry(geometry)
	}
	t, err := transformer(from, to)
	if err != nil {
		return nil, err
	}
	return ApplyToPoints(geometry, func(coords ...float64) ([]float64, error) {
		if len(coords) < 2 {
			return nil, fmt.Errorf("a point needs two coordinates, got %v", len(coords))
		}
		x, y, err := t.TransformPoint(coords[0], coords[1])
		if err != nil {
			return nil, err
		}
		return []float64{x, y}, nil
	})
}

// TransformExtent returns the extent in the target SRID that holds the given
// extent. The edges are followed, not just the corners: the sides of a box
// are curves in another projection.
func TransformExtent(from, to uint64, ext *geom.Extent) (*geom.Extent, error) {
	if from == to {
		return ext.Clone(), nil
	}
	t, err := transformer(from, to)
	if err != nil {
		return nil, err
	}
	b, err := t.TransformBounds(proj.Bounds{MinX: ext.MinX(), MinY: ext.MinY(), MaxX: ext.MaxX(), MaxY: ext.MaxY()}, 0)
	if err != nil {
		return nil, fmt.Errorf("srid %v to %v: %w", from, to, err)
	}
	if b.MinX > b.MaxX {
		// the extent crosses the antimeridian, which a geom.Extent can not
		// say; all longitudes hold it
		b.MinX, b.MaxX = -180, 180
	}
	return geom.NewExtent([2]float64{b.MinX, b.MinY}, [2]float64{b.MaxX, b.MaxY}), nil
}

// firstDefinedSRID is the first of the SRIDs that RegisterCRSDefinition hands
// out. They are above every code a registry or a database uses.
const firstDefinedSRID = 1 << 32

var definedSRID = map[string]uint64{}

// RegisterCRSDefinition registers a coordinate reference system that has no
// SRID of its own, from a WKT or a PROJ string, and returns the SRID to use
// for it. The same definition always gets the same SRID.
func RegisterCRSDefinition(definition string) (uint64, error) {
	crs, err := proj.Parse(definition)
	if err != nil {
		return 0, err
	}
	crsLock.Lock()
	defer crsLock.Unlock()
	if srid, ok := definedSRID[definition]; ok {
		return srid, nil
	}
	srid := uint64(firstDefinedSRID + len(definedSRID))
	definedSRID[definition] = srid
	customCRS[srid] = crs
	return srid, nil
}

// SetGridDirs names the directories in which datum grids (the GeoTIFF files
// of PROJ's proj-data) are looked for. Transformations between systems on
// different datums then use the grids that are there, as PROJ does. Call it
// before any geometry is reprojected.
func SetGridDirs(dirs ...string) error {
	for _, d := range dirs {
		fi, err := os.Stat(d)
		if err != nil {
			return fmt.Errorf("proj grids: %w", err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("proj grids: %v is not a directory", d)
		}
	}
	proj.SetDefaultGridSource(proj.NewGridSource(dirs...))
	// drop transformers built without the grids
	transformers.Range(func(k, _ any) bool {
		transformers.Delete(k)
		return true
	})
	return nil
}
