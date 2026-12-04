// Public table access: rows, scans and geometry.

package fgdb

import (
	"errors"
	"iter"
	"math"
	"sync"
)

// ErrNoRow is returned by Table.Row for a FID with no live row.
var ErrNoRow = errors.New("fgdb: no such row")

// SRS describes the spatial reference of a geometry column.
type SRS struct {
	// WKT is the Esri WKT, from the XML definition when present, else as
	// stored in the .gdbtable.
	WKT string
	// WKID values from the XML definition (0 when absent).
	WKID, LatestWKID       int
	VCSWKID, LatestVCSWKID int
	// Authority and Code are the identifier OGR tries first: LatestWKID if
	// set, else WKID; codes above 32767 are ESRI codes, others EPSG.
	Authority string
	Code      int
}

// Subtype is one subtype of a feature class.
type Subtype struct {
	Code   int
	Name   string
	Fields []SubtypeField
}

// SubtypeField holds the per subtype domain and default of a field.
type SubtypeField struct {
	FieldName    string
	DomainName   string
	DefaultValue string
}

// Table is an opened table or feature class. It is safe for concurrent
// use by multiple goroutines.
type Table struct {
	Info TableInfo

	// Fields lists every column, in storage order (including the OBJECTID
	// and geometry columns).
	Fields    []*Field
	OIDField  int // index of the OBJECTID column, -1 if none
	GeomField int // index of the geometry column, -1 if none

	// GeometryType is the layer geometry type as OGR reports it (GeomNone
	// for tables without geometry, GeomUnknown for mixed multipatches).
	GeometryType GeomType
	HasZ, HasM   bool
	// ShapeFieldName and GeomNullable describe the geometry column (from
	// the XML definition when there is one).
	ShapeFieldName string
	GeomNullable   bool

	SRS *SRS // nil for tables without geometry or spatial reference

	// AliasName and TimeInUTC come from the XML definition.
	AliasName string
	TimeInUTC bool

	// AreaField and LengthField are the indexes of the Shape_Area and
	// Shape_Length columns named in the XML definition, -1 if none.
	AreaField, LengthField int

	// Subtypes, from the XML definition.
	SubtypeField   string
	DefaultSubtype int
	Subtypes       []Subtype

	// Definition and Documentation are the raw XML from GDB_Items ("" if
	// none).
	Definition    string
	Documentation string

	t   *tableFile
	dec *geomDecoder
	db  *DB

	idxOnce sync.Once
	indexes []*Index
	idxErr  error
	spxOnce sync.Once
	spx     *spatialIndex
	spxErr  error
	atxMu   sync.Mutex
	atx     map[string]atxEntry
}

// RowCount returns the number of live rows (the feature count OGR
// reports).
func (t *Table) RowCount() int64 { return t.t.validCount }

// MaxFID returns the largest FID that can hold a row.
func (t *Table) MaxFID() int64 { return t.t.totalCount }

// IsV9 reports whether the table uses the ArcGIS 9 layout.
func (t *Table) IsV9() bool { return t.t.isV9 }

// Version returns the .gdbtable format version (3 for 32-bit object ids,
// 4 for 64-bit object ids).
func (t *Table) Version() int { return t.t.version }

// ReliableFIDs is false for 64-bit object id tables whose sparse block map
// is not understood: FIDs are then row positions, and indexes are not
// used (as in OGR).
func (t *Table) ReliableFIDs() bool { return t.t.reliableOID }

// Extent returns the extent stored in the header of the geometry column.
// ok is false when there is no geometry column, no row, or the stored
// extent is NaN.
func (t *Table) Extent() (Envelope, bool) {
	if t.GeomField < 0 || t.t.validCount == 0 {
		return Envelope{}, false
	}
	gi := t.Fields[t.GeomField].Geom
	if math.IsNaN(gi.XMin) || math.IsNaN(gi.YMin) || math.IsNaN(gi.XMax) || math.IsNaN(gi.YMax) {
		return Envelope{}, false
	}
	return Envelope{gi.XMin, gi.YMin, gi.XMax, gi.YMax}, true
}

// FieldIndex returns the index of the named field (case insensitive), or
// -1.
func (t *Table) FieldIndex(name string) int {
	for i, f := range t.Fields {
		if f.Name == name {
			return i
		}
	}
	for i, f := range t.Fields {
		if equalFold(f.Name, name) {
			return i
		}
	}
	return -1
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// Row reads the row with the given FID. It returns ErrNoRow when the row
// is absent or deleted.
func (t *Table) Row(fid int64) (*Row, error) {
	blob, err := t.t.readRowBlob(fid - 1)
	if err != nil {
		return nil, err
	}
	if blob == nil {
		return nil, ErrNoRow
	}
	return t.decodeRow(fid, blob)
}

func (t *Table) decodeRow(fid int64, blob []byte) (*Row, error) {
	return t.decodeRowFields(fid, blob, nil)
}

// decodeRowFields decodes the fields marked in want (all of them when want
// is nil); the others are passed over and left nil.
func (t *Table) decodeRowFields(fid int64, blob []byte, want []bool) (*Row, error) {
	row := &Row{FID: fid, Values: make([]any, len(t.Fields))}
	rr := t.t.newRowReader(blob)
	for i, f := range t.Fields {
		if rr.isNull(f) {
			continue
		}
		if want != nil && !want[i] {
			if err := rr.skip(f); err != nil {
				return nil, err
			}
			continue
		}
		if f.Type == FieldObjectID {
			row.Values[i] = fid
			continue
		}
		v, err := rr.value(f, f.HighPrecision)
		if err != nil {
			return nil, err
		}
		if f.Type == FieldGeometry && i == t.GeomField {
			g, err := t.dec.decode(v.([]byte))
			if err != nil {
				row.GeomErr = err
			} else if g != nil {
				row.Values[i] = g
			}
			continue
		}
		row.Values[i] = v
	}
	return row, nil
}

// Geometry returns the geometry of the row, or nil.
func (r *Row) Geometry(t *Table) *Geometry {
	if t.GeomField < 0 {
		return nil
	}
	g, _ := r.Values[t.GeomField].(*Geometry)
	return g
}

// rowBlob reads row iRow, returning nil for absent rows.
func (t *Table) rowBlob(iRow int64) ([]byte, error) {
	return t.t.readRowBlob(iRow)
}

// Rows iterates over every live row in FID order. Iteration stops at the
// first error, which is yielded with a nil row.
func (t *Table) Rows() iter.Seq2[*Row, error] {
	return func(yield func(*Row, error) bool) {
		for iRow := int64(0); iRow < t.t.totalCount; iRow++ {
			iRow = t.t.nextBlockRow(iRow)
			if iRow >= t.t.totalCount {
				return
			}
			blob, err := t.t.readRowBlob(iRow)
			if err != nil {
				yield(nil, err)
				return
			}
			if blob == nil {
				continue
			}
			row, err := t.decodeRow(iRow+1, blob)
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(row, nil) {
				return
			}
		}
	}
}

// RawGeometry returns the stored geometry blob of a row and its stored
// bounding box (quantized integers converted back to coordinates), without
// decoding the vertices.
func (t *Table) rawGeometry(blob []byte) ([]byte, bool, error) {
	if t.GeomField < 0 {
		return nil, false, nil
	}
	rr := t.t.newRowReader(blob)
	for i, f := range t.Fields {
		if rr.isNull(f) {
			if i == t.GeomField {
				return nil, false, nil
			}
			continue
		}
		if i == t.GeomField {
			v, err := rr.value(f, false)
			if err != nil {
				return nil, false, err
			}
			return v.([]byte), true, nil
		}
		if err := rr.skip(f); err != nil {
			return nil, false, err
		}
	}
	return nil, false, nil
}
