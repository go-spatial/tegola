package pmtiles

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestZXYToIDSpecExamples(t *testing.T) {
	cases := []struct {
		z    uint8
		x, y uint32
		id   uint64
	}{
		{0, 0, 0, 0},
		{1, 0, 0, 1},
		{1, 0, 1, 2},
		{1, 1, 1, 3},
		{1, 1, 0, 4},
		{2, 0, 0, 5},
	}
	for _, c := range cases {
		if got := ZXYToID(c.z, c.x, c.y); got != c.id {
			t.Errorf("ZXYToID(%d,%d,%d) = %d, want %d", c.z, c.x, c.y, got, c.id)
		}
		z, x, y := IDToZXY(c.id)
		if z != c.z || x != c.x || y != c.y {
			t.Errorf("IDToZXY(%d) = %d/%d/%d, want %d/%d/%d", c.id, z, x, y, c.z, c.x, c.y)
		}
	}
}

func TestIDRoundTrip(t *testing.T) {
	for z := uint8(0); z <= 7; z++ {
		n := uint32(1) << z
		seen := map[uint64]bool{}
		for x := uint32(0); x < n; x++ {
			for y := uint32(0); y < n; y++ {
				id := ZXYToID(z, x, y)
				if seen[id] {
					t.Fatalf("zoom %d: id %d given twice", z, id)
				}
				seen[id] = true
				gz, gx, gy := IDToZXY(id)
				if gz != z || gx != x || gy != y {
					t.Fatalf("%d/%d/%d -> %d -> %d/%d/%d", z, x, y, id, gz, gx, gy)
				}
			}
		}
	}
	r := rand.New(rand.NewSource(1))
	for _, z := range []uint8{20, 26, 31} {
		for i := 0; i < 1000; i++ {
			x, y := uint32(r.Int63n(1<<z)), uint32(r.Int63n(1<<z))
			gz, gx, gy := IDToZXY(ZXYToID(z, x, y))
			if gz != z || gx != x || gy != y {
				t.Fatalf("%d/%d/%d round trips to %d/%d/%d", z, x, y, gz, gx, gy)
			}
		}
	}
	// the last tile of zoom 31 is the largest id
	last := ZXYToID(31, 1<<31-1, 0)
	if z, _, _ := IDToZXY(last); z != 31 {
		t.Fatalf("last zoom 31 tile decodes at zoom %d", z)
	}
}

// Consecutive ids within a zoom are neighbours on the map: a Hilbert curve.
func TestHilbertNeighbours(t *testing.T) {
	for z := uint8(1); z <= 8; z++ {
		first := ZXYToID(z, 0, 0)
		count := uint64(1) << (2 * uint64(z))
		_, px, py := IDToZXY(first)
		for id := first + 1; id < first+count; id++ {
			gz, x, y := IDToZXY(id)
			if gz != z {
				t.Fatalf("id %d is at zoom %d, want %d", id, gz, z)
			}
			dx, dy := int(x)-int(px), int(y)-int(py)
			if dx*dx+dy*dy != 1 {
				t.Fatalf("zoom %d: id %d at %d/%d follows %d/%d", z, id, x, y, px, py)
			}
			px, py = x, y
		}
	}
}

func TestHeaderRoundTrip(t *testing.T) {
	h := Header{
		RootOffset: 127, RootLength: 300, MetadataOffset: 427, MetadataLength: 50,
		LeafOffset: 477, LeafLength: 9000, TileDataOffset: 9477, TileDataLength: 1 << 40,
		AddressedTiles: 7, TileEntries: 6, TileContents: 5, Clustered: true,
		InternalCompression: CompressionGzip, TileCompression: CompressionGzip, TileType: TileMVT,
		MinZoom: 6, MaxZoom: 16, Bounds: [4]float64{-122.75, 45.4, -122.5, 45.6},
		CenterZoom: 10, CenterLon: -122.625, CenterLat: 45.5,
	}
	b := h.encode()
	if len(b) != HeaderLen {
		t.Fatalf("header is %d bytes", len(b))
	}
	got, err := decodeHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	if got != h {
		t.Fatalf("header round trip:\n got %+v\nwant %+v", got, h)
	}
	if _, err := decodeHeader([]byte("not a pmtiles file at all, padding padding padding padding padding padding padding padding padding padding padding")); err != ErrNotPMTiles {
		t.Fatalf("bad magic: %v", err)
	}
	b[7] = 2
	if _, err := decodeHeader(b); err == nil {
		t.Fatal("version 2 read")
	}
}

func TestDirectoryRoundTrip(t *testing.T) {
	entries := []Entry{
		{TileID: 0, Offset: 0, Length: 10, RunLength: 1},
		{TileID: 1, Offset: 10, Length: 20, RunLength: 3}, // follows on
		{TileID: 5, Offset: 0, Length: 10, RunLength: 1},  // points back
		{TileID: 6, Offset: 500, Length: 7, RunLength: 0}, // a leaf
		{TileID: 1 << 40, Offset: 507, Length: 1, RunLength: 1},
	}
	got, err := decodeDirectory(encodeDirectory(entries))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != fmt.Sprint(entries) {
		t.Fatalf("directory round trip:\n got %v\nwant %v", got, entries)
	}
	b := encodeDirectory(entries)
	if _, err := decodeDirectory(b[:len(b)-1]); err == nil {
		t.Fatal("a cut short directory read")
	}
	// a first offset written as 0 (follows on from nothing) is malformed
	bad := binary.AppendUvarint(nil, 1)
	bad = append(bad, 0, 1, 5, 0)
	if _, err := decodeDirectory(bad); err == nil {
		t.Fatal("a first entry that follows on from nothing read")
	}
}

func TestFind(t *testing.T) {
	entries := []Entry{
		{TileID: 10, RunLength: 2},
		{TileID: 20, RunLength: 0},
		{TileID: 30, RunLength: 1},
	}
	for id, want := range map[uint64]int64{9: -1, 10: 10, 11: 10, 12: -1, 20: 20, 25: 20, 30: 30, 31: -1} {
		e, ok := find(entries, id)
		switch {
		case want < 0 && ok:
			t.Errorf("find(%d) = %v, want none", id, e)
		case want >= 0 && (!ok || e.TileID != uint64(want)):
			t.Errorf("find(%d) = %v %v, want entry %d", id, e, ok, want)
		}
	}
}

func tileBytes(i int) []byte { return []byte(fmt.Sprintf("tile %d", i)) }

func TestWriteRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pmtiles")
	w, err := Create(path, Options{TileType: TileMVT, TileCompression: CompressionGzip, Metadata: []byte(`{"name":"test"}`)})
	if err != nil {
		t.Fatal(err)
	}
	type key struct {
		z    uint8
		x, y uint32
	}
	want := map[key][]byte{}
	var keys []key
	for z := uint8(0); z <= 5; z++ {
		n := uint32(1) << z
		for x := uint32(0); x < n; x++ {
			for y := uint32(0); y < n; y++ {
				if (x+y)%7 == 3 {
					continue // left out
				}
				keys = append(keys, key{z, x, y})
			}
		}
	}
	shared := []byte("the same bytes")
	r := rand.New(rand.NewSource(2))
	r.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
	for i, k := range keys {
		b := tileBytes(i)
		if k.z == 5 && k.x < 4 {
			b = shared
		}
		want[k] = b
		if err := w.Add(k.z, k.x, k.y, b); err != nil {
			t.Fatal(err)
		}
	}
	h, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".tiles"); !os.IsNotExist(err) {
		t.Fatalf("working file left behind: %v", err)
	}
	if h.AddressedTiles != uint64(len(keys)) {
		t.Fatalf("AddressedTiles %d, want %d", h.AddressedTiles, len(keys))
	}
	if h.TileContents >= h.AddressedTiles || h.TileEntries >= h.AddressedTiles {
		t.Fatalf("shared tiles not stored once: contents %d, entries %d, tiles %d", h.TileContents, h.TileEntries, h.AddressedTiles)
	}
	if h.MinZoom != 0 || h.MaxZoom != 5 {
		t.Fatalf("zooms %d to %d", h.MinZoom, h.MaxZoom)
	}

	rd, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	if rd.Header != h {
		t.Fatalf("header read back differs:\n got %+v\nwant %+v", rd.Header, h)
	}
	for z := uint8(0); z <= 6; z++ {
		n := uint32(1) << z
		for x := uint32(0); x < n; x++ {
			for y := uint32(0); y < n; y++ {
				got, err := rd.Tile(z, x, y)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want[key{z, x, y}]) {
					t.Fatalf("tile %d/%d/%d = %q, want %q", z, x, y, got, want[key{z, x, y}])
				}
			}
		}
	}
	if got, _ := rd.Tile(3, 99, 0); got != nil {
		t.Fatal("tile outside its zoom answered")
	}
	meta, err := rd.Metadata()
	if err != nil || string(meta) != `{"name":"test"}` {
		t.Fatalf("metadata %q %v", meta, err)
	}
	n := 0
	var last uint64
	err = rd.Entries(func(e Entry) bool {
		if n > 0 && e.TileID <= last {
			t.Fatalf("entries out of order at %d", e.TileID)
		}
		last = e.TileID
		n += int(e.RunLength)
		return true
	})
	if err != nil || n != len(keys) {
		t.Fatalf("entries cover %d tiles, want %d (%v)", n, len(keys), err)
	}
}

func TestWriteErrors(t *testing.T) {
	dir := t.TempDir()
	w, err := Create(filepath.Join(dir, "twice.pmtiles"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	w.Add(3, 1, 1, []byte("a"))
	w.Add(3, 1, 1, []byte("b"))
	if _, err := w.Close(); err == nil {
		t.Fatal("a tile added twice was written")
	}
	if _, err := os.Stat(filepath.Join(dir, "twice.pmtiles")); !os.IsNotExist(err) {
		t.Fatal("a failed archive was left at its path")
	}

	w, _ = Create(filepath.Join(dir, "empty.pmtiles"), Options{})
	if _, err := w.Close(); err == nil {
		t.Fatal("an archive with no tiles was written")
	}

	w, _ = Create(filepath.Join(dir, "bad.pmtiles"), Options{})
	if err := w.Add(2, 4, 0, []byte("x")); err == nil {
		t.Fatal("tile outside its zoom added")
	}
	if err := w.Add(2, 0, 0, nil); err == nil {
		t.Fatal("empty tile added")
	}
	w.Abort()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("files left behind: %v", entries)
	}
}

// Enough entries that the root cannot hold them: leaves, and a root within
// the first 16 KiB.
func TestLeaves(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 300,000 tiles")
	}
	path := os.Getenv("PMTILES_TEST_OUT")
	if path == "" {
		path = filepath.Join(t.TempDir(), "leaves.pmtiles")
	}
	w, err := Create(path, Options{TileType: TileMVT, TileCompression: CompressionNone, Bounds: [4]float64{-123, 45, -122, 46}})
	if err != nil {
		t.Fatal(err)
	}
	const z = 10
	const count = 300000
	// random lengths, so the directories do not compress away
	r := rand.New(rand.NewSource(3))
	lengths := make([]int, count)
	for i := range lengths {
		lengths[i] = 1 + r.Intn(5000)
	}
	for i := 0; i < count; i++ {
		_, x, y := IDToZXY(ZXYToID(z, 0, 0) + uint64(i))
		// lengths differ, so no two entries are one run
		if err := w.Add(z, x, y, bytes.Repeat([]byte{byte(i)}, lengths[i])); err != nil {
			t.Fatal(err)
		}
	}
	h, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if h.LeafLength == 0 {
		t.Fatal("no leaf directories")
	}
	if h.RootOffset+h.RootLength > rootMax {
		t.Fatalf("root ends at %d, past %d", h.RootOffset+h.RootLength, rootMax)
	}
	rd, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	read := func(name string) {
		for i := 0; i < count; i += 10 {
			_, x, y := IDToZXY(ZXYToID(z, 0, 0) + uint64(i))
			got, err := rd.Tile(z, x, y)
			if err != nil {
				t.Fatal(err)
			}
			if want := bytes.Repeat([]byte{byte(i)}, lengths[i]); !bytes.Equal(got, want) {
				t.Fatalf("%s: tile %d: %v, want %v", name, i, got, want)
			}
		}
	}
	read("default cache")
	if rd.lru.Len() < 2 {
		t.Fatalf("%d leaf directories cached, want several", rd.lru.Len())
	}
	// A cache smaller than all the leaves together keeps within its bound and
	// still reads every tile; a cache of 0 keeps nothing.
	for _, n := range []int{rd.cached / 3, 0} {
		rd.SetLeafCacheEntries(n)
		read(fmt.Sprintf("cache of %d entries", n))
		if rd.cached > n {
			t.Fatalf("cache holds %d entries, bound %d", rd.cached, n)
		}
		if n == 0 && rd.lru.Len() != 0 {
			t.Fatalf("cache of 0 holds %d directories", rd.lru.Len())
		}
	}
}

// archiveWith is an archive of a header and an uncompressed root directory,
// with nothing behind it unless rest says.
func archiveWith(h Header, root []Entry, rest []byte) []byte {
	dir := encodeDirectory(root)
	h.InternalCompression = CompressionNone
	h.RootOffset, h.RootLength = HeaderLen, uint64(len(dir))
	b := append(h.encode(), dir...)
	return append(b, rest...)
}

// A damaged or hostile archive is refused with an error: no panic, and no
// allocation of whatever size its header or directories claim.
func TestHostileArchives(t *testing.T) {
	open := func(b []byte) (*Reader, error) { return NewReader(bytes.NewReader(b)) }

	t.Run("root outside the first 16 KiB", func(t *testing.T) {
		h := Header{RootOffset: rootMax, RootLength: 1 << 40}
		b := h.encode()
		if _, err := open(b); err == nil {
			t.Fatal("opened")
		}
	})
	t.Run("root length overflows", func(t *testing.T) {
		b := archiveWith(Header{}, []Entry{{TileID: 0, Offset: 0, Length: 1, RunLength: 1}}, nil)
		le := binary.LittleEndian
		le.PutUint64(b[16:], ^uint64(0)-HeaderLen+2) // RootLength: offset plus length wraps
		if _, err := open(b); err == nil {
			t.Fatal("opened")
		}
	})
	t.Run("leaf entry past the leaf directories, offset wrapping", func(t *testing.T) {
		b := archiveWith(Header{LeafLength: 10}, []Entry{{TileID: 0, Offset: ^uint64(0) - 5, Length: 8, RunLength: 0}}, nil)
		r, err := open(b)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Tile(0, 0, 0); err == nil {
			t.Fatal("read a tile")
		}
	})
	t.Run("tile entry past the tile data, offset wrapping", func(t *testing.T) {
		b := archiveWith(Header{TileDataLength: 10}, []Entry{{TileID: 0, Offset: ^uint64(0) - 5, Length: 8, RunLength: 1}}, nil)
		r, err := open(b)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Tile(0, 0, 0); err == nil {
			t.Fatal("read a tile")
		}
	})
	t.Run("directory claims more entries than its bytes hold", func(t *testing.T) {
		dir := binary.AppendUvarint(nil, 1<<40)
		dir = append(dir, make([]byte, 64)...)
		if _, err := decodeDirectory(dir); err == nil {
			t.Fatal("decoded")
		}
	})
	t.Run("gzip that inflates past the limit", func(t *testing.T) {
		defer func(n int) { maxInflated = n }(maxInflated)
		maxInflated = 1 << 16
		z, err := compress(CompressionGzip, make([]byte, maxInflated+1))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decompress(CompressionGzip, z); err == nil {
			t.Fatal("inflated")
		}
		z, _ = compress(CompressionGzip, make([]byte, maxInflated))
		if _, err := decompress(CompressionGzip, z); err != nil {
			t.Fatalf("at the limit: %v", err)
		}
	})
}
