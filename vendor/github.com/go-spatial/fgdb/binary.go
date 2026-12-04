// Low level decoding helpers.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/filegdbtable.cpp and
// filegdbtable_priv.h (ReadVarUInt, SkipVarUInt, ReadVarIntAndAddNoCheck,
// ReadUTF16String, TEST_BIT).
// Original author: Even Rouault.
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf16"
)

// ErrCorrupt is wrapped by every error caused by a file that does not
// follow the format (truncated, inconsistent counts, bad lengths).
var ErrCorrupt = errors.New("fgdb: corrupt or truncated file")

// ErrUnsupported is wrapped by errors for valid files using a feature this
// package does not read (CDF compressed tables, unknown versions).
var ErrUnsupported = errors.New("fgdb: unsupported")

func corruptf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorrupt, fmt.Sprintf(format, args...))
}

var le = binary.LittleEndian

func u16(b []byte) uint16  { return le.Uint16(b) }
func u32(b []byte) uint32  { return le.Uint32(b) }
func u64(b []byte) uint64  { return le.Uint64(b) }
func i16(b []byte) int16   { return int16(le.Uint16(b)) }
func i32(b []byte) int32   { return int32(le.Uint32(b)) }
func i64(b []byte) int64   { return int64(le.Uint64(b)) }
func f32(b []byte) float32 { return math.Float32frombits(le.Uint32(b)) }
func f64(b []byte) float64 { return math.Float64frombits(le.Uint64(b)) }

func testBit(ar []byte, bit int64) bool {
	return ar[bit/8]&(1<<(bit%8)) != 0
}

// readVarUint32 decodes an unsigned varint (7 bits per byte, little endian
// groups) from b at *pos, as ReadVarUInt<GUInt32> does.
func readVarUint32(b []byte, pos *int) (uint32, bool) {
	p := *pos
	if p >= len(b) {
		return 0, false
	}
	c := uint32(b[p])
	if c&0x80 == 0 {
		*pos = p + 1
		return c, true
	}
	p++
	shift := uint(7)
	val := c & 0x7f
	for {
		if p >= len(b) {
			return 0, false
		}
		c = uint32(b[p])
		p++
		val |= (c & 0x7f) << shift
		if c&0x80 == 0 {
			*pos = p
			return val, true
		}
		shift += 7
		if shift >= 32 {
			*pos = p
			return val, false
		}
	}
}

// readVarUint64 is the 64-bit variant (bounds checked, unlike the C++
// ReadVarUInt64NoCheck which relies on trailing zero bytes).
func readVarUint64(b []byte, pos *int) (uint64, bool) {
	p := *pos
	var val uint64
	shift := uint(0)
	for {
		if p >= len(b) {
			return 0, false
		}
		c := uint64(b[p])
		p++
		val |= (c & 0x7f) << shift
		if c&0x80 == 0 {
			*pos = p
			return val, true
		}
		shift += 7
		if shift >= 64 {
			*pos = p
			return val, false
		}
	}
}

// skipVarUint skips n varints.
func skipVarUint(b []byte, pos *int, n int) bool {
	p := *pos
	for ; n > 0; n-- {
		for {
			if p >= len(b) {
				return false
			}
			c := b[p]
			p++
			if c&0x80 == 0 {
				break
			}
		}
	}
	*pos = p
	return true
}

// readVarIntAndAdd decodes a signed varint (first byte: 6 value bits, 0x40
// sign, 0x80 continuation) and adds it to *acc, as ReadVarIntAndAddNoCheck
// does. It is bounds checked.
func readVarIntAndAdd(b []byte, pos *int, acc *int64) bool {
	p := *pos
	if p >= len(b) {
		return false
	}
	c := uint64(b[p])
	val := c & 0x3f
	neg := c&0x40 != 0
	if c&0x80 == 0 {
		*pos = p + 1
		if neg {
			*acc -= int64(val)
		} else {
			*acc += int64(val)
		}
		return true
	}
	p++
	shift := uint(6)
	for {
		if p >= len(b) {
			return false
		}
		c = uint64(b[p])
		p++
		val |= (c & 0x7f) << shift
		if c&0x80 == 0 {
			*pos = p
			if neg {
				*acc -= int64(val)
			} else {
				*acc += int64(val)
			}
			return true
		}
		shift += 7
		if shift >= 64 {
			*pos = p
			*acc = int64(val)
			return true
		}
	}
}

// readUTF16 decodes n UTF-16LE code units. Like the C++ version, which goes
// through a C string, the result stops at the first NUL.
func readUTF16(b []byte, n int) string {
	if n <= 0 {
		return ""
	}
	u := make([]uint16, n)
	for i := 0; i < n; i++ {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		if u[i] == 0 {
			u = u[:i]
			break
		}
	}
	return string(utf16.Decode(u))
}

// cstring truncates s at the first NUL, matching strings handled as C
// strings in the C++ code.
func cstring(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
