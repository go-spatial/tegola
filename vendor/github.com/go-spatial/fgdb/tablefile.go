// Reading of .gdbtable / .gdbtablx headers and field descriptions.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/filegdbtable.cpp
// (FileGDBTable::Open, ReadTableXHeaderV3, ReadTableXHeaderV4,
// IsLikelyFeatureAtOffset, GuessFeatureLocations, GetOffsetInTableForRow).
// Original author: Even Rouault.
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"fmt"
	"math"
	"math/bits"
	"sync"
	"unicode/utf8"
)

// Table geometry types stored in the field description header.
const (
	tableGeomNone       = 0
	tableGeomPoint      = 1
	tableGeomMultiPoint = 2
	tableGeomLine       = 3
	tableGeomPolygon    = 4
	tableGeomMultiPatch = 9
)

func isValidLayerGeomType(b byte) bool { return b <= tableGeomPolygon || b == tableGeomMultiPatch }

const (
	maskNullable = 1
	maskRequired = 2
	maskEditable = 4
	uuidSize     = 16
	intMax       = math.MaxInt32
)

// esriNaN is the quiet NaN written by Esri software for unset extents.
var esriNaN = math.Float64frombits(0x7FF8000000000001)

// tableFile is one opened .gdbtable with its .gdbtablx. It is immutable
// after open, so it can be shared by concurrent readers.
type tableFile struct {
	base string // "a00000009"
	f    file
	fx   file // nil when the .gdbtablx is absent or not needed

	// the whole .gdbtablx, read once on the first row lookup when it is
	// small enough to hold (nil otherwise)
	fxOnce sync.Once
	fxData []byte

	version             int // 3 or 4
	validCount          int64
	totalCount          int64
	headerBufferMaxSize uint32
	offsetFieldDesc     uint64
	fieldDescLength     uint32
	isV9                bool
	geomType            byte
	stringsUTF8         bool
	hasM, hasZ          bool

	fields        []*Field
	oidField      int
	geomField     int
	nullableCount int
	nullableBytes int

	tablxOffsetSize int64
	n1024Blocks     uint64
	blockMap        []byte
	blockPrefix     []uint32 // blocks present before each byte of blockMap
	reliableOID     bool

	guessedOffsets []uint64 // when there is no .gdbtablx
	fileSize       int64
}

const deletedMark = uint64(1) << 63

func readFull(f file, off int64, n int) ([]byte, error) {
	if off < 0 || n < 0 || off > f.Size() || int64(n) > f.Size()-off {
		return nil, corruptf("read of %d bytes at offset %d beyond end of file (%d bytes)", n, off, f.Size())
	}
	b := make([]byte, n)
	if _, err := f.ReadAt(b, off); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return b, nil
}

// openTableFile opens base.gdbtable (and base.gdbtablx) from src.
func openTableFile(src *source, base string) (*tableFile, error) {
	if src.exists(base + ".gdbtable.cdf") {
		return nil, fmt.Errorf("%w: %s uses the Compressed Data Format (CDF), which is not handled", ErrUnsupported, base)
	}
	if src.exists(base + ".gdbtable.sdc") {
		return nil, fmt.Errorf("%w: %s uses Smart Data Compression (SDC), which is not handled", ErrUnsupported, base)
	}
	f, err := src.open(base + ".gdbtable")
	if err != nil {
		return nil, err
	}
	t := &tableFile{base: base, f: f, oidField: -1, geomField: -1, reliableOID: true, fileSize: f.Size()}
	if err := t.open(src); err != nil {
		return nil, fmt.Errorf("%s.gdbtable: %w", base, err)
	}
	return t, nil
}

func (t *tableFile) open(src *source) error {
	hdr, err := readFull(t.f, 0, 40)
	if err != nil {
		return err
	}
	switch v := i32(hdr); v {
	case 3, 4:
		t.version = int(v)
	default:
		return fmt.Errorf("%w: version %d of the FileGeodatabase format", ErrUnsupported, uint32(v))
	}
	if t.version == 3 {
		t.validCount = int64(i32(hdr[4:]))
	} else {
		t.validCount = i64(hdr[16:])
	}
	if t.validCount < 0 {
		return corruptf("negative valid record count")
	}
	t.headerBufferMaxSize = u32(hdr[8:])

	if t.validCount > 0 {
		if src.exists(t.base + ".gdbtablx") {
			t.fx, err = src.open(t.base + ".gdbtablx")
			if err != nil {
				return err
			}
			if t.version == 3 {
				err = t.readTablxV3()
			} else {
				err = t.readTablxV4()
			}
			if err != nil {
				return fmt.Errorf("gdbtablx: %w", err)
			}
		}
	}
	if t.fx != nil && t.validCount > t.totalCount {
		// The C++ warns and trusts the .gdbtablx, for safety.
		t.validCount = t.totalCount
	}

	t.offsetFieldDesc = u64(hdr[32:])
	if t.offsetFieldDesc > uint64(t.fileSize) {
		return corruptf("field description offset beyond end of file")
	}
	fd, err := readFull(t.f, int64(t.offsetFieldDesc), 14)
	if err != nil {
		return err
	}
	t.fieldDescLength = u32(fd)
	t.isV9 = u32(fd[4:]) == 3
	if t.fieldDescLength > 10*1024*1024 || t.fieldDescLength < 10 {
		return corruptf("invalid field description length %d", t.fieldDescLength)
	}
	if isValidLayerGeomType(fd[8]) {
		t.geomType = fd[8]
	}
	t.stringsUTF8 = fd[9]&1 != 0
	t.hasM = fd[11]&(1<<6) != 0
	t.hasZ = fd[11]&(1<<7) != 0
	nFields := int(u16(fd[12:]))
	if t.fx == nil && nFields == 0 {
		return corruptf("no fields and no .gdbtablx")
	}
	remaining := int(t.fieldDescLength) - 10
	buf, err := readFull(t.f, int64(t.offsetFieldDesc)+14, remaining)
	if err != nil {
		return err
	}
	if err := t.parseFields(buf, nFields); err != nil {
		return err
	}
	t.nullableBytes = (t.nullableCount + 7) / 8

	if t.validCount > 0 && t.fx == nil {
		if !t.guessFeatureLocations() {
			return corruptf("no .gdbtablx and no feature found")
		}
	}
	return nil
}

func (t *tableFile) parseFields(b []byte, nFields int) error {
	p := 0
	rem := func() int { return len(b) - p }
	for i := 0; i < nFields; i++ {
		if rem() < 1 {
			return corruptf("field %d: truncated", i)
		}
		n := int(b[p])
		p++
		if n > rem()/2 {
			return corruptf("field %d: name too long", i)
		}
		name := readUTF16(b[p:], n)
		p += 2 * n
		if rem() < 1 {
			return corruptf("field %d: truncated", i)
		}
		n = int(b[p])
		p++
		if n > rem()/2 {
			return corruptf("field %d: alias too long", i)
		}
		alias := readUTF16(b[p:], n)
		p += 2 * n
		if rem() < 1 {
			return corruptf("field %d: truncated", i)
		}
		typ := FieldType(b[p])
		p++
		if typ > FieldDateTimeWithOffset {
			return corruptf("field %s: unhandled field type %d", name, typ)
		}
		fld := &Field{Name: name, Alias: alias, Type: typ}
		if typ != FieldGeometry && typ != FieldRaster {
			var flags byte
			defLen := 0
			switch typ {
			case FieldString:
				if rem() < 6 {
					return corruptf("field %s: truncated", name)
				}
				w := i32(b[p:])
				if w < 0 {
					return corruptf("field %s: negative width", name)
				}
				fld.Width = int(w)
				flags = b[p+4]
				p += 5
				v, ok := readVarUint32(b, &p)
				if !ok {
					return corruptf("field %s: bad default length", name)
				}
				defLen = int(v)
			case FieldObjectID, FieldBinary, FieldGUID, FieldGlobalID, FieldXML:
				if rem() < 2 {
					return corruptf("field %s: truncated", name)
				}
				flags = b[p+1]
				p += 2
			default:
				if rem() < 3 {
					return corruptf("field %s: truncated", name)
				}
				flags = b[p+1]
				defLen = int(b[p+2])
				p += 3
			}
			if defLen > 0 {
				if rem() < defLen {
					return corruptf("field %s: truncated default value", name)
				}
				fld.Default = t.decodeDefault(typ, b[p:p+defLen])
				p += defLen
			}
			if typ == FieldObjectID {
				if flags != maskRequired {
					return corruptf("field %s: unexpected OBJECTID flags %d", name, flags)
				}
				if t.oidField >= 0 {
					return corruptf("more than one OBJECTID field")
				}
				t.oidField = len(t.fields)
			}
			fld.Nullable = flags&maskNullable != 0
			fld.Required = flags&maskRequired != 0
			fld.Editable = flags&maskEditable != 0
			t.fields = append(t.fields, fld)
		} else {
			if typ == FieldGeometry {
				if t.geomField >= 0 {
					return corruptf("more than one geometry field")
				}
				t.geomField = len(t.fields)
			}
			gi := &GeomInfo{
				XMin: esriNaN, YMin: esriNaN, XMax: esriNaN, YMax: esriNaN,
				ZMin: esriNaN, ZMax: esriNaN, MMin: esriNaN, MMax: esriNaN,
			}
			fld.Geom = gi
			t.fields = append(t.fields, fld)
			if rem() < 2 {
				return corruptf("field %s: truncated", name)
			}
			flags := b[p+1]
			fld.Nullable = flags&maskNullable != 0
			fld.Required = flags&maskRequired != 0
			fld.Editable = flags&maskEditable != 0
			p += 2
			if typ == FieldRaster {
				if rem() < 1 {
					return corruptf("field %s: truncated", name)
				}
				n := int(b[p])
				p++
				if rem() < 2*n+1 {
					return corruptf("field %s: truncated", name)
				}
				fld.RasterColumnName = readUTF16(b[p:], n)
				p += 2 * n
			}
			if rem() < 2 {
				return corruptf("field %s: truncated", name)
			}
			wktLen := int(u16(b[p:]))
			p += 2
			if rem() < 1+wktLen {
				return corruptf("field %s: truncated WKT", name)
			}
			gi.WKT = readUTF16(b[p:], wktLen/2)
			p += wktLen
			gflags := b[p]
			p++
			gi.HasMOriginScale = gflags&2 != 0
			gi.HasZOriginScale = gflags&4 != 0
			readF := func() float64 {
				v := f64(b[p:])
				p += 8
				return v
			}
			if typ == FieldGeometry || gflags > 0 {
				need := 4
				if typ == FieldGeometry {
					need += 4
				}
				if gi.HasMOriginScale {
					need += 3
				}
				if gi.HasZOriginScale {
					need += 3
				}
				if rem() < 8*need {
					return corruptf("field %s: truncated", name)
				}
				gi.XOrigin = readF()
				gi.YOrigin = readF()
				gi.XYScale = readF()
				if gi.XYScale == 0 {
					return corruptf("field %s: zero xy scale", name)
				}
				if gi.HasMOriginScale {
					gi.MOrigin = readF()
					gi.MScale = readF()
				}
				if gi.HasZOriginScale {
					gi.ZOrigin = readF()
					gi.ZScale = readF()
				}
				gi.XYTolerance = readF()
				if gi.HasMOriginScale {
					gi.MTolerance = readF()
				}
				if gi.HasZOriginScale {
					gi.ZTolerance = readF()
				}
			}
			if typ == FieldRaster {
				if rem() < 1 {
					return corruptf("field %s: truncated", name)
				}
				fld.RasterKind = RasterKind(b[p])
				p++
			} else {
				if rem() < 32 {
					return corruptf("field %s: truncated extent", name)
				}
				gi.XMin = readF()
				gi.YMin = readF()
				gi.XMax = readF()
				gi.YMax = readF()
				if t.hasZ {
					if rem() < 16 {
						return corruptf("field %s: truncated", name)
					}
					gi.ZMin = readF()
					gi.ZMax = readF()
				}
				if t.hasM {
					if rem() < 16 {
						return corruptf("field %s: truncated", name)
					}
					gi.MMin = readF()
					gi.MMax = readF()
				}
				if rem() < 5 {
					return corruptf("field %s: truncated", name)
				}
				p++
				n := u32(b[p:])
				p += 4
				if n == 0 || n > 3 {
					return corruptf("field %s: invalid grid count %d", name, n)
				}
				if rem() < int(n)*8 {
					return corruptf("field %s: truncated", name)
				}
				for j := uint32(0); j < n; j++ {
					gi.GridResolution = append(gi.GridResolution, readF())
				}
			}
		}
		if t.fields[len(t.fields)-1].Nullable {
			t.nullableCount++
		}
	}
	return nil
}

func (t *tableFile) decodeDefault(typ FieldType, b []byte) any {
	switch {
	case typ == FieldString:
		if t.stringsUTF8 {
			return cstring(b)
		}
		return readUTF16(b, len(b)/2)
	case typ == FieldInt16 && len(b) == 2:
		return i16(b)
	case typ == FieldInt32 && len(b) == 4:
		return i32(b)
	case typ == FieldFloat32 && len(b) == 4:
		return f32(b)
	case typ == FieldFloat64 && len(b) == 8:
		return f64(b)
	case (typ == FieldDateTime || typ == FieldDate) && len(b) == 8:
		return doubleDateToTime(f64(b), true, typ == FieldDate)
	case typ == FieldTime && len(b) == 8:
		return doubleTimeToTime(f64(b))
	case typ == FieldInt64 && len(b) == 8:
		return i64(b)
	case typ == FieldDateTimeWithOffset && len(b) == 10:
		v, _ := dateTimeWithOffset(f64(b), i16(b[8:]))
		return v
	}
	return nil
}

func (t *tableFile) readTablxV3() error {
	hdr, err := readFull(t.fx, 0, 16)
	if err != nil {
		return err
	}
	if v := int(u32(hdr)); v != t.version {
		return corruptf(".gdbtablx version is %d whereas it should be %d", v, t.version)
	}
	t.n1024Blocks = uint64(u32(hdr[4:]))
	t.totalCount = int64(i32(hdr[8:]))
	if t.n1024Blocks == 0 {
		if t.totalCount != 0 {
			return corruptf("record count without blocks")
		}
	} else if t.totalCount < 0 {
		return corruptf("negative record count")
	}
	t.tablxOffsetSize = int64(u32(hdr[12:]))
	if t.tablxOffsetSize < 4 || t.tablxOffsetSize > 6 {
		return corruptf("invalid offset size %d", t.tablxOffsetSize)
	}
	trailerOff := 16 + t.tablxOffsetSize*1024*int64(t.n1024Blocks)
	if t.n1024Blocks != 0 {
		tr, err := readFull(t.fx, trailerOff, 16)
		if err != nil {
			return err
		}
		nWords := u32(tr)
		nBits := u32(tr[4:])
		if nBits > 1+intMax/1024 {
			return corruptf("invalid block map size")
		}
		if uint64(u32(tr[8:])) != t.n1024Blocks {
			return corruptf("inconsistent block count")
		}
		if nWords == 0 {
			if uint64(nBits) != t.n1024Blocks {
				return corruptf("inconsistent block map size")
			}
		} else {
			if uint64(t.totalCount) > uint64(nBits)*1024 {
				return corruptf("record count larger than block map")
			}
			nBytes := int((nBits + 7) / 8)
			m, err := readFull(t.fx, trailerOff+16, nBytes)
			if err != nil {
				return err
			}
			count := uint64(0)
			for i := uint32(0); i < nBits; i++ {
				if testBit(m, int64(i)) {
					count++
				}
			}
			if count != t.n1024Blocks {
				return corruptf("block map inconsistent with block count")
			}
			t.setBlockMap(m)
		}
	}
	return nil
}

func (t *tableFile) readTablxV4() error {
	hdr, err := readFull(t.fx, 0, 16)
	if err != nil {
		return err
	}
	if v := int(u32(hdr)); v != t.version {
		return corruptf(".gdbtablx version is %d whereas it should be %d", v, t.version)
	}
	t.n1024Blocks = u64(hdr[4:])
	t.tablxOffsetSize = int64(u32(hdr[12:]))
	if t.tablxOffsetSize < 4 || t.tablxOffsetSize > 6 {
		return corruptf("invalid offset size %d", t.tablxOffsetSize)
	}
	if t.n1024Blocks > uint64(t.fx.Size())/uint64(t.tablxOffsetSize*1024) {
		return corruptf("block count larger than the file")
	}
	trailerOff := 16 + t.tablxOffsetSize*1024*int64(t.n1024Blocks)
	if t.n1024Blocks != 0 {
		tr, err := readFull(t.fx, trailerOff, 12)
		if err != nil {
			return err
		}
		total := u64(tr)
		if total > math.MaxInt64 {
			return corruptf("invalid record count")
		}
		t.totalCount = int64(total)
		sz := u32(tr[8:])
		switch {
		case sz == 0:
		case sz == 22+32768+52 && total <= 32768*1024*8:
			sec, err := readFull(t.fx, trailerOff+12, int(sz))
			if err != nil {
				return err
			}
			if string(sec[:6]) == "\x01\x00\x01\x00\x00\x00" &&
				string(sec[22+32768:22+32768+12]) == "\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00" {
				t.setBlockMap(sec[22 : 22+32768])
			} else {
				t.reliableOID = false
			}
		default:
			t.reliableOID = false
		}
		if !t.reliableOID {
			// "Due to partial reverse engineering of the format, ObjectIDs
			// will not be accurate and attribute and spatial indices cannot
			// be used."
			t.totalCount = int64(1024 * t.n1024Blocks)
		}
	}
	return nil
}

func (t *tableFile) setBlockMap(m []byte) {
	t.blockMap = m
	t.blockPrefix = make([]uint32, len(m)+1)
	for i, c := range m {
		t.blockPrefix[i+1] = t.blockPrefix[i] + uint32(bits.OnesCount8(c))
	}
}

// rowOffset returns the offset in the .gdbtable of row iRow (0 based), 0
// for an absent or deleted row, and whether the guessed row is deleted.
func (t *tableFile) rowOffset(iRow int64) (uint64, bool, error) {
	if iRow < 0 || iRow >= t.totalCount {
		return 0, false, nil
	}
	if t.fx == nil {
		o := t.guessedOffsets[iRow]
		return o &^ deletedMark, o&deletedMark != 0, nil
	}
	var off int64
	if t.blockMap != nil {
		iBlock := iRow / 1024
		if iBlock/8 >= int64(len(t.blockMap)) || !testBit(t.blockMap, iBlock) {
			return 0, false, nil
		}
		before := int64(t.blockPrefix[iBlock/8]) +
			int64(bits.OnesCount8(t.blockMap[iBlock/8]&(byte(1)<<(iBlock%8)-1)))
		off = 16 + t.tablxOffsetSize*(before*1024+iRow%1024)
	} else {
		off = 16 + t.tablxOffsetSize*iRow
	}
	var b [8]byte
	if off+t.tablxOffsetSize > t.fx.Size() {
		return 0, false, corruptf("row %d: .gdbtablx truncated", iRow+1)
	}
	t.fxOnce.Do(t.loadTablx)
	if t.fxData != nil {
		copy(b[:t.tablxOffsetSize], t.fxData[off:])
		return le.Uint64(b[:]), false, nil
	}
	if _, err := t.fx.ReadAt(b[:t.tablxOffsetSize], off); err != nil {
		return 0, false, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return le.Uint64(b[:]), false, nil
}

// maxTablxInMemory is the largest .gdbtablx held in memory: five or six
// bytes a row, so some 40 million rows.
const maxTablxInMemory = 256 << 20

// loadTablx reads the .gdbtablx into memory, so that a row lookup costs no
// read. A failure leaves fxData nil and lookups read the file as before.
func (t *tableFile) loadTablx() {
	n := t.fx.Size()
	if n <= 0 || n > maxTablxInMemory {
		return
	}
	buf := make([]byte, n)
	if _, err := t.fx.ReadAt(buf, 0); err != nil {
		return
	}
	t.fxData = buf
}

// nextBlockRow skips rows in absent 1024 blocks: it returns the first row
// >= iRow that may hold a feature.
func (t *tableFile) nextBlockRow(iRow int64) int64 {
	if t.blockMap == nil || iRow%1024 != 0 {
		return iRow
	}
	nBlocks := (t.totalCount + 1023) / 1024
	iBlock := iRow / 1024
	for iBlock < nBlocks && (iBlock/8 >= int64(len(t.blockMap)) || !testBit(t.blockMap, iBlock)) {
		iBlock++
	}
	return iBlock * 1024
}

// isLikelyFeatureAtOffset is used to rebuild row locations when the
// .gdbtablx is missing.
func (t *tableFile) isLikelyFeatureAtOffset(off int64) (size uint32, deleted bool, ok bool) {
	var hb [4]byte
	if off+4 > t.fileSize {
		return 0, false, false
	}
	if _, err := t.f.ReadAt(hb[:], off); err != nil {
		return 0, false, false
	}
	n := u32(hb[:])
	limit := uint64(10 * (t.fileSize / t.validCount))
	bad := func(n uint32) bool {
		return n < uint32(t.nullableBytes) || int64(n) > t.fileSize-off ||
			n > intMax-4 || uint64(n) > limit
	}
	if bad(n) {
		if n>>31 != 0 && n != 0x80000000 {
			n = uint32(-int32(n))
			if bad(n) {
				return 0, false, false
			}
			deleted = true
		} else {
			return 0, false, false
		}
	}
	if int64(n) > t.fileSize-off-4 {
		return 0, false, false
	}
	buf := make([]byte, n)
	if _, err := t.f.ReadAt(buf, off+4); err != nil {
		return 0, false, false
	}
	acc := 0
	req := t.nullableBytes
	for _, fld := range t.fields {
		if fld.Nullable {
			isNull := testBit(buf, int64(acc))
			acc++
			if isNull {
				continue
			}
		}
		switch fld.Type {
		case FieldObjectID:
		case FieldString, FieldXML, FieldGeometry, FieldBinary:
			p := req
			l, ok := readVarUint32(buf, &p)
			if !ok || p-req > 5 {
				return 0, false, false
			}
			req = p
			if int(l) > int(n)-req {
				return 0, false, false
			}
			if fld.Type == FieldString || fld.Type == FieldXML {
				s := buf[req : req+int(l)]
				for _, c := range s {
					if c == 0 {
						return 0, false, false
					}
				}
				if !utf8.Valid(s) {
					return 0, false, false
				}
			}
			req += int(l)
		case FieldRaster:
			if fld.RasterKind == RasterManaged {
				req += 4
			} else {
				p := req
				l, ok := readVarUint32(buf, &p)
				if !ok || p-req > 5 {
					return 0, false, false
				}
				req = p
				if int(l) > int(n)-req {
					return 0, false, false
				}
				req += int(l)
			}
		default:
			req += fixedSize(fld.Type)
		}
		if req > int(n) {
			return 0, false, false
		}
	}
	return uint32(4 + req), deleted, req == int(n)
}

func fixedSize(t FieldType) int {
	switch t {
	case FieldInt16:
		return 2
	case FieldInt32, FieldFloat32:
		return 4
	case FieldFloat64, FieldDateTime, FieldDate, FieldTime, FieldInt64:
		return 8
	case FieldGUID, FieldGlobalID:
		return uuidSize
	case FieldDateTimeWithOffset:
		return 10
	}
	return 0
}

func (t *tableFile) guessFeatureLocations() bool {
	off := int64(40) + int64(t.fieldDescLength)
	if t.offsetFieldDesc != 40 {
		off = 40
		if b, err := readFull(t.f, 40, 14); err == nil {
			size := i32(b)
			ver := i32(b[4:])
			if size < 0 && size > -1024*1024 && (ver == 3 || ver == 4) &&
				isValidLayerGeomType(b[8]) && b[9] == 3 && b[10] == 0 && b[11] == 0 {
				off = 40 + int64(-size)
			}
		}
	}
	invalid := int64(0)
	for off < t.fileSize {
		size, deleted, ok := t.isLikelyFeatureAtOffset(off)
		if !ok {
			off++
			continue
		}
		if deleted {
			invalid++
			t.guessedOffsets = append(t.guessedOffsets, 0)
		} else {
			t.guessedOffsets = append(t.guessedOffsets, uint64(off))
		}
		off += int64(size)
	}
	t.totalCount = int64(len(t.guessedOffsets))
	if t.totalCount-invalid > t.validCount {
		t.validCount = t.totalCount - invalid
	}
	return t.totalCount > 0
}
