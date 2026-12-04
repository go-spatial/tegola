// Attribute indexes: the .gdbindexes catalog and .atx B-trees.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/filegdbtable.cpp
// (FileGDBTable::GetIndexCount) and filegdbindex.cpp
// (FileGDBIndex::GetFieldNameFromExpression, FileGDBIndexIteratorBase::
// ReadTrailer, FileGDBIndexIterator::SetConstraint, FindPages, GetNextRow,
// and the page walking of LoadNextPage and LoadNextFeaturePage).
// Original author: Even Rouault.
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

// Index describes one entry of a table's .gdbindexes file.
type Index struct {
	// Name is the index name; its B-tree is in <table>.<Name>.atx (or
	// .spx for the spatial index).
	Name string
	// Expression is the indexed expression: a field name, or LOWER(field).
	Expression string
	// Field is the indexed field ("" when it is the OBJECTID field or a
	// field that does not exist).
	Field string
}

type indexDef struct {
	idx *Index
}

// fieldNameFromExpression strips LOWER(...) from an index expression.
func fieldNameFromExpression(e string) string {
	if len(e) > 7 && strings.EqualFold(e[:6], "LOWER(") && e[len(e)-1] == ')' {
		return e[6 : len(e)-1]
	}
	return e
}

// Indexes returns the entries of the table's .gdbindexes file. Fields
// with an attribute index are those named by an entry.
func (t *Table) Indexes() ([]*Index, error) {
	t.idxOnce.Do(func() { t.indexes, t.idxErr = t.readIndexes() })
	return t.indexes, t.idxErr
}

func (t *Table) readIndexes() ([]*Index, error) {
	if t.db == nil {
		return nil, nil
	}
	name := t.t.base + ".gdbindexes"
	t.db.mu.Lock()
	exists := t.db.src.exists(name)
	var f file
	var err error
	if exists {
		f, err = t.db.src.open(name)
	}
	t.db.mu.Unlock()
	if !exists {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if f.Size() > 1024*1024 {
		return nil, corruptf("%s too large", name)
	}
	b, err := readFull(f, 0, int(f.Size()))
	if err != nil {
		return nil, err
	}
	if len(b) < 4 {
		return nil, corruptf("%s truncated", name)
	}
	n := u32(b)
	p := 4
	if n == 0x03859813 {
		// ArcGIS 9 layout, only known for the block_key index of raster
		// tables.
		if i := t.FieldIndex("block_key"); i >= 0 {
			t.db.mu.Lock()
			ok := t.db.src.exists(t.t.base + ".blk_key_index.atx")
			t.db.mu.Unlock()
			if ok {
				ix := &Index{Name: "blk_key_index", Expression: "block_key", Field: t.Fields[i].Name}
				t.Fields[i].index = &indexDef{ix}
				return []*Index{ix}, nil
			}
		}
		return nil, nil
	}
	if uint64(n) >= uint64(len(t.Fields)+1)*10 {
		return nil, corruptf("%s: %d indexes for %d fields", name, n, len(t.Fields))
	}
	var out []*Index
	for i := uint32(0); i < n; i++ {
		if len(b)-p < 4 {
			return nil, corruptf("%s truncated", name)
		}
		nc := int(u32(b[p:]))
		p += 4
		if nc > 1024 || len(b)-p < 2*nc {
			return nil, corruptf("%s: bad index name length", name)
		}
		idxName := readUTF16(b[p:], nc)
		p += 2 * nc
		if len(b)-p < 12 {
			return nil, corruptf("%s truncated", name)
		}
		magic2 := u32(b[p+2:])
		magic3 := u16(b[p+6:])
		if !(magic2 == 2 && magic3 == 0 || magic2 == 4 && magic3 == 0 || magic2 == 16 && magic3 == 65535) {
			// A strange (deleted?) descriptor: skip it.
			p += 2
			nc := int(magic2)
			p += 4
			if nc > 1024 || len(b)-p < 2*nc {
				return nil, corruptf("%s: bad descriptor", name)
			}
			p += 2 * nc
			if len(b)-p < 2 {
				return nil, corruptf("%s truncated", name)
			}
			p += 2
			continue
		}
		p += 12
		if len(b)-p < 4 {
			return nil, corruptf("%s truncated", name)
		}
		nc = int(u32(b[p:]))
		p += 4
		if nc > 1024 || len(b)-p < 2*nc {
			return nil, corruptf("%s: bad expression length", name)
		}
		expr := readUTF16(b[p:], nc)
		p += 2 * nc
		if len(b)-p < 2 {
			return nil, corruptf("%s truncated", name)
		}
		p += 2
		ix := &Index{Name: idxName, Expression: expr}
		if t.OIDField < 0 || expr != t.Fields[t.OIDField].Name {
			if fi := t.FieldIndex(fieldNameFromExpression(expr)); fi >= 0 && t.Fields[fi].index == nil {
				ix.Field = t.Fields[fi].Name
				t.Fields[fi].index = &indexDef{ix}
			}
		}
		out = append(out, ix)
	}
	return out, nil
}

// fieldIndex returns the index of a field, reading .gdbindexes first.
func (t *Table) fieldIndexDef(fi int) *Index {
	if _, err := t.Indexes(); err != nil {
		return nil
	}
	if d := t.Fields[fi].index; d != nil {
		return d.idx
	}
	return nil
}

type atxEntry struct {
	bt  *btree
	err error
}

// openAtx opens and validates the B-tree of an attribute index once.
func (t *Table) openAtx(ix *Index) (*btree, error) {
	t.atxMu.Lock()
	defer t.atxMu.Unlock()
	if e, ok := t.atx[ix.Name]; ok {
		return e.bt, e.err
	}
	bt, err := func() (*btree, error) {
		t.db.mu.Lock()
		af, err := t.db.src.open(t.t.base + "." + ix.Name + ".atx")
		t.db.mu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNoIndex, err)
		}
		bt, err := openBtree(af, t.t.isV9 && ix.Name == "blk_key_index")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNoIndex, err)
		}
		if bt.valueCount > uint64(t.t.validCount) {
			return nil, fmt.Errorf("%w: index %s is out of date", ErrNoIndex, ix.Name)
		}
		// GDAL makes this check for spatial indexes only; a fixture of
		// its test suite has an attribute index with the same defect,
		// which would otherwise return 2 rows out of 211.
		if err := bt.checkDepth1(t.t.totalCount); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNoIndex, err)
		}
		bt.checkDepth2 = true
		return bt, nil
	}()
	if t.atx == nil {
		t.atx = map[string]atxEntry{}
	}
	t.atx[ix.Name] = atxEntry{bt, err}
	return bt, err
}

// checkDepth1 detects files advertising depth 1 whose single page in fact
// references other pages (FileGDBSpatialIndexIteratorImpl::Init).
func (bt *btree) checkDepth1(totalCount int64) error {
	if bt.depth != 1 || bt.valueCount == 0 {
		return nil
	}
	pg, err := bt.page(1)
	if err != nil {
		return err
	}
	n := int(u32(pg[bt.oidSize:]))
	if n < 2 || n > bt.maxPerPage || int64(n) >= totalCount/10 || bt.pageCount <= uint32(n) {
		return nil
	}
	for i := 0; i < n; i++ {
		id := u32(pg[8+4*i:])
		if id < 2 || id > bt.pageCount {
			return nil
		}
	}
	return corruptf("index depth 1 is suspicious (it should rather be 2)")
}

// btree is an opened .atx or .spx file.
type btree struct {
	f              file
	version        int
	pageSize       int
	pageCount      uint32
	valueSize      int
	oidSize        int
	nonLeafHdr     int
	leafHdr        int
	maxPerPage     int
	offsetFirstVal int
	depth          int
	valueCount     uint64

	// checkDepth2 enables the attribute index check that a depth 2 tree
	// cannot hold more values than its root references.
	checkDepth2 bool
	cache       map[uint64][]byte // per query page cache, or nil
}

const maxIndexDepth = 3

// openBtree reads the trailer of an index file (ReadTrailer).
func openBtree(f file, v9BlockKey bool) (*btree, error) {
	size := f.Size()
	const v1Trailer, v2Trailer = 22, 30
	if size < v1Trailer {
		return nil, corruptf("index file too small")
	}
	b, err := readFull(f, size-4, 4)
	if err != nil {
		return nil, err
	}
	bt := &btree{f: f, version: int(u32(b))}
	switch bt.version {
	case 1:
		bt.pageSize = 4096
		tr, err := readFull(f, size-v1Trailer, v1Trailer)
		if err != nil {
			return nil, err
		}
		bt.pageCount = uint32((size - v1Trailer) / int64(bt.pageSize))
		bt.valueSize = int(tr[0])
		bt.oidSize = 4
		bt.nonLeafHdr, bt.leafHdr = 8, 12
		bt.maxPerPage = (bt.pageSize - bt.leafHdr) / (bt.oidSize + bt.valueSize)
		bt.offsetFirstVal = bt.leafHdr + bt.maxPerPage*bt.oidSize
		if u32(tr[2:]) != 1 {
			return nil, corruptf("index magic")
		}
		bt.depth = int(u32(tr[6:]))
		if bt.depth < 1 || bt.depth > maxIndexDepth+1 {
			return nil, corruptf("index depth %d", bt.depth)
		}
		vc := u32(tr[10:])
		if vc>>31 != 0 {
			return nil, corruptf("negative index value count")
		}
		bt.valueCount = uint64(vc)
		if bt.valueCount == 0 && bt.depth == 1 {
			c, err := readFull(f, 4, 4)
			if err != nil {
				return nil, err
			}
			bt.valueCount = uint64(u32(c))
		} else if bt.valueCount < uint64(bt.maxPerPage) && bt.depth > 1 {
			if bt.valueCount > 0 && v9BlockKey {
				return bt, nil
			}
			return nil, corruptf("index value count %d below page capacity with depth %d", bt.valueCount, bt.depth)
		}
	case 2:
		bt.pageSize = 65536
		tr, err := readFull(f, size-v2Trailer, v2Trailer)
		if err != nil {
			return nil, err
		}
		bt.pageCount = uint32((size - v2Trailer) / int64(bt.pageSize))
		bt.valueSize = int(tr[0])
		bt.oidSize = 8
		bt.nonLeafHdr, bt.leafHdr = 12, 20
		bt.maxPerPage = (bt.pageSize - bt.leafHdr) / (bt.oidSize + bt.valueSize)
		bt.offsetFirstVal = bt.leafHdr + bt.maxPerPage*bt.oidSize
		if u32(tr[2:]) != 1 {
			return nil, corruptf("index magic")
		}
		bt.depth = int(u32(tr[6:]))
		if bt.depth < 1 || bt.depth > maxIndexDepth+1 {
			return nil, corruptf("index depth %d", bt.depth)
		}
		bt.valueCount = u64(tr[10:])
	default:
		return nil, corruptf("index version %d", bt.version)
	}
	if bt.valueSize == 0 {
		return nil, corruptf("index value size 0")
	}
	return bt, nil
}

func (bt *btree) page(n uint64) ([]byte, error) {
	if n < 1 || n > uint64(bt.pageCount) {
		return nil, corruptf("index page %d out of range", n)
	}
	if pg, ok := bt.cache[n]; ok {
		return pg, nil
	}
	pg, err := readFull(bt.f, int64(n-1)*int64(bt.pageSize), bt.pageSize)
	if err == nil && bt.cache != nil && len(bt.cache) < maxCachedPages {
		bt.cache[n] = pg
	}
	return pg, err
}

// maxCachedPages bounds the page cache of one query.
const maxCachedPages = 512

func (bt *btree) childPtr(pg []byte, i int) uint64 {
	off := bt.nonLeafHdr + i*bt.oidSize
	if off+bt.oidSize > len(pg) {
		return 0
	}
	if bt.version == 1 {
		return uint64(u32(pg[off:]))
	}
	return u64(pg[off:])
}

func (bt *btree) leafOID(pg []byte, i int) uint64 {
	off := bt.leafHdr + i*bt.oidSize
	if bt.version == 1 {
		return uint64(u32(pg[off:]))
	}
	return u64(pg[off:])
}

func (bt *btree) value(pg []byte, i int) []byte {
	off := bt.offsetFirstVal + i*bt.valueSize
	return pg[off : off+bt.valueSize]
}

// walk visits the leaf pages of the B-tree in ascending order, following
// the C++ page walk: at each non leaf level, find returns the inclusive
// range of child pointers to follow (0..nSub), and leaf returns false to
// stop. Consecutive references to the same page are followed once.
func (bt *btree) walk(find func(level int, pg []byte, nSub int) (first, last int), leaf func(pg []byte, n int) (bool, error)) error {
	if bt.valueCount == 0 {
		return nil
	}
	var last [maxIndexDepth + 1]uint64
	var rec func(level int, pageNo uint64) (bool, error)
	rec = func(level int, pageNo uint64) (bool, error) {
		pg, err := bt.page(pageNo)
		if err != nil {
			return false, err
		}
		n := int(u32(pg[bt.oidSize:]))
		if level == bt.depth-1 {
			if n > bt.maxPerPage {
				return false, corruptf("index leaf page with %d entries", n)
			}
			if n == 0 {
				return true, nil
			}
			return leaf(pg, n)
		}
		if n == 0 || n > bt.maxPerPage {
			return false, corruptf("index page with %d sub pages", n)
		}
		if bt.checkDepth2 && bt.depth == 2 && bt.valueCount > uint64(bt.maxPerPage)*uint64(n+1) {
			return false, corruptf("index value count inconsistent with page count")
		}
		first, lastIdx := find(level, pg, n)
		for i := first; i <= lastIdx && i <= n; i++ {
			child := bt.childPtr(pg, i)
			if child == last[level] {
				continue
			}
			last[level] = child
			if child < 2 {
				return false, corruptf("index child page %d", child)
			}
			cont, err := rec(level+1, child)
			if err != nil || !cont {
				return cont, err
			}
		}
		return true, nil
	}
	_, err := rec(0, 1)
	return err
}

// Op is a comparison operator for index lookups.
type Op int

// Comparison operators.
const (
	OpEQ Op = iota
	OpLT
	OpLE
	OpGT
	OpGE
	OpNotNull
	// OpILike is a case insensitive (ASCII) equality, which an index on
	// LOWER(field) can answer.
	OpILike
)

func (o Op) String() string {
	return [...]string{"=", "<", "<=", ">", ">=", "IS NOT NULL", "ILIKE"}[o]
}

// ErrNoIndex is returned by IndexLookup when no usable attribute index
// can answer the query.
var ErrNoIndex = errors.New("fgdb: no usable attribute index")

// lookupKey is the search value converted to the index representation.
type lookupKey struct {
	typ   FieldType
	i     int64
	f     float64
	str   []uint16 // padded with spaces to the index width
	uuid  []byte
	never bool // the comparison is known to be false
}

func timeToDouble(v time.Time) float64 {
	u := v.UTC()
	secs := float64(u.Unix()) + float64(u.Nanosecond())/1e9
	return secs/86400.0 + 25569.0
}

func timeOfDayToDouble(v time.Time) float64 {
	return (float64(v.Hour()*3600+v.Minute()*60+v.Second()) + float64(v.Nanosecond())/1e9) / 86400.0
}

func toInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int8:
		return int64(x), true
	case int16:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case uint8:
		return int64(x), true
	case uint16:
		return int64(x), true
	case uint32:
		return int64(x), true
	case uint64:
		if x > math.MaxInt64 {
			return 0, false
		}
		return int64(x), true
	}
	return 0, false
}

func toFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float32:
		return float64(x), true
	case float64:
		return x, true
	}
	if i, ok := toInt64(v); ok {
		return float64(i), true
	}
	return 0, false
}

func compareNum[T int64 | float64](a, b T) int {
	if a < b {
		return -1
	}
	if a == b {
		return 0
	}
	return 1
}

// compare compares the key with a stored index value, as COMPARE(key,
// value) in the C++.
func (k *lookupKey) compare(v []byte, ci bool) int {
	switch k.typ {
	case FieldInt16:
		return compareNum(k.i, int64(i16(v)))
	case FieldInt32:
		return compareNum(k.i, int64(i32(v)))
	case FieldInt64:
		return compareNum(k.i, i64(v))
	case FieldFloat32:
		return compareNum(k.f, float64(f32(v)))
	case FieldFloat64:
		return compareNum(k.f, f64(v))
	case FieldDateTime, FieldDate, FieldTime, FieldDateTimeWithOffset:
		d := f64(v)
		if k.f+1e-10 < d {
			return -1
		}
		if k.f-1e-10 > d {
			return 1
		}
		return 0
	case FieldString:
		for i, a := range k.str {
			b := u16(v[2*i:])
			if ci {
				// GDAL folds to upper case here, but a LOWER() index is
				// sorted on lower case values, and '_' (and the other
				// characters between 'Z' and 'a') then sort differently:
				// folding to upper case misses rows. Fold to lower case.
				if a >= 'A' && a <= 'Z' {
					a += 'a' - 'A'
				}
				if b >= 'A' && b <= 'Z' {
					b += 'a' - 'A'
				}
			}
			if a != b {
				if a < b {
					return -1
				}
				return 1
			}
		}
		return 0
	case FieldGUID, FieldGlobalID:
		for i := range k.uuid {
			if k.uuid[i] != v[i] {
				if k.uuid[i] < v[i] {
					return -1
				}
				return 1
			}
		}
		return 0
	}
	return 0
}

// IndexLookup returns, in FID order, the FIDs the attribute index of the
// field gives for "field op value", without reading the table. String
// indexes pad values with spaces and may truncate them, so for strings
// the result can include rows that do not match exactly; Find filters
// them. It returns an error wrapping ErrNoIndex when the field has no
// index, the index cannot answer this comparison (strings: only OpEQ and
// OpGE, and only OpILike and OpNotNull on a LOWER() index), the value type
// does not suit the field, or the index is stale.
func (t *Table) IndexLookup(field string, op Op, value any) ([]int64, error) {
	fi := t.FieldIndex(field)
	if fi < 0 {
		return nil, fmt.Errorf("fgdb: no field %q", field)
	}
	return t.indexLookup(fi, op, value, true)
}

func (t *Table) indexLookup(fi int, op Op, value any, strictStrings bool) ([]int64, error) {
	if !t.t.reliableOID {
		return nil, fmt.Errorf("%w: FIDs of this table are not reliable", ErrNoIndex)
	}
	f := t.Fields[fi]
	ix := t.fieldIndexDef(fi)
	if ix == nil {
		return nil, fmt.Errorf("%w: field %s has no index", ErrNoIndex, f.Name)
	}
	switch f.Type {
	case FieldInt16, FieldInt32, FieldFloat32, FieldFloat64, FieldString, FieldDateTime,
		FieldGUID, FieldGlobalID, FieldInt64, FieldDate, FieldTime, FieldDateTimeWithOffset:
	default:
		return nil, fmt.Errorf("%w: %v fields", ErrNoIndex, f.Type)
	}
	lower := len(ix.Expression) >= 6 && strings.EqualFold(ix.Expression[:6], "LOWER(")
	if f.Type == FieldString {
		switch {
		case lower && op == OpEQ:
			op = OpILike
		case lower && (op == OpILike || op == OpNotNull):
		case lower:
			return nil, fmt.Errorf("%w: a LOWER() index answers only ILIKE", ErrNoIndex)
		case op == OpILike:
			return nil, fmt.Errorf("%w: ILIKE needs a LOWER() index", ErrNoIndex)
		case strictStrings && op != OpEQ && op != OpGE && op != OpNotNull:
			return nil, fmt.Errorf("%w: string indexes are padded and truncated; only = and >= can use them", ErrNoIndex)
		}
	} else if op == OpILike {
		return nil, fmt.Errorf("%w: ILIKE on a %v field", ErrNoIndex, f.Type)
	}

	base, err := t.openAtx(ix)
	if err != nil {
		return nil, err
	}
	bt := base.withCache(map[uint64][]byte{})
	key := &lookupKey{typ: f.Type}
	bad := func() ([]int64, error) {
		return nil, fmt.Errorf("%w: a %T value cannot be compared with field %s (%v)", ErrNoIndex, value, f.Name, f.Type)
	}
	switch f.Type {
	case FieldInt16, FieldInt32, FieldInt64:
		need := map[FieldType]int{FieldInt16: 2, FieldInt32: 4, FieldInt64: 8}[f.Type]
		if bt.valueSize != need {
			return nil, fmt.Errorf("%w: index value size", ErrNoIndex)
		}
		if op != OpNotNull {
			i, ok := toInt64(value)
			if !ok {
				return bad()
			}
			key.i = i
		}
	case FieldFloat32, FieldFloat64:
		need := 4
		if f.Type == FieldFloat64 {
			need = 8
		}
		if bt.valueSize != need {
			return nil, fmt.Errorf("%w: index value size", ErrNoIndex)
		}
		if op != OpNotNull {
			x, ok := toFloat64(value)
			if !ok {
				return bad()
			}
			key.f = x
		}
	case FieldString:
		if bt.valueSize%2 != 0 || bt.valueSize > 2*80 {
			return nil, fmt.Errorf("%w: index value size", ErrNoIndex)
		}
		n := bt.valueSize / 2
		if op != OpNotNull {
			s, ok := value.(string)
			if !ok {
				return bad()
			}
			if op == OpILike {
				for i := 0; i < len(s); i++ {
					if s[i] >= 0x80 || s[i] == '%' || s[i] == '_' {
						return nil, fmt.Errorf("%w: ILIKE pattern must be ASCII without wildcards", ErrNoIndex)
					}
				}
			}
			u := utf16.Encode([]rune(s))
			if len(u) > n {
				u = u[:n] // as the OGR layer does: truncate to the index width
			}
			key.str = make([]uint16, n)
			copy(key.str, u)
			for i := len(u); i < n; i++ {
				key.str[i] = ' '
			}
		}
	case FieldDateTime, FieldDate, FieldDateTimeWithOffset, FieldTime:
		if bt.valueSize != 8 {
			return nil, fmt.Errorf("%w: index value size", ErrNoIndex)
		}
		if op != OpNotNull {
			switch x := value.(type) {
			case time.Time:
				if f.Type == FieldTime {
					key.f = timeOfDayToDouble(x)
				} else {
					key.f = timeToDouble(x)
				}
			default:
				d, ok := toFloat64(value)
				if !ok {
					return bad()
				}
				key.f = d
			}
		}
	case FieldGUID, FieldGlobalID:
		if bt.valueSize != 38 {
			return nil, fmt.Errorf("%w: index value size", ErrNoIndex)
		}
		if op != OpNotNull {
			s, ok := value.(string)
			if !ok {
				return bad()
			}
			key.uuid = make([]byte, 38)
			copy(key.uuid, s)
			if op == OpEQ && len(s) != 38 {
				key.never = true
			}
		}
	}
	if key.never {
		return nil, nil
	}

	ci := op == OpILike
	find := func(level int, pg []byte, nSub int) (int, int) {
		if op == OpNotNull {
			return 0, nSub
		}
		first, last := -1, -1
		for i := 0; i < nSub; i++ {
			c := key.compare(bt.value(pg, i), ci)
			stop := false
			switch op {
			case OpLT, OpLE:
				// Mirrors FGSO_LT/FGSO_LE as built by the OGR layer.
				if first < 0 {
					first, last = i, i
				} else {
					last = i
					if c < 0 {
						stop = true
					}
				}
			case OpEQ, OpILike:
				if first < 0 {
					if c <= 0 {
						first, last = i, i
					}
				} else if c == 0 {
					last = i
				} else {
					stop = true
				}
			case OpGE:
				if first < 0 && c <= 0 {
					first, last = i, nSub
					stop = true
				}
			case OpGT:
				if first < 0 && c < 0 {
					first, last = i, nSub
					stop = true
				}
			}
			if stop {
				break
			}
		}
		if first < 0 {
			return nSub, nSub
		}
		if last < nSub {
			last++
		}
		return first, last
	}
	var fids []int64
	total := uint64(t.t.totalCount)
	leaf := func(pg []byte, n int) (bool, error) {
		for i := 0; i < n; i++ {
			match := true
			if op != OpNotNull {
				c := key.compare(bt.value(pg, i), ci)
				switch op {
				case OpLT:
					if c <= 0 {
						return false, nil
					}
				case OpLE:
					if c < 0 {
						return false, nil
					}
				case OpEQ, OpILike:
					if c < 0 {
						return false, nil
					}
					match = c == 0
				case OpGE:
					match = c <= 0
				case OpGT:
					match = c < 0
				}
			}
			if match {
				oid := bt.leafOID(pg, i)
				if oid < 1 || oid > total {
					return false, corruptf("index references FID %d beyond %d", oid, total)
				}
				fids = append(fids, int64(oid))
			}
		}
		return true, nil
	}
	// key.compare is COMPARE(value, stored key) of the C++, so the C++
	// FGSO_LT is "field < value", as op is here.
	if err := bt.walk(find, leaf); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoIndex, err)
	}
	slices.Sort(fids)
	return slices.Compact(fids), nil
}

// Find iterates, in FID order, over the rows where "field op value"
// holds, NULLs never matching (except that OpNotNull matches every non
// NULL value). It uses the attribute index of the field when one can
// answer the query and scans the table otherwise; either way every row
// returned is checked against its stored value. String comparisons are
// case sensitive by UTF-16 code unit except OpILike (ASCII case
// insensitive). Dates compare as instants with a 1e-10 day tolerance, as
// the index does.
func (t *Table) Find(field string, op Op, value any) iter.Seq2[*Row, error] {
	return func(yield func(*Row, error) bool) {
		fi := t.FieldIndex(field)
		if fi < 0 {
			yield(nil, fmt.Errorf("fgdb: no field %q", field))
			return
		}
		f := t.Fields[fi]
		match := func(v any) bool { return matchValue(f, op, v, value) }
		fids, err := t.findCandidates(fi, op, value)
		if err != nil {
			for row, err := range t.Rows() {
				if err != nil {
					yield(nil, err)
					return
				}
				if match(row.Values[fi]) && !yield(row, nil) {
					return
				}
			}
			return
		}
		for _, fid := range fids {
			row, err := t.Row(fid)
			if errors.Is(err, ErrNoRow) {
				continue
			}
			if err != nil {
				yield(nil, err)
				return
			}
			if match(row.Values[fi]) && !yield(row, nil) {
				return
			}
		}
	}
}

// findCandidates returns index candidates for Find. Row values of date and
// time columns are rounded (to the second, or the microsecond for high
// precision columns) while the index holds the stored doubles, so for
// them the index range is widened by the rounding step and Find's check
// of the decoded value makes the result exact.
func (t *Table) findCandidates(fi int, op Op, value any) ([]int64, error) {
	f := t.Fields[fi]
	var step float64 // in days
	switch f.Type {
	case FieldDateTime, FieldDateTimeWithOffset, FieldTime:
		step = 1.0 / 86400
	case FieldDate:
		step = 1
	default:
		return t.indexLookup(fi, op, value, true)
	}
	if op == OpNotNull {
		return t.indexLookup(fi, op, value, true)
	}
	var d float64
	switch x := value.(type) {
	case time.Time:
		if f.Type == FieldTime {
			d = timeOfDayToDouble(x)
		} else {
			d = timeToDouble(x)
		}
	default:
		var ok bool
		if d, ok = toFloat64(value); !ok {
			return nil, ErrNoIndex
		}
	}
	switch op {
	case OpLT, OpLE:
		return t.indexLookup(fi, OpLE, d+step, true)
	case OpGT, OpGE:
		return t.indexLookup(fi, OpGE, d-step, true)
	}
	lo, err := t.indexLookup(fi, OpGE, d-step, true)
	if err != nil {
		return nil, err
	}
	hi, err := t.indexLookup(fi, OpLE, d+step, true)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, v := range lo {
		if _, ok := slices.BinarySearch(hi, v); ok {
			out = append(out, v)
		}
	}
	return out, nil
}

func utf16Compare(a, b string, ci bool) int {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		x, y := ua[i], ub[i]
		if ci {
			if x >= 'a' && x <= 'z' {
				x -= 'a' - 'A'
			}
			if y >= 'a' && y <= 'z' {
				y -= 'a' - 'A'
			}
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return compareNum(int64(len(ua)), int64(len(ub)))
}

// matchValue evaluates "v op want" for a row value.
func matchValue(f *Field, op Op, v, want any) bool {
	if v == nil {
		return false
	}
	if op == OpNotNull {
		return true
	}
	c := 0
	switch x := v.(type) {
	case int16, int32, int64:
		a, _ := toInt64(x)
		if b, ok := toInt64(want); ok {
			c = compareNum(a, b)
		} else if b, ok := toFloat64(want); ok {
			c = compareNum(float64(a), b)
		} else {
			return false
		}
	case float32, float64:
		a, _ := toFloat64(x)
		b, ok := toFloat64(want)
		if !ok {
			return false
		}
		c = compareNum(a, b)
	case string:
		b, ok := want.(string)
		if !ok {
			return false
		}
		c = utf16Compare(x, b, op == OpILike)
	case time.Time:
		var a, b float64
		if f.Type == FieldTime {
			a = timeOfDayToDouble(x)
		} else {
			a = timeToDouble(x)
		}
		switch w := want.(type) {
		case time.Time:
			if f.Type == FieldTime {
				b = timeOfDayToDouble(w)
			} else {
				b = timeToDouble(w)
			}
		default:
			var ok bool
			if b, ok = toFloat64(want); !ok {
				return false
			}
		}
		switch {
		case a+1e-10 < b:
			c = -1
		case a-1e-10 > b:
			c = 1
		}
	default:
		return false
	}
	switch op {
	case OpEQ, OpILike:
		return c == 0
	case OpLT:
		return c < 0
	case OpLE:
		return c <= 0
	case OpGT:
		return c > 0
	case OpGE:
		return c >= 0
	}
	return false
}
