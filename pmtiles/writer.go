package pmtiles

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
)

// Options describe the archive a Writer makes.
type Options struct {
	TileType TileType
	// TileCompression says how the tiles handed to Add are compressed
	// already; the Writer stores them as given.
	TileCompression Compression
	// Bounds in degrees: west, south, east, north. Zero is the whole world.
	Bounds [4]float64
	// Center is where a viewer may start. Zero is the middle of the bounds
	// at the first zoom.
	CenterZoom           uint8
	CenterLon, CenterLat float64
	// Metadata is the archive's JSON object ("{}" when empty). For vector
	// tiles the format asks for a "vector_layers" member.
	Metadata []byte
}

// Writer makes an archive. Tiles may be added in any order and from several
// goroutines; Close sorts them and writes the file.
//
// While tiles are added their bytes go to a working file beside the archive
// (path + ".tiles"), each different tile once, so memory holds only an index:
// about 60 bytes a tile. Close writes path + ".part" and renames it, so path
// is never a half written archive.
type Writer struct {
	path string
	opt  Options

	mu       sync.Mutex
	work     *os.File
	workLen  uint64
	contents []content
	byHash   map[[sha256.Size]byte]uint32 // index into contents
	tiles    []tile
	err      error
}

type content struct {
	workOffset uint64
	length     uint32
	// offset in the archive's tile data, set by Close
	offset uint64
	placed bool
}

type tile struct {
	id      uint64
	content uint32
}

// Create starts an archive at path.
func Create(path string, opt Options) (*Writer, error) {
	if len(opt.Metadata) == 0 {
		opt.Metadata = []byte("{}")
	}
	if opt.Bounds == ([4]float64{}) {
		opt.Bounds = [4]float64{-180, -85.0511287, 180, 85.0511287}
	}
	work, err := os.Create(path + ".tiles")
	if err != nil {
		return nil, err
	}
	return &Writer{path: path, opt: opt, work: work, byHash: map[[sha256.Size]byte]uint32{}}, nil
}

// Add stores a tile. Adding the same tile address twice is an error, reported
// by Close.
func (w *Writer) Add(z uint8, x, y uint32, data []byte) error {
	if z > MaxZoom || uint64(x) >= 1<<z || uint64(y) >= 1<<z {
		return fmt.Errorf("pmtiles: there is no tile %d/%d/%d", z, x, y)
	}
	if len(data) == 0 {
		return fmt.Errorf("pmtiles: tile %d/%d/%d is empty (leave an empty tile out)", z, x, y)
	}
	if uint64(len(data)) > 1<<32-1 {
		return fmt.Errorf("pmtiles: tile %d/%d/%d is over 4 GiB", z, x, y)
	}
	id := ZXYToID(z, x, y)
	sum := sha256.Sum256(data)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	c, seen := w.byHash[sum]
	if !seen {
		if _, err := w.work.Write(data); err != nil {
			w.err = err
			return err
		}
		c = uint32(len(w.contents))
		w.contents = append(w.contents, content{workOffset: w.workLen, length: uint32(len(data))})
		w.byHash[sum] = c
		w.workLen += uint64(len(data))
	}
	w.tiles = append(w.tiles, tile{id: id, content: c})
	return nil
}

// Abort drops the archive being made.
func (w *Writer) Abort() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.work != nil {
		w.work.Close()
		os.Remove(w.work.Name())
		w.work = nil
	}
	if w.err == nil {
		w.err = errors.New("pmtiles: the writer is closed")
	}
}

// Close writes the archive and returns its header.
func (w *Writer) Close() (Header, error) {
	h, err := w.finish()
	w.Abort()
	return h, err
}

func (w *Writer) finish() (Header, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var h Header
	if w.err != nil {
		return h, w.err
	}
	if len(w.tiles) == 0 {
		return h, errors.New("pmtiles: no tiles were added")
	}
	sort.Slice(w.tiles, func(i, j int) bool { return w.tiles[i].id < w.tiles[j].id })

	// Lay the tile data out in tile id order, each content once where it is
	// first used, and make the entries: tiles that follow one another with
	// the same content are one run.
	var entries []Entry
	var order []uint32
	var dataLen uint64
	for i, t := range w.tiles {
		if i > 0 && w.tiles[i-1].id == t.id {
			z, x, y := IDToZXY(t.id)
			return h, fmt.Errorf("pmtiles: tile %d/%d/%d was added twice", z, x, y)
		}
		c := &w.contents[t.content]
		if !c.placed {
			c.placed, c.offset = true, dataLen
			dataLen += uint64(c.length)
			order = append(order, t.content)
		}
		if n := len(entries); n > 0 {
			last := &entries[n-1]
			if last.Offset == c.offset && last.TileID+uint64(last.RunLength) == t.id && last.RunLength < 1<<32-1 {
				last.RunLength++
				continue
			}
		}
		entries = append(entries, Entry{TileID: t.id, Offset: c.offset, Length: c.length, RunLength: 1})
	}

	const internal = CompressionGzip
	root, leaves, err := buildDirectories(entries, internal)
	if err != nil {
		return h, err
	}
	meta, err := compress(internal, w.opt.Metadata)
	if err != nil {
		return h, err
	}

	minZ, _, _ := IDToZXY(w.tiles[0].id)
	maxZ, _, _ := IDToZXY(w.tiles[len(w.tiles)-1].id)
	h = Header{
		RootOffset:          HeaderLen,
		RootLength:          uint64(len(root)),
		MetadataLength:      uint64(len(meta)),
		LeafLength:          uint64(len(leaves)),
		TileDataLength:      dataLen,
		AddressedTiles:      uint64(len(w.tiles)),
		TileEntries:         uint64(len(entries)),
		TileContents:        uint64(len(order)),
		Clustered:           true,
		InternalCompression: internal,
		TileCompression:     w.opt.TileCompression,
		TileType:            w.opt.TileType,
		MinZoom:             minZ,
		MaxZoom:             maxZ,
		Bounds:              w.opt.Bounds,
		CenterZoom:          w.opt.CenterZoom,
		CenterLon:           w.opt.CenterLon,
		CenterLat:           w.opt.CenterLat,
	}
	h.MetadataOffset = h.RootOffset + h.RootLength
	h.LeafOffset = h.MetadataOffset + h.MetadataLength
	h.TileDataOffset = h.LeafOffset + h.LeafLength
	if h.CenterZoom == 0 && h.CenterLon == 0 && h.CenterLat == 0 {
		h.CenterZoom = minZ
		h.CenterLon = (h.Bounds[0] + h.Bounds[2]) / 2
		h.CenterLat = (h.Bounds[1] + h.Bounds[3]) / 2
	}

	part := w.path + ".part"
	out, err := os.Create(part)
	if err != nil {
		return h, err
	}
	fail := func(err error) (Header, error) {
		out.Close()
		os.Remove(part)
		return h, err
	}
	buf := bufio.NewWriterSize(out, 1<<20)
	for _, b := range [][]byte{h.encode(), root, meta, leaves} {
		if _, err := buf.Write(b); err != nil {
			return fail(err)
		}
	}
	for _, ci := range order {
		c := w.contents[ci]
		if _, err := io.Copy(buf, io.NewSectionReader(w.work, int64(c.workOffset), int64(c.length))); err != nil {
			return fail(err)
		}
	}
	if err := buf.Flush(); err != nil {
		return fail(err)
	}
	if err := out.Close(); err != nil {
		os.Remove(part)
		return h, err
	}
	return h, os.Rename(part, w.path)
}

// buildDirectories returns the root directory and the leaf directories for
// the entries, both compressed. When all entries fit in the root (which must
// end within the first 16 KiB of the file) there are no leaves. Otherwise
// the entries go into leaves of equal entry count and the root points at
// those; the leaves grow until the root fits.
func buildDirectories(entries []Entry, c Compression) (root, leaves []byte, err error) {
	const room = rootMax - HeaderLen
	if root, err = compress(c, encodeDirectory(entries)); err != nil || len(root) <= room {
		return root, nil, err
	}
	for size := 4096; ; size += size / 5 {
		leaves = leaves[:0]
		var pointers []Entry
		for i := 0; i < len(entries); i += size {
			leaf, err := compress(c, encodeDirectory(entries[i:min(i+size, len(entries))]))
			if err != nil {
				return nil, nil, err
			}
			pointers = append(pointers, Entry{TileID: entries[i].TileID, Offset: uint64(len(leaves)), Length: uint32(len(leaf))})
			leaves = append(leaves, leaf...)
		}
		if root, err = compress(c, encodeDirectory(pointers)); err != nil {
			return nil, nil, err
		}
		if len(root) <= room {
			return root, leaves, nil
		}
	}
}
