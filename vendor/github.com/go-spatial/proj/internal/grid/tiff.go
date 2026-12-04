// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package grid

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// TIFF tags read here.
const (
	tagSubfileType      = 254
	tagImageWidth       = 256
	tagImageLength      = 257
	tagBitsPerSample    = 258
	tagCompression      = 259
	tagPhotometric      = 262
	tagStripOffsets     = 273
	tagSamplesPerPixel  = 277
	tagRowsPerStrip     = 278
	tagStripByteCounts  = 279
	tagPlanarConfig     = 284
	tagPredictor        = 317
	tagTileWidth        = 322
	tagTileLength       = 323
	tagTileOffsets      = 324
	tagTileByteCounts   = 325
	tagSampleFormat     = 339
	tagModelPixelScale  = 33550
	tagModelTiepoint    = 33922
	tagModelTransform   = 34264
	tagGeoKeyDirectory  = 34735
	tagGDALMetadata     = 42112
	tagGDALNoData       = 42113
	compressionNone     = 1
	compressionLZW      = 5
	compressionDeflate  = 8
	compressionDeflate2 = 32946
	planarContig        = 1
	planarSeparate      = 2
	sampleUint          = 1
	sampleInt           = 2
	sampleFloat         = 3
	filetypePage        = 2
)

// ifd is one TIFF image file directory: the values of the tags above.
type ifd struct {
	ints    map[uint16][]uint64
	floats  map[uint16][]float64
	strings map[uint16]string
}

func (d *ifd) int1(tag uint16, def uint64) uint64 {
	if v := d.ints[tag]; len(v) > 0 {
		return v[0]
	}
	return def
}

// tiffFile is a parsed TIFF or BigTIFF file held in memory.
type tiffFile struct {
	data []byte
	bo   binary.ByteOrder
	big  bool
	ifds []*ifd
}

var errNotTIFF = errors.New("not a TIFF file")

// parseTIFF reads the structure of a TIFF (classic or BigTIFF) file.
func parseTIFF(data []byte) (*tiffFile, error) {
	if len(data) < 8 {
		return nil, errNotTIFF
	}
	t := &tiffFile{data: data}
	switch string(data[:2]) {
	case "II":
		t.bo = binary.LittleEndian
	case "MM":
		t.bo = binary.BigEndian
	default:
		return nil, errNotTIFF
	}
	var next uint64
	switch t.bo.Uint16(data[2:]) {
	case 42:
		next = uint64(t.bo.Uint32(data[4:]))
	case 43:
		if len(data) < 16 || t.bo.Uint16(data[4:]) != 8 {
			return nil, errNotTIFF
		}
		t.big = true
		next = t.bo.Uint64(data[8:])
	default:
		return nil, errNotTIFF
	}
	seen := map[uint64]bool{}
	for next != 0 {
		if seen[next] || next >= uint64(len(data)) {
			return nil, fmt.Errorf("bad IFD offset %d", next)
		}
		seen[next] = true
		d, n, err := t.readIFD(next)
		if err != nil {
			return nil, err
		}
		t.ifds = append(t.ifds, d)
		next = n
	}
	if len(t.ifds) == 0 {
		return nil, errNotTIFF
	}
	return t, nil
}

func typeSize(typ uint16) int {
	switch typ {
	case 1, 2, 6, 7: // BYTE, ASCII, SBYTE, UNDEFINED
		return 1
	case 3, 8: // SHORT, SSHORT
		return 2
	case 4, 9, 11, 13: // LONG, SLONG, FLOAT, IFD
		return 4
	case 5, 10, 12, 16, 17, 18: // RATIONAL, SRATIONAL, DOUBLE, LONG8, SLONG8, IFD8
		return 8
	}
	return 0
}

func (t *tiffFile) readIFD(off uint64) (*ifd, uint64, error) {
	d := &ifd{ints: map[uint16][]uint64{}, floats: map[uint16][]float64{}, strings: map[uint16]string{}}
	data := t.data
	var count uint64
	entrySize, countSize := uint64(12), uint64(2)
	if t.big {
		entrySize, countSize = 20, 8
	}
	if off+countSize > uint64(len(data)) {
		return nil, 0, errors.New("truncated IFD")
	}
	if t.big {
		count = t.bo.Uint64(data[off:])
	} else {
		count = uint64(t.bo.Uint16(data[off:]))
	}
	p := off + countSize
	end := p + count*entrySize
	if end+8 > uint64(len(data))+8 || end > uint64(len(data)) {
		return nil, 0, errors.New("truncated IFD")
	}
	for i := uint64(0); i < count; i++ {
		e := data[p+i*entrySize:]
		tag := t.bo.Uint16(e)
		typ := t.bo.Uint16(e[2:])
		var n, valOff uint64
		var inline []byte
		size := uint64(typeSize(typ))
		if t.big {
			n = t.bo.Uint64(e[4:])
			inline = e[12:20]
		} else {
			n = uint64(t.bo.Uint32(e[4:]))
			inline = e[8:12]
		}
		if size == 0 {
			continue
		}
		var raw []byte
		if n*size <= uint64(len(inline)) {
			raw = inline[:n*size]
		} else {
			if t.big {
				valOff = t.bo.Uint64(inline)
			} else {
				valOff = uint64(t.bo.Uint32(inline))
			}
			if valOff+n*size > uint64(len(data)) {
				return nil, 0, fmt.Errorf("tag %d: value out of the file", tag)
			}
			raw = data[valOff : valOff+n*size]
		}
		switch typ {
		case 2:
			d.strings[tag] = strings.TrimRight(string(raw), "\x00")
		case 1, 7:
			v := make([]uint64, n)
			for j := range v {
				v[j] = uint64(raw[j])
			}
			d.ints[tag] = v
		case 3:
			v := make([]uint64, n)
			for j := range v {
				v[j] = uint64(t.bo.Uint16(raw[2*j:]))
			}
			d.ints[tag] = v
		case 4, 13:
			v := make([]uint64, n)
			for j := range v {
				v[j] = uint64(t.bo.Uint32(raw[4*j:]))
			}
			d.ints[tag] = v
		case 16, 18:
			v := make([]uint64, n)
			for j := range v {
				v[j] = t.bo.Uint64(raw[8*j:])
			}
			d.ints[tag] = v
		case 12:
			v := make([]float64, n)
			for j := range v {
				v[j] = math.Float64frombits(t.bo.Uint64(raw[8*j:]))
			}
			d.floats[tag] = v
		case 11:
			v := make([]float64, n)
			for j := range v {
				v[j] = float64(math.Float32frombits(t.bo.Uint32(raw[4*j:])))
			}
			d.floats[tag] = v
		}
	}
	var next uint64
	if t.big {
		next = t.bo.Uint64(data[end:])
	} else {
		next = uint64(t.bo.Uint32(data[end:]))
	}
	return d, next, nil
}

// image is the pixel layout of one IFD.
type image struct {
	width, height   int
	samples         int
	bits            int
	format          int
	planar          int
	compression     int
	predictor       int
	tiled           bool
	blockW, blockH  int
	offsets, counts []uint64
}

func (t *tiffFile) image(d *ifd) (*image, error) {
	im := &image{
		width:       int(d.int1(tagImageWidth, 0)),
		height:      int(d.int1(tagImageLength, 0)),
		samples:     int(d.int1(tagSamplesPerPixel, 0)),
		bits:        int(d.int1(tagBitsPerSample, 0)),
		format:      int(d.int1(tagSampleFormat, 0)),
		planar:      int(d.int1(tagPlanarConfig, 0)),
		compression: int(d.int1(tagCompression, compressionNone)),
		predictor:   int(d.int1(tagPredictor, 1)),
	}
	if im.width <= 0 || im.height <= 0 || im.width > math.MaxInt32 || im.height > math.MaxInt32 {
		return nil, errors.New("invalid image size")
	}
	if im.samples == 0 {
		return nil, errors.New("missing or invalid SamplesPerPixel")
	}
	if im.bits == 0 || im.planar == 0 || im.format == 0 {
		return nil, errors.New("missing BitsPerSample, PlanarConfig or SampleFormat")
	}
	if p := d.int1(tagPhotometric, 1); p != 1 {
		return nil, errors.New("unsupported Photometric value")
	}
	if _, ok := d.ints[tagTileWidth]; ok {
		im.tiled = true
		im.blockW = int(d.int1(tagTileWidth, 0))
		im.blockH = int(d.int1(tagTileLength, 0))
		im.offsets, im.counts = d.ints[tagTileOffsets], d.ints[tagTileByteCounts]
	} else {
		im.blockW = im.width
		im.blockH = int(d.int1(tagRowsPerStrip, uint64(im.height)))
		if im.blockH > im.height {
			im.blockH = im.height
		}
		im.offsets, im.counts = d.ints[tagStripOffsets], d.ints[tagStripByteCounts]
	}
	if im.blockW <= 0 || im.blockH <= 0 {
		return nil, errors.New("invalid block size")
	}
	nb := im.blocksPerRow() * im.blocksPerCol()
	if im.planar == planarSeparate {
		nb *= im.samples
	}
	if len(im.offsets) < nb || len(im.counts) < nb {
		return nil, errors.New("missing block offsets")
	}
	switch im.compression {
	case compressionNone, compressionDeflate, compressionDeflate2, compressionLZW:
	default:
		return nil, fmt.Errorf("unsupported compression %d", im.compression)
	}
	switch im.predictor {
	case 1, 2, 3:
	default:
		return nil, fmt.Errorf("unsupported predictor %d", im.predictor)
	}
	return im, nil
}

func (im *image) blocksPerRow() int { return (im.width + im.blockW - 1) / im.blockW }
func (im *image) blocksPerCol() int { return (im.height + im.blockH - 1) / im.blockH }

// bytesPerSample of the pixel type.
func (im *image) bytesPerSample() int { return im.bits / 8 }

// readBlock returns the decoded bytes of block i (all its samples when
// contiguous, one sample when separate), with the predictor undone.
func (t *tiffFile) readBlock(im *image, i int) ([]byte, error) {
	off, n := im.offsets[i], im.counts[i]
	if off+n > uint64(len(t.data)) {
		return nil, errors.New("block out of the file")
	}
	raw := t.data[off : off+n]
	spp := im.samples
	if im.planar == planarSeparate {
		spp = 1
	}
	rowLen := im.blockW * spp * im.bytesPerSample()
	want := rowLen * im.blockH
	var buf []byte
	switch im.compression {
	case compressionNone:
		buf = raw
	case compressionDeflate, compressionDeflate2:
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		buf = make([]byte, want)
		k, err := io.ReadFull(zr, buf)
		if err != nil && err != io.ErrUnexpectedEOF {
			return nil, err
		}
		buf = buf[:k]
	case compressionLZW:
		var err error
		buf, err = lzwDecode(raw, want)
		if err != nil {
			return nil, err
		}
	}
	if len(buf) < want {
		// the last strip may be short
		b := make([]byte, want)
		copy(b, buf)
		buf = b
	} else if im.compression == compressionNone {
		buf = append([]byte(nil), buf[:want]...)
	}
	switch im.predictor {
	case 2:
		undoHorizontal(buf, im, spp, t.bo)
	case 3:
		buf = undoFloatPredictor(buf, im, spp, t.bo)
	}
	return buf, nil
}

// undoHorizontal reverses the horizontal differencing predictor (2) on
// integer samples.
func undoHorizontal(buf []byte, im *image, spp int, bo binary.ByteOrder) {
	bps := im.bytesPerSample()
	rowLen := im.blockW * spp * bps
	for r := 0; r < im.blockH; r++ {
		row := buf[r*rowLen : (r+1)*rowLen]
		for i := spp; i < im.blockW*spp; i++ {
			switch bps {
			case 1:
				row[i] += row[i-spp]
			case 2:
				bo.PutUint16(row[2*i:], bo.Uint16(row[2*i:])+bo.Uint16(row[2*(i-spp):]))
			case 4:
				bo.PutUint32(row[4*i:], bo.Uint32(row[4*i:])+bo.Uint32(row[4*(i-spp):]))
			case 8:
				bo.PutUint64(row[8*i:], bo.Uint64(row[8*i:])+bo.Uint64(row[8*(i-spp):]))
			}
		}
	}
}

// undoFloatPredictor reverses the floating point predictor (3): bytes
// differenced along the row, stored most significant byte plane first.
// The result is in the file's byte order.
func undoFloatPredictor(buf []byte, im *image, spp int, bo binary.ByteOrder) []byte {
	bps := im.bytesPerSample()
	n := im.blockW * spp // samples per row
	rowLen := n * bps
	out := make([]byte, len(buf))
	for r := 0; r < im.blockH; r++ {
		row := buf[r*rowLen : (r+1)*rowLen]
		for i := spp; i < rowLen; i++ {
			row[i] += row[i-spp]
		}
		dst := out[r*rowLen : (r+1)*rowLen]
		for i := 0; i < n; i++ {
			for b := 0; b < bps; b++ {
				// byte plane b holds the b-th most significant byte
				v := row[b*n+i]
				if bo == binary.BigEndian {
					dst[i*bps+b] = v
				} else {
					dst[i*bps+bps-1-b] = v
				}
			}
		}
	}
	return out
}

// value reads sample k of pixel i of a decoded block as a float64.
func (im *image) value(buf []byte, i int, bo binary.ByteOrder) float64 {
	switch {
	case im.format == sampleFloat && im.bits == 32:
		return float64(math.Float32frombits(bo.Uint32(buf[4*i:])))
	case im.format == sampleFloat && im.bits == 64:
		return math.Float64frombits(bo.Uint64(buf[8*i:]))
	case im.format == sampleInt && im.bits == 16:
		return float64(int16(bo.Uint16(buf[2*i:])))
	case im.format == sampleUint && im.bits == 16:
		return float64(bo.Uint16(buf[2*i:]))
	case im.format == sampleInt && im.bits == 32:
		return float64(int32(bo.Uint32(buf[4*i:])))
	case im.format == sampleUint && im.bits == 32:
		return float64(bo.Uint32(buf[4*i:]))
	}
	return math.NaN()
}

// supportedType reports whether the sample type is one PROJ reads.
func (im *image) supportedType() bool {
	switch {
	case im.format == sampleInt && im.bits == 16, im.format == sampleUint && im.bits == 16,
		im.format == sampleInt && im.bits == 32, im.format == sampleUint && im.bits == 32,
		im.format == sampleFloat && im.bits == 32, im.format == sampleFloat && im.bits == 64:
		return true
	}
	return false
}

// metadata parses the GDAL_METADATA XML as PROJ's grids.cpp does: each
// <Item name="..." [sample="n"] [role="..."]>value</Item>, keyed by
// sample (-1 without one) and name.
type metaKey struct {
	sample int
	name   string
}

type metadata struct {
	items  map[metaKey]string
	offset []float64
	scale  []float64
}

func parseMetadata(text string, samples int) metadata {
	m := metadata{items: map[metaKey]string{}}
	ptr := text
	for {
		i := strings.Index(ptr, "<Item ")
		if i < 0 {
			break
		}
		ptr = ptr[i:]
		endTag := strings.IndexByte(ptr, '>')
		if endTag < 0 {
			break
		}
		endValue := strings.IndexByte(ptr[endTag:], '<')
		if endValue < 0 {
			break
		}
		endValue += endTag
		tag := ptr[:endTag]
		value := ptr[endTag+1 : endValue]
		np := strings.Index(tag, `name="`)
		if np < 0 {
			break
		}
		np += len(`name="`)
		eq := strings.IndexByte(tag[np:], '"')
		if eq < 0 {
			break
		}
		name := tag[np : np+eq]
		sample := -1
		if sp := strings.Index(tag, `sample="`); sp >= 0 {
			sample = atoi(tag[sp+len(`sample="`):])
		}
		m.items[metaKey{sample, name}] = value
		if rp := strings.Index(tag, `role="`); rp >= 0 {
			rp += len(`role="`)
			eq := strings.IndexByte(tag[rp:], '"')
			if eq < 0 {
				break
			}
			role := tag[rp : rp+eq]
			if (role == "offset" || role == "scale") && sample >= 0 && sample < samples {
				if v, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
					if m.offset == nil {
						m.offset = make([]float64, samples)
						m.scale = make([]float64, samples)
						for k := range m.scale {
							m.scale[k] = 1
						}
					}
					if role == "offset" {
						m.offset[sample] = v
					} else {
						m.scale[sample] = v
					}
				}
			}
		}
		ptr = ptr[endValue+1:]
	}
	return m
}

// atoi parses the leading integer of s, as C's atoi.
func atoi(s string) int {
	i := 0
	neg := false
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		neg = s[i] == '-'
		i++
	}
	n := 0
	for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		n = n*10 + int(s[i]-'0')
	}
	if neg {
		return -n
	}
	return n
}

func (m metadata) item(sample int, name string) string { return m.items[metaKey{sample, name}] }
