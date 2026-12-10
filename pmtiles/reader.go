package pmtiles

import (
	"container/list"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sync"
)

// DefaultLeafCacheEntries is how many directory entries a Reader keeps from
// the leaf directories it has read, unless SetLeafCacheEntries says otherwise:
// about 24 MiB.
const DefaultLeafCacheEntries = 1 << 20

// Reader reads tiles from an archive. It is safe for use by several
// goroutines at once.
//
// It reads through an io.ReaderAt, so the archive need not be a local file:
// anything that answers a byte range (an object in a store, an HTTP server)
// will do. The header and root directory are read once when the archive is
// opened; a leaf directory is read when a tile in it is first asked for and
// kept in a cache of recently used leaf directories, bounded by the number of
// entries it holds (SetLeafCacheEntries).
type Reader struct {
	Header Header

	r      io.ReaderAt
	closer io.Closer
	root   []Entry

	mu         sync.Mutex
	leaves     map[uint64]*list.Element // by offset within the leaf directories
	lru        *list.List               // of *leafDir, most recently used first
	cached     int                      // entries held in the cache
	maxEntries int
}

type leafDir struct {
	offset  uint64
	entries []Entry
}

// SetLeafCacheEntries bounds the leaf directory cache to n entries in all
// (each about 24 bytes); n <= 0 turns the cache off. Leaf directories used
// least recently are dropped first. A single directory larger than n is read
// for each tile and not kept.
func (r *Reader) SetLeafCacheEntries(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.maxEntries = n
	r.trim()
}

// trim drops least recently used leaf directories until the cache fits; r.mu
// is held.
func (r *Reader) trim() {
	for r.cached > r.maxEntries && r.lru.Len() > 0 {
		el := r.lru.Back()
		d := el.Value.(*leafDir)
		r.lru.Remove(el)
		delete(r.leaves, d.offset)
		r.cached -= len(d.entries)
	}
}

// Open opens an archive file.
func Open(path string) (*Reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r, err := NewReader(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	r.closer = f
	return r, nil
}

// NewReader reads an archive through r.
func NewReader(r io.ReaderAt) (*Reader, error) {
	// header and root directory are in the first 16 KiB by the format's rule
	first := make([]byte, rootMax)
	n, err := r.ReadAt(first, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	first = first[:n]
	h, err := decodeHeader(first)
	if err != nil {
		return nil, err
	}
	rd := &Reader{Header: h, r: r, leaves: map[uint64]*list.Element{}, lru: list.New(), maxEntries: DefaultLeafCacheEntries}
	// The format puts the root directory within the first 16 KiB, which were
	// just read; an archive that says otherwise is not followed elsewhere.
	if h.RootOffset < HeaderLen || !within(h.RootOffset, h.RootLength, uint64(len(first))) {
		return nil, fmt.Errorf("pmtiles: the root directory (%d bytes at %d) is not within the first %d bytes of the archive", h.RootLength, h.RootOffset, len(first))
	}
	if rd.root, err = rd.directory(first[h.RootOffset : h.RootOffset+h.RootLength]); err != nil {
		return nil, err
	}
	return rd, nil
}

// Close closes the file of a Reader made by Open.
func (r *Reader) Close() error {
	if r.closer != nil {
		return r.closer.Close()
	}
	return nil
}

// within says whether length bytes at offset end by limit, without
// overflowing.
func within(offset, length, limit uint64) bool {
	return offset <= limit && length <= limit-offset
}

func (r *Reader) section(offset, length uint64) ([]byte, error) {
	if offset > math.MaxInt64 || length > math.MaxInt64-offset {
		return nil, fmt.Errorf("pmtiles: %d bytes at %d is past any file", length, offset)
	}
	b := make([]byte, length)
	if _, err := r.r.ReadAt(b, int64(offset)); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("pmtiles: reading %d bytes at %d: %w", length, offset, err)
	}
	return b, nil
}

func (r *Reader) directory(b []byte) ([]Entry, error) {
	raw, err := decompress(r.Header.InternalCompression, b)
	if err != nil {
		return nil, err
	}
	return decodeDirectory(raw)
}

func (r *Reader) leaf(e Entry) ([]Entry, error) {
	r.mu.Lock()
	if el, ok := r.leaves[e.Offset]; ok {
		r.lru.MoveToFront(el)
		entries := el.Value.(*leafDir).entries
		r.mu.Unlock()
		return entries, nil
	}
	r.mu.Unlock()
	if !within(e.Offset, uint64(e.Length), r.Header.LeafLength) {
		return nil, errDirectory
	}
	b, err := r.section(r.Header.LeafOffset+e.Offset, uint64(e.Length))
	if err != nil {
		return nil, err
	}
	entries, err := r.directory(b)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.leaves[e.Offset]; ok || len(entries) > r.maxEntries {
		return entries, nil // another goroutine cached it meanwhile, or it can never fit
	}
	r.leaves[e.Offset] = r.lru.PushFront(&leafDir{offset: e.Offset, entries: entries})
	r.cached += len(entries)
	r.trim()
	return entries, nil
}

// Tile returns the bytes of a tile as they are stored (compressed with
// Header.TileCompression), or nil when the archive has no such tile.
func (r *Reader) Tile(z uint8, x, y uint32) ([]byte, error) {
	if z > MaxZoom || uint64(x) >= 1<<z || uint64(y) >= 1<<z {
		return nil, nil
	}
	return r.TileByID(ZXYToID(z, x, y))
}

// TileByID is Tile for a tile number.
func (r *Reader) TileByID(id uint64) ([]byte, error) {
	entries := r.root
	// the root and up to three levels of leaves
	for depth := 0; depth < 4; depth++ {
		e, ok := find(entries, id)
		if !ok {
			return nil, nil
		}
		if e.RunLength > 0 {
			if !within(e.Offset, uint64(e.Length), r.Header.TileDataLength) {
				return nil, errDirectory
			}
			return r.section(r.Header.TileDataOffset+e.Offset, uint64(e.Length))
		}
		var err error
		if entries, err = r.leaf(e); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("pmtiles: directories nest deeper than the format allows")
}

// Metadata returns the archive's metadata, a JSON object.
func (r *Reader) Metadata() ([]byte, error) {
	if r.Header.MetadataLength == 0 {
		return []byte("{}"), nil
	}
	if r.Header.MetadataLength > uint64(maxInflated) {
		return nil, fmt.Errorf("pmtiles: metadata of %d bytes, over the %d read", r.Header.MetadataLength, maxInflated)
	}
	b, err := r.section(r.Header.MetadataOffset, r.Header.MetadataLength)
	if err != nil {
		return nil, err
	}
	return decompress(r.Header.InternalCompression, b)
}

// Entries calls yield for every tile entry of the archive in tile id order,
// until yield returns false.
func (r *Reader) Entries(yield func(Entry) bool) error {
	var walk func(entries []Entry, depth int) (bool, error)
	walk = func(entries []Entry, depth int) (bool, error) {
		for _, e := range entries {
			if e.RunLength > 0 {
				if !yield(e) {
					return false, nil
				}
				continue
			}
			if depth == 3 {
				return false, errors.New("pmtiles: directories nest deeper than the format allows")
			}
			sub, err := r.leaf(e)
			if err != nil {
				return false, err
			}
			if more, err := walk(sub, depth+1); err != nil || !more {
				return false, err
			}
		}
		return true, nil
	}
	_, err := walk(r.root, 0)
	return err
}
