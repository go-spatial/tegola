// Package pmtiles reads and writes PMTiles version 3 archives: a whole tile
// pyramid in one file, laid out so that a tile is found with at most a few
// byte range reads. Nothing has to run behind the file: it can sit on a disk
// or in an object store.
//
// The format: https://github.com/protomaps/PMTiles/blob/main/spec/v3/spec.md
//
// A file is a 127 byte header, a root directory (within the first 16 KiB), a
// JSON metadata block, leaf directories, and the tile data. Tiles are numbered
// along a Hilbert curve, zoom after zoom, and a directory maps runs of those
// numbers to a place in the tile data. Tiles with the same bytes are stored
// once.
//
// The package uses the standard library only. Directories and metadata are
// read uncompressed or gzip compressed, and written gzip compressed; tiles are
// stored as they are given.
package pmtiles

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	// HeaderLen is the length of the header.
	HeaderLen = 127
	// rootMax is how far into the file the root directory may reach: a
	// reader's first request is for this much.
	rootMax = 16384
	// MaxZoom is the last zoom whose tile ids fit in 64 bits.
	MaxZoom = 31
)

// Compression is how directories and metadata, or tiles, are compressed.
type Compression uint8

const (
	CompressionUnknown Compression = iota
	CompressionNone
	CompressionGzip
	CompressionBrotli
	CompressionZstd
)

func (c Compression) String() string {
	switch c {
	case CompressionNone:
		return "none"
	case CompressionGzip:
		return "gzip"
	case CompressionBrotli:
		return "brotli"
	case CompressionZstd:
		return "zstd"
	}
	return "unknown"
}

// TileType is what the tiles are.
type TileType uint8

const (
	TileUnknown TileType = iota
	TileMVT
	TilePNG
	TileJPEG
	TileWebP
	TileAVIF
)

// ContentType is the media type of a tile of this type, "" when unknown.
func (t TileType) ContentType() string {
	switch t {
	case TileMVT:
		return "application/vnd.mapbox-vector-tile"
	case TilePNG:
		return "image/png"
	case TileJPEG:
		return "image/jpeg"
	case TileWebP:
		return "image/webp"
	case TileAVIF:
		return "image/avif"
	}
	return ""
}

// Header is the fixed part at the start of an archive.
type Header struct {
	RootOffset, RootLength         uint64
	MetadataOffset, MetadataLength uint64
	LeafOffset, LeafLength         uint64
	TileDataOffset, TileDataLength uint64
	// AddressedTiles is how many tiles the archive answers for, TileEntries
	// how many directory entries point at tiles, TileContents how many
	// different tiles are stored. Zero means not known.
	AddressedTiles, TileEntries, TileContents uint64
	// Clustered: the tile data is in tile id order.
	Clustered           bool
	InternalCompression Compression
	TileCompression     Compression
	TileType            TileType
	MinZoom, MaxZoom    uint8
	// Bounds in degrees: west, south, east, north.
	Bounds [4]float64
	// Center is where a viewer may start: zoom, longitude, latitude.
	CenterZoom           uint8
	CenterLon, CenterLat float64
}

var magic = []byte("PMTiles")

// ErrNotPMTiles is returned for a file that does not start as an archive does.
var ErrNotPMTiles = errors.New("pmtiles: not a PMTiles archive")

func e7(deg float64) uint32 { return uint32(int32(math.Round(deg * 1e7))) }

func deg(e7 uint32) float64 { return float64(int32(e7)) / 1e7 }

// encode returns the header's 127 bytes.
func (h Header) encode() []byte {
	b := make([]byte, HeaderLen)
	copy(b, magic)
	b[7] = 3
	le := binary.LittleEndian
	for i, v := range []uint64{
		h.RootOffset, h.RootLength, h.MetadataOffset, h.MetadataLength,
		h.LeafOffset, h.LeafLength, h.TileDataOffset, h.TileDataLength,
		h.AddressedTiles, h.TileEntries, h.TileContents,
	} {
		le.PutUint64(b[8+8*i:], v)
	}
	if h.Clustered {
		b[96] = 1
	}
	b[97] = byte(h.InternalCompression)
	b[98] = byte(h.TileCompression)
	b[99] = byte(h.TileType)
	b[100] = h.MinZoom
	b[101] = h.MaxZoom
	for i, v := range h.Bounds {
		le.PutUint32(b[102+4*i:], e7(v))
	}
	b[118] = h.CenterZoom
	le.PutUint32(b[119:], e7(h.CenterLon))
	le.PutUint32(b[123:], e7(h.CenterLat))
	return b
}

// decodeHeader reads a header from the first bytes of an archive.
func decodeHeader(b []byte) (Header, error) {
	var h Header
	if len(b) < HeaderLen || !bytes.Equal(b[:7], magic) {
		return h, ErrNotPMTiles
	}
	if b[7] != 3 {
		return h, fmt.Errorf("pmtiles: version %d archives are not read (only version 3)", b[7])
	}
	le := binary.LittleEndian
	for i, p := range []*uint64{
		&h.RootOffset, &h.RootLength, &h.MetadataOffset, &h.MetadataLength,
		&h.LeafOffset, &h.LeafLength, &h.TileDataOffset, &h.TileDataLength,
		&h.AddressedTiles, &h.TileEntries, &h.TileContents,
	} {
		*p = le.Uint64(b[8+8*i:])
	}
	h.Clustered = b[96] == 1
	h.InternalCompression = Compression(b[97])
	h.TileCompression = Compression(b[98])
	h.TileType = TileType(b[99])
	h.MinZoom, h.MaxZoom = b[100], b[101]
	for i := range h.Bounds {
		h.Bounds[i] = deg(le.Uint32(b[102+4*i:]))
	}
	h.CenterZoom = b[118]
	h.CenterLon, h.CenterLat = deg(le.Uint32(b[119:])), deg(le.Uint32(b[123:]))
	return h, nil
}

// ZXYToID is the number of a tile: tiles are counted zoom after zoom, and
// within a zoom along a Hilbert curve, so that tiles near one another on the
// map are near one another in the file. x and y are as in a z/x/y tile
// address (y grows southward).
func ZXYToID(z uint8, x, y uint32) uint64 {
	if z == 0 {
		return 0
	}
	// tiles in the zooms before z: (4^z - 1) / 3
	base := (uint64(1)<<(2*uint64(z)) - 1) / 3
	n := uint64(1) << z
	tx, ty := uint64(x), uint64(y)
	var d uint64
	for s := n / 2; s > 0; s /= 2 {
		var rx, ry uint64
		if tx&s > 0 {
			rx = 1
		}
		if ty&s > 0 {
			ry = 1
		}
		d += s * s * ((3 * rx) ^ ry)
		tx, ty = rotate(n, tx, ty, rx, ry)
	}
	return base + d
}

// IDToZXY is the tile address of a tile number.
func IDToZXY(id uint64) (z uint8, x, y uint32) {
	var base uint64
	for z = 0; z < MaxZoom; z++ {
		count := uint64(1) << (2 * uint64(z))
		if id < base+count {
			break
		}
		base += count
	}
	n := uint64(1) << z
	t := id - base
	var tx, ty uint64
	for s := uint64(1); s < n; s *= 2 {
		rx := 1 & (t / 2)
		ry := 1 & (t ^ rx)
		tx, ty = rotate(s, tx, ty, rx, ry)
		tx += s * rx
		ty += s * ry
		t /= 4
	}
	return z, uint32(tx), uint32(ty)
}

// rotate turns and flips a quadrant of the Hilbert curve.
func rotate(n, x, y, rx, ry uint64) (uint64, uint64) {
	if ry == 0 {
		if rx == 1 {
			x = n - 1 - x
			y = n - 1 - y
		}
		x, y = y, x
	}
	return x, y
}

// Entry is one directory entry: RunLength tiles from TileID on are the Length
// bytes at Offset in the tile data. With a RunLength of zero it points at a
// leaf directory instead (Offset within the leaf directories), which holds
// the tiles from TileID up to the next entry's.
type Entry struct {
	TileID    uint64
	Offset    uint64
	Length    uint32
	RunLength uint32
}

// encodeDirectory serializes entries, which are in TileID order: the count,
// then column after column (id differences, run lengths, lengths, offsets),
// all as varints. An offset that follows on from the entry before is written
// as 0, any other as the offset plus one.
func encodeDirectory(entries []Entry) []byte {
	b := make([]byte, 0, 16+len(entries)*6)
	b = binary.AppendUvarint(b, uint64(len(entries)))
	var last uint64
	for _, e := range entries {
		b = binary.AppendUvarint(b, e.TileID-last)
		last = e.TileID
	}
	for _, e := range entries {
		b = binary.AppendUvarint(b, uint64(e.RunLength))
	}
	for _, e := range entries {
		b = binary.AppendUvarint(b, uint64(e.Length))
	}
	for i, e := range entries {
		if i > 0 && e.Offset == entries[i-1].Offset+uint64(entries[i-1].Length) {
			b = binary.AppendUvarint(b, 0)
		} else {
			b = binary.AppendUvarint(b, e.Offset+1)
		}
	}
	return b
}

var errDirectory = errors.New("pmtiles: a directory is cut short or malformed")

// decodeDirectory is the reverse of encodeDirectory.
func decodeDirectory(b []byte) ([]Entry, error) {
	next := func() (uint64, error) {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			return 0, errDirectory
		}
		b = b[n:]
		return v, nil
	}
	count, err := next()
	if err != nil {
		return nil, err
	}
	// every entry takes four bytes at least, one varint in each column
	if count > uint64(len(b))/4 {
		return nil, errDirectory
	}
	entries := make([]Entry, count)
	var last uint64
	for i := range entries {
		v, err := next()
		if err != nil {
			return nil, err
		}
		last += v
		entries[i].TileID = last
	}
	for i := range entries {
		v, err := next()
		if err != nil {
			return nil, err
		}
		entries[i].RunLength = uint32(v)
	}
	for i := range entries {
		v, err := next()
		if err != nil {
			return nil, err
		}
		entries[i].Length = uint32(v)
	}
	for i := range entries {
		v, err := next()
		if err != nil {
			return nil, err
		}
		switch {
		case v > 0:
			entries[i].Offset = v - 1
		case i > 0:
			entries[i].Offset = entries[i-1].Offset + uint64(entries[i-1].Length)
		default:
			return nil, errDirectory
		}
	}
	return entries, nil
}

// find returns the entry of a directory that holds the tile id: the last one
// that starts at or before it.
func find(entries []Entry, id uint64) (Entry, bool) {
	lo, hi := 0, len(entries)
	for lo < hi {
		mid := (lo + hi) / 2
		if entries[mid].TileID <= id {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == 0 {
		return Entry{}, false
	}
	e := entries[lo-1]
	if e.RunLength == 0 || id-e.TileID < uint64(e.RunLength) {
		return e, true
	}
	return Entry{}, false
}

func compress(c Compression, b []byte) ([]byte, error) {
	switch c {
	case CompressionNone:
		return b, nil
	case CompressionGzip:
		var buf bytes.Buffer
		w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if _, err := w.Write(b); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return nil, fmt.Errorf("pmtiles: %v compression is not written", c)
}

func decompress(c Compression, b []byte) ([]byte, error) {
	switch c {
	case CompressionNone:
		return b, nil
	case CompressionGzip:
		r, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		defer r.Close()
		out, err := io.ReadAll(io.LimitReader(r, int64(maxInflated)+1))
		if err != nil {
			return nil, err
		}
		if len(out) > maxInflated {
			return nil, fmt.Errorf("pmtiles: a directory or metadata inflates past %d bytes", maxInflated)
		}
		return out, nil
	}
	return nil, fmt.Errorf("pmtiles: %v compression is not read", c)
}

// maxInflated bounds what a directory or the metadata may take once
// decompressed: a leaf directory of a planet archive is a few MiB, so this
// leaves room while a gzip bomb in a damaged or hostile archive is refused.
var maxInflated = 256 << 20
