// Row decoding.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/filegdbtable.cpp
// (FileGDBTable::SelectRow, GetFieldValue, FileGDBDoubleDateToOGRDate,
// FileGDBDoubleTimeToOGRTime, FileGDBDateTimeWithOffsetToOGRDate).
// Original author: Even Rouault.
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"fmt"
	"math"
	"sync"
	"time"
)

// doubleDateToTime converts days since 1899-12-30 to a time, rounding to
// the second unless highPrecision is set (then only values within 1e-4 s of
// the next second are rounded), as FileGDBDoubleDateToOGRDate does. The
// result is a wall clock time in UTC.
func doubleDateToTime(v float64, highPrecision, dateOnly bool) time.Time {
	secs := (v - 25569.0) * 86400.0
	if math.IsNaN(secs) || secs < float64(math.MinInt64)+1000 || secs > float64(math.MaxInt64)-1000 {
		secs = 0
	}
	if !highPrecision {
		secs = math.Floor(secs + 0.5)
	} else if math.Mod(secs, 1.0) > 1-1e-4 {
		secs = math.Floor(secs + 0.5)
	}
	whole := int64(secs)
	t := time.Unix(whole, 0).UTC()
	if dateOnly {
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	}
	if highPrecision {
		frac := math.Mod(secs, 1.0)
		// OGR keeps seconds as a float32; keep nanoseconds rounded to the
		// microsecond to stay stable.
		ns := int64(math.Round(frac*1e6)) * 1000
		t = t.Add(time.Duration(ns))
	}
	return t
}

// doubleTimeToTime converts a fraction of a day to a time of day on
// 0000-01-01 UTC.
func doubleTimeToTime(v float64) time.Time {
	secs := v * 86400.0
	if math.IsNaN(secs) || secs < 0 || secs > 86400 {
		secs = 0
	}
	h := int(secs / 3600)
	m := (int(secs) % 3600) / 60
	s := math.Mod(secs, 60)
	whole := int(s)
	ns := int(math.Round((s-float64(whole))*1e6)) * 1000
	return time.Date(0, 1, 1, h, m, whole, ns, time.UTC)
}

// dateTimeWithOffset converts a local wall clock (days since 1899-12-30)
// and its UTC offset in minutes. ok is false when the offset is outside
// +/-14 hours, in which case the time is returned in UTC.
func dateTimeWithOffset(v float64, offsetMinutes int16) (time.Time, bool) {
	t := doubleDateToTime(v, true, false)
	if offsetMinutes < -14*60 || offsetMinutes > 14*60 {
		return t, false
	}
	loc := time.FixedZone("", int(offsetMinutes)*60)
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc), true
}

// formatGUID formats 16 stored bytes as {XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX}.
func formatGUID(b []byte) string {
	const hx = "0123456789ABCDEF"
	order := [16]int{3, 2, 1, 0, 5, 4, 7, 6, 8, 9, 10, 11, 12, 13, 14, 15}
	out := make([]byte, 0, 38)
	out = append(out, '{')
	for i, j := range order {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hx[b[j]>>4], hx[b[j]&0xf])
	}
	out = append(out, '}')
	return string(out)
}

// Row is one decoded record.
//
// Values holds one entry per field of the table, in field order. A nil
// entry is a NULL. The types are:
//
//	Int16                int16
//	Int32                int32
//	Int64                int64
//	Float32              float32
//	Float64              float64
//	String, XML          string
//	GUID, GlobalID       string, formatted {XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX}
//	DateTime             time.Time, wall clock in UTC (see Table.TimeInUTC)
//	Date                 time.Time at midnight UTC
//	Time                 time.Time on 0000-01-01 UTC
//	DateTimeWithOffset   time.Time in a fixed zone
//	Binary               []byte
//	Geometry             *Geometry
//	ObjectID             int64 (the FID)
//	Raster               int32 (managed), string (external path), []byte (inline)
type Row struct {
	FID    int64
	Values []any

	// GeomErr is set when the geometry blob could not be decoded; the
	// geometry value is then nil, as OGR reports it.
	GeomErr error
}

// readRowBlob reads the raw record of row iRow. It returns nil when the
// row is absent or deleted.
func (t *tableFile) readRowBlob(iRow int64) ([]byte, error) {
	off, deleted, err := t.rowOffset(iRow)
	if err != nil || off == 0 {
		return nil, err
	}
	if off > uint64(t.fileSize) || int64(off)+4 > t.fileSize {
		return nil, corruptf("row %d: offset beyond end of file", iRow+1)
	}
	// The length and, for a row of ordinary size, the row itself come in
	// one read.
	hp := headPool.Get().(*[rowReadAhead]byte)
	defer headPool.Put(hp)
	head := hp[:min(int64(rowReadAhead), t.fileSize-int64(off))]
	if _, err := t.f.ReadAt(head, int64(off)); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	n := u32(head)
	if deleted {
		n = uint32(-int32(n))
	}
	if n == 0 {
		// An empty blob: every field is read as absent.
		return []byte{}, nil
	}
	if n>>31 != 0 {
		return nil, corruptf("feature %d appears to be deleted, but index is out of sync", iRow+1)
	}
	if n < uint32(t.nullableBytes) || n > intMax-4 {
		return nil, corruptf("row %d: invalid blob length %d", iRow+1, n)
	}
	if int64(off)+4+int64(n) > t.fileSize {
		return nil, corruptf("invalid row length (%d) on feature %d", n, iRow+1)
	}
	buf := make([]byte, n)
	got := copy(buf, head[4:])
	if got < len(buf) {
		if _, err := t.f.ReadAt(buf[got:], int64(off)+4+int64(got)); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
	}
	return buf, nil
}

// rowReadAhead is how much of a row is read with its length.
const rowReadAhead = 1024

var headPool = sync.Pool{New: func() any { return new([rowReadAhead]byte) }}

// rowReader decodes fields of one blob sequentially.
type rowReader struct {
	t    *tableFile
	buf  []byte
	pos  int
	accN int
}

func (t *tableFile) newRowReader(buf []byte) rowReader {
	return rowReader{t: t, buf: buf, pos: t.nullableBytes}
}

// isNull consumes the null bit of field i (if nullable) and reports it.
func (r *rowReader) isNull(fld *Field) bool {
	if !fld.Nullable {
		return false
	}
	if len(r.buf) < r.t.nullableBytes {
		return true
	}
	n := testBit(r.buf, int64(r.accN))
	r.accN++
	return n
}

// skip skips the value of a non-null field.
func (r *rowReader) skip(fld *Field) error {
	var n int
	switch fld.Type {
	case FieldObjectID:
		return nil
	case FieldString, FieldXML, FieldGeometry, FieldBinary:
		l, ok := readVarUint32(r.buf, &r.pos)
		if !ok {
			return corruptf("field %s: bad length", fld.Name)
		}
		n = int(l)
	case FieldRaster:
		if fld.RasterKind == RasterManaged {
			n = 4
		} else {
			l, ok := readVarUint32(r.buf, &r.pos)
			if !ok {
				return corruptf("field %s: bad length", fld.Name)
			}
			n = int(l)
		}
	default:
		n = fixedSize(fld.Type)
	}
	if n < 0 || n > len(r.buf)-r.pos {
		return corruptf("field %s: value beyond end of record", fld.Name)
	}
	r.pos += n
	return nil
}

// bytesValue reads a varuint length followed by that many bytes.
func (r *rowReader) bytesValue(fld *Field) ([]byte, error) {
	l, ok := readVarUint32(r.buf, &r.pos)
	if !ok {
		return nil, corruptf("field %s: bad length", fld.Name)
	}
	if int64(l) > int64(len(r.buf)-r.pos) {
		return nil, corruptf("field %s: value beyond end of record", fld.Name)
	}
	b := r.buf[r.pos : r.pos+int(l)]
	r.pos += int(l)
	return b, nil
}

func (r *rowReader) fixed(fld *Field, n int) ([]byte, error) {
	if n > len(r.buf)-r.pos {
		return nil, corruptf("field %s: value beyond end of record", fld.Name)
	}
	b := r.buf[r.pos : r.pos+n]
	r.pos += n
	return b, nil
}

// value decodes the value of a non-null field. Geometry fields return
// the raw blob ([]byte).
func (r *rowReader) value(fld *Field, highPrecision bool) (any, error) {
	switch fld.Type {
	case FieldObjectID:
		return nil, nil
	case FieldString, FieldXML:
		b, err := r.bytesValue(fld)
		if err != nil {
			return nil, err
		}
		if r.t.stringsUTF8 || fld.Type != FieldString {
			return cstring(b), nil
		}
		return readUTF16(b, len(b)/2), nil
	case FieldInt16:
		b, err := r.fixed(fld, 2)
		if err != nil {
			return nil, err
		}
		return i16(b), nil
	case FieldInt32:
		b, err := r.fixed(fld, 4)
		if err != nil {
			return nil, err
		}
		return i32(b), nil
	case FieldFloat32:
		b, err := r.fixed(fld, 4)
		if err != nil {
			return nil, err
		}
		return f32(b), nil
	case FieldFloat64:
		b, err := r.fixed(fld, 8)
		if err != nil {
			return nil, err
		}
		return f64(b), nil
	case FieldDateTime, FieldDate:
		b, err := r.fixed(fld, 8)
		if err != nil {
			return nil, err
		}
		return doubleDateToTime(f64(b), highPrecision && fld.Type == FieldDateTime, fld.Type == FieldDate), nil
	case FieldGeometry, FieldBinary:
		b, err := r.bytesValue(fld)
		if err != nil {
			return nil, err
		}
		return b, nil
	case FieldRaster:
		if fld.RasterKind == RasterManaged {
			b, err := r.fixed(fld, 4)
			if err != nil {
				return nil, err
			}
			return i32(b), nil
		}
		b, err := r.bytesValue(fld)
		if err != nil {
			return nil, err
		}
		if fld.RasterKind == RasterExternal {
			return readUTF16(b, len(b)/2), nil
		}
		return b, nil
	case FieldGUID, FieldGlobalID:
		b, err := r.fixed(fld, uuidSize)
		if err != nil {
			return nil, err
		}
		return formatGUID(b), nil
	case FieldInt64:
		b, err := r.fixed(fld, 8)
		if err != nil {
			return nil, err
		}
		return i64(b), nil
	case FieldTime:
		b, err := r.fixed(fld, 8)
		if err != nil {
			return nil, err
		}
		return doubleTimeToTime(f64(b)), nil
	case FieldDateTimeWithOffset:
		b, err := r.fixed(fld, 10)
		if err != nil {
			return nil, err
		}
		v, _ := dateTimeWithOffset(f64(b), i16(b[8:]))
		return v, nil
	}
	return nil, corruptf("field %s: unknown type", fld.Name)
}
