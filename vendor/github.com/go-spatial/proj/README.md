[![Build Status](https://travis-ci.org/go-spatial/proj.svg?branch=master)](https://travis-ci.org/go-spatial/proj)
[![Report Card](https://goreportcard.com/badge/github.com/go-spatial/proj)](https://goreportcard.com/report/github.com/go-spatial/proj)
[![Coverage Status](https://coveralls.io/repos/github/go-spatial/proj/badge.svg?branch=master)](https://coveralls.io/github/go-spatial/proj?branch=master)
[![Godoc](http://img.shields.io/badge/godoc-reference-blue.svg?style=flat)](https://godoc.org/github.com/go-spatial/proj)
[![license](http://img.shields.io/badge/license-MIT-red.svg?style=flat)](https://github.com/go-spatial/proj/blob/master/LICENSE.md)


# proj: PROJ4, for Go!

Proj is a _selective_ and _on-going_ port of the venerable PROJ.4 project to
the Go language.

We do not intend to port all of PROJ.4: there is stuff in PROJ.4 that we'll probably never have a sufficient justification for bringing over. Likewise, we do not intend to do a verbatim port of the original code: naively translated C code doesn't make for maintainable (or idiomatic) Go code.


# Installation

To install the packages, preparatory to using them in your own code:

> go get -U github.com/go-spatial/proj

To copy the repo, preparatory to doing development:

> git clone https://github.com/go-spatial/proj
> go test ./...

See below for API usage instructions.


# Guiding Principles and Goals and Plans

In no particular order, these are the conditions we're imposing on ourselves:

* We are going to use the PROJ 5.0.1 release as our starting point.
* We will look to the `proj4js` project for suggestions as to what PROJ4 code does and does not need to be ported, and how.
* We will consider numerical results returned by PROJ.4 to be "truth" (within appropriate tolerances).
* We will try to port the "mathy" parts with close to a 1:1 correspondence, so as to avoid inadvertently damaging the algoirthms.
* The "infrastructure" parts, however, such as proj string parsing and the coordinate system classes -- _I'm looking at you, `PJ`_ -- will be generally rewritten in idiomatic Go.
* The `proj` command-line app will not be fully ported. Instead, we will provide a much simpler tool.
* All code will pass muster with the various Go linting and formatting tools.
* Unit tests will be implemented for pretty much everything, using the "side-by-side" `_test` package style. Even without testing all error return paths, but we expect to reach about 80% coverage.
* We will not port PROJ.4's new `gie` test harness directly; we will do a rewrite of a subset of it's features instead. The Go version fo `gie` should nonetheless be able to _parse_ all of PROJ.4's supplied `.gie` files.
* Go-style source code documentation will be provided.
* A set of small, clean usage examples will be provided.


# The APIs

There are three APIs: "the transformation API" (any CRS to any CRS), "the conversion API" (from `epsg:4326` to a projected code) and "the core API".

## The Transformation API

This API converts coordinates between any two coordinate reference systems
(CRSs) of the EPSG and ESRI authorities, or any described by a PROJ string or
WKT1. It is pure Go (no cgo, no PROJ installation, no data files at run time;
PROJ's grid files are read when a `GridSource` is given).

```go
	src, err := proj.Parse("EPSG:4326")  // or proj.FromEPSG(4326)
	if err != nil {
		panic(err)
	}
	dst, err := proj.Parse("EPSG:2229")  // NAD83 / California zone 5 (ftUS)
	if err != nil {
		panic(err)
	}
	tr, err := proj.NewTransformer(src, dst)
	if err != nil {
		panic(err)
	}

	xy := []float64{-118.25, 34.05, -117.16, 32.72} // lon, lat, lon, lat, ...
	if err := tr.Transform(xy); err != nil {
		// points that failed are NaN; the others are converted
	}
	fmt.Printf("%.2f %.2f\n", xy[0], xy[1]) // 6485936.67 1840672.32 (US feet)
```

The constructors:

```go
func FromEPSG(code int) (*CRS, error)
func FromAuthority(auth string, code int) (*CRS, error) // "EPSG" or "ESRI"
func FromProjString(s string) (*CRS, error)             // "+proj=utm +zone=33 +datum=WGS84"
func FromWKT(s string) (*CRS, error)                    // WKT1, OGC or Esri flavour
func Parse(s string) (*CRS, error)                      // any of the above, "EPSG:2229",
                                                        // "urn:ogc:def:crs:EPSG::2229", "2229"
func NewTransformer(src, dst *CRS) (*Transformer, error) // grids of DefaultGridSource, none by default
func NewTransformerWithGrids(src, dst *CRS, grids *GridSource) (*Transformer, error)
```

Grid files (optional):

```go
func NewGridSource(dirs ...string) *GridSource // looks grid files up by name in these directories
func GridSourceFromEnv() *GridSource            // PROJ_DATA (or PROJ_LIB), only when called
func SetDefaultGridSource(g *GridSource)        // what NewTransformer uses; nil (the default) is no grids
func DefaultGridSource() *GridSource
func (g *GridSource) Has(name string) bool
```

```go
	proj.SetDefaultGridSource(proj.NewGridSource("/opt/homebrew/share/proj")) // proj-data
	tr, _ := proj.NewTransformer(nad83, wgs84) // now uses the HPGN grids where they cover the point
```

And the `Transformer`:

```go
func (t *Transformer) Transform(xy []float64) error // in place, no allocation
func (t *Transformer) TransformPoint(x, y float64) (float64, float64, error)
func (t *Transformer) TransformBounds(b Bounds, densify int) (Bounds, error)
func (t *Transformer) Inverse() *Transformer
func (t *Transformer) Accuracy() Accuracy
func (t *Transformer) Approximate() bool
func (t *Transformer) OperationAt(x, y float64) (Operation, bool) // which datum operation a point uses
func (t *Transformer) Grids() *GridSource
```

Things to know:

* **Axis order is the GIS order:** longitude then latitude, easting then
  northing, whatever the authority says. The exceptions are the systems whose
  PROJ definition carries `+axis` (south and west oriented ones such as
  `EPSG:5513`, Krovak), which keep the directions PROJ gives them.
* **Geographic coordinates are in degrees**, also for the few systems the
  authority defines in grads.
* **Datum shifts are chosen per point by area of use**, as PROJ's
  `proj_trans` does. Each registry datum carries PROJ's grid-free
  operations to WGS 84 (null, 3 and 7 parameter Helmerts, each with its
  area and accuracy), in PROJ's order, and the list PROJ uses with every
  proj-data grid installed; pairs of datums with a direct operation carry
  both lists too. For each point the operation whose area holds it with the
  best accuracy wins (on a tie, the smaller area); when a grid does not
  cover the point the next best is tried, and after that the first
  grid-free operation; outside every area, the first one. The last
  operation used is tried first, so a
  run of points costs one box test each, and a CRS with a single operation
  costs nothing extra. An explicit `+towgs84` or WKT `TOWGS84` is used as
  given; a WKT datum without one that the registry knows gets its list.
  `OperationAt` says which operation a point uses, `Accuracy().Operations`
  lists them all. Heights are not carried: points are taken at height 0.
* **Horizontal grid shifts when a `GridSource` is given** (NADCON, NADCON5,
  HPGN/HARN, NTv2 such as Canada's, OSTN15 and the other proj-data GeoTIFF
  grids). With a `GridSource` the Transformer uses the operations PROJ
  would use with the same grid files installed (those whose files are
  missing are dropped, as PROJ drops them) and matches `cs2cs` run with
  those grids. Without one (the default) no grid is read and the results
  match `cs2cs` with no grid installed; for NAD83 this means the null
  transformation in the conterminous states, as PROJ without grids. When
  PROJ would use a grid that is missing, or when a datum is not known in
  terms of WGS 84 at all, `Accuracy()` says so (`Approximate` is true and
  `Notes` name the missing grid files). Grids are read lazily, once, by
  name from the source's directories; nothing is fetched over the network,
  and no environment variable is read unless `GridSourceFromEnv` is called.
  Only PROJ's GeoTIFF grids are read (the format of proj-data); vertical
  grids, deformation models and time-dependent operations are not used.
* `TransformBounds` densifies the edges (21 points per edge by default), as
  PROJ's `proj_trans_bounds` does, and handles the antimeridian (`MinX >
  MaxX`) and poles.
* `CRS` and `Transformer` values are immutable and safe for concurrent use.

The CRS registry (`internal/registry`) is generated from the PROJ database by
`go generate` in that directory (it needs PROJ's `projinfo` and `sqlite3`
installed then, not at run time, and PROJ must see no grid file: point
`PROJ_DATA` at a directory holding only `proj.db`; the generator refuses to
run otherwise; `PROJ_GRIDS` names the proj-data directory whose grids give
the lists with grids) and records the PROJ, EPSG and ESRI versions
it came from; `EPSG-TERMS.md` gives the EPSG attribution. `COVERAGE.md` lists
what is and is not covered, and how closely the results match PROJ.

The tests compare against reference data written by PROJ's `cs2cs` (see
`internal/cmd/genreference`); they do not need PROJ to run. The tests with
grids read proj-data from `/opt/homebrew/share/proj` (or
`PROJ_GRID_TEST_DIR`) and skip without it; `testdata/us_noaa_cnhpgn.tif`
(NOAA, public domain) lets one run everywhere.

## The Conversion API

This API is intended to be a dead-simple way to do a 2D projection from 4326. That is:

**You Have:** a point which uses two `float64` numbers to represent lon/lat degrees in an `epsg:4326` coordinate reference system

**You Want:** a point which uses two `float64` numbers to represent meters in a projected coordinate system such as "web mercator" (`epsg:3857`).

If that's what you need to do, then just do this:

```
	var lonlat = []float64{77.625583, 38.833846}

	xy, err := proj.Convert(proj.EPSG3395, lonlat)
	if err != nil {
		panic(err)
	}

	fmt.Printf("%.2f, %.2f\n", xy[0], xy[1])
```

Note that the `lonlat` array can contain more than two elements, so that you can project a whole set of points at once.

This API is stable and unlikely to change much. Any projected EPSG code of the registry can be used (a datum shift from WGS 84 is applied where the target's datum differs; see the Transformation API). The built-in codes and those added with `CustomProjection` keep their own definitions.


## The Core API

Beneath the Conversion API, in the `core` package, lies the _real_ API. With this API, you can provide a proj string (`+proj=utm +zone=32...`) and get back in return a coordinate system object and access to functions that perform forward and inverse operations (transformations or conversions).

_The Core API is a work in progress._ Only a subset of the full PROJ.4 operations are currently supported, and the structs and interfaces can be expected to evolve as we climb the hill to support more proj string keys, more projections, grid shifts, `.def` files, and so on.

For examples of how to sue the Core API, see the implementation of `proj.Convert` (in `Convert.go`) or the sample app in `cmd/proj`.


# The Packages

The proj repo contains these packages (directories):

* `proj` (top-level): the Transformation API and the Conversion API
* `proj/internal/registry`: the embedded EPSG and ESRI CRS table
* `proj/internal/cmd/genregistry`: builds that table from the PROJ database
* `proj/internal/cmd/genreference`: writes the `testdata` reference files with PROJ's `cs2cs`
* `proj/cmd/proj`: the simple `proj` command-line tool
* `proj/core`: the Core API, representing coordinate systems and conversion operations
* `proj/gie`: a naive implementation of the PROJ.4 `gie` tool, plus the full set of PROJ.4 test case files
* `proj/merror`: a little error package
* `proj/mlog`: a little logging package
* `proj/operations`: the actual coordinate operations; these routines tend to be closest to the original C code
* `proj/support`: misc structs and functions in support of the `core` package

Most of the packages have `_test.go` files that demonstrate how the various types and functions are (intended to be) used.


# Future Work

We need to support grid shifts, turn on more proj string keys, make the Ellipse and Datum types be more independent, port a zillion different projection formulae, the icky operation typing needs to be rethought, and on and on. Such future work on `proj` will likely be driven by what coordinate systems and operations people need to be supported: someone will provide a proj string that leads to successful numerical outputs in PROJ.4 but dies in proj.

We welcome your participation! See `CONTRIBUTING.md` and/or contact `mpg@flaxen.com` if you'd like to help out on the project.
