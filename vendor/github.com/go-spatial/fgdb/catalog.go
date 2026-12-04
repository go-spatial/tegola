// Opening a geodatabase: the system catalog, GDB_Items (or the v9
// GDB_ObjectClasses / GDB_FeatureClasses tables), domains, relationships
// and the layer definitions built from them.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/ogropenfilegdbdatasource.cpp
// (Open, AddLayer, OpenFileGDBv10, OpenFileGDBv9, IsPrivateLayerName,
// BuildSRS) and ogropenfilegdblayer.cpp (BuildGeometryColumnGDBv10,
// TryToDetectMultiPatchKind, BuildLayerDefinition).
// Original author: Even Rouault.
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
)

// TableInfo is a catalog entry.
type TableInfo struct {
	// Name is the table name as stored in the system catalog.
	Name string
	// FileName is the base name of its files ("a00000009").
	FileName string
	// CatalogPath is the path in GDB_Items ("\\fd1\\fd1_lyr1"), "" for
	// tables that are not listed there.
	CatalogPath string
	// FeatureDataset is the name of the feature dataset holding the
	// table, "" for tables at the root.
	FeatureDataset string
	// System is set for private tables (names starting with GDB_ or
	// VAT_, case insensitive), which Tables omits.
	System bool
	// Compressed is set for tables stored with the Compressed Data
	// Format (CDF) or Smart Data Compression (SDC). OGR leaves them out;
	// here they are listed, and DB.Table returns an error wrapping
	// ErrUnsupported for them.
	Compressed bool

	definition       string // XML definition from GDB_Items
	documentation    string
	parentDefinition string // XML definition of the feature dataset
	v9GeomType       GeomType
	v9NoGeometry     bool
	idx              int
}

// FeatureDataset is a feature dataset with the tables it holds.
type FeatureDataset struct {
	Name   string
	Path   string
	Tables []string
}

// DB is an opened file geodatabase. It is safe for concurrent use.
type DB struct {
	src *source
	v9  bool

	layers  []*TableInfo          // in the order OGR lists them
	hidden  []*TableInfo          // private tables not listed by default
	byName  map[string]*TableInfo // catalog name -> entry
	catalog []string              // table names by catalog row (index+1 = file number)

	datasets      []FeatureDataset
	domains       []*Domain
	domainByName  map[string]*Domain
	relationships []*Relationship

	mu     sync.Mutex
	tables map[string]*Table
	closed bool
}

// Open opens a .gdb directory, a .zip holding one, or a path to a
// .gdbtable file inside a .gdb directory.
func Open(path string) (*DB, error) {
	src, err := openPath(path)
	if err != nil {
		return nil, err
	}
	db, err := openSource(src)
	if err != nil {
		src.close()
		return nil, err
	}
	return db, nil
}

// OpenFS opens the geodatabase held by fsys: either at its root or in a
// directory below it (such as the .gdb directory of an unpacked zip).
// Files that do not implement io.ReaderAt are read into memory when
// opened.
func OpenFS(fsys fs.FS) (*DB, error) {
	src, err := newSource(fsys, nil)
	if err != nil {
		return nil, err
	}
	return openSource(src)
}

// Close releases the open files. Tables obtained from the DB must not be
// used afterwards.
func (db *DB) Close() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed {
		return nil
	}
	db.closed = true
	db.tables = nil
	return db.src.close()
}

func isPrivateName(name string) bool {
	l := strings.ToLower(name)
	return strings.HasPrefix(l, "gdb_") || strings.HasPrefix(l, "vat_")
}

func baseName(i int) string { return fmt.Sprintf("a%08x", i) }

func openSource(src *source) (*DB, error) {
	db := &DB{src: src, byName: map[string]*TableInfo{}, domainByName: map[string]*Domain{}, tables: map[string]*Table{}}
	sys, err := openTableFile(src, "a00000001")
	if err != nil {
		return nil, fmt.Errorf("fgdb: system catalog: %w", err)
	}
	st, err := newTable(sys)
	if err != nil {
		return nil, err
	}
	iName := st.FieldIndex("Name")
	iFmt := st.FieldIndex("FileFormat")
	if iName < 0 || iFmt < 0 || st.Fields[iName].Type != FieldString ||
		(st.Fields[iFmt].Type != FieldInt16 && st.Fields[iFmt].Type != FieldInt32) {
		return nil, fmt.Errorf("%w: system catalog has the wrong structure", ErrCorrupt)
	}
	iItems, iFC, iOC := -1, -1, -1
	nameToIdx := map[string]int{}
	for i := int64(0); i < sys.totalCount; i++ {
		blob, err := sys.readRowBlob(i)
		if err != nil {
			break
		}
		name := ""
		if blob != nil {
			row, err := st.decodeRow(i+1, blob)
			if err == nil {
				name, _ = row.Values[iName].(string)
			}
		}
		db.catalog = append(db.catalog, name)
		if name == "" {
			continue
		}
		switch name {
		case "GDB_Items":
			iItems = int(i)
		case "GDB_FeatureClasses":
			iFC = int(i)
		case "GDB_ObjectClasses":
			iOC = int(i)
		}
		nameToIdx[name] = int(i) + 1
	}

	ignored := map[int]bool{}
	switch {
	case iItems >= 0:
		err = db.openV10(iItems, nameToIdx, ignored)
	case iFC >= 0 && iOC >= 0:
		db.v9 = true
		err = db.openV9(iFC, iOC, nameToIdx, ignored)
	default:
		err = fmt.Errorf("%w: no GDB_Items nor GDB_FeatureClasses table", ErrCorrupt)
	}
	if err != nil {
		return nil, err
	}

	// Tables not referenced by the item tables, in name order (OGR walks
	// a std::map). Private ones are listed only on request.
	names := make([]string, 0, len(nameToIdx))
	for n := range nameToIdx {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if db.layerByNameFold(n) != nil {
			continue
		}
		idx := nameToIdx[n]
		if ignored[idx] || !src.exists(baseName(idx)+".gdbtable") {
			continue
		}
		ti := &TableInfo{Name: n, FileName: baseName(idx), System: isPrivateName(n), idx: idx}
		db.byName[n] = ti
		if ti.System {
			db.hidden = append(db.hidden, ti)
		} else {
			db.layers = append(db.layers, ti)
		}
	}
	return db, nil
}

func (db *DB) layerByNameFold(n string) *TableInfo {
	for _, l := range db.layers {
		if strings.EqualFold(l.Name, n) {
			return l
		}
	}
	return nil
}

// addLayer follows OGROpenFileGDBDataSource::AddLayer. Layers with a CDF
// or SDC file are listed (opening them returns ErrUnsupported).
func (db *DB) addLayer(name string, nameToIdx map[string]int, ti *TableInfo) *TableInfo {
	idx, ok := nameToIdx[name]
	if !ok || idx <= 0 {
		return nil
	}
	delete(nameToIdx, name)
	ti.Name = name
	ti.FileName = baseName(idx)
	ti.idx = idx
	ti.System = isPrivateName(name)
	ti.Compressed = db.src.exists(ti.FileName+".gdbtable.cdf") || db.src.exists(ti.FileName+".gdbtable.sdc")
	if !db.src.exists(ti.FileName + ".gdbtable") {
		return nil
	}
	db.layers = append(db.layers, ti)
	db.byName[name] = ti
	return ti
}

func (db *DB) openItemTable(i int) (*Table, error) {
	tf, err := openTableFile(db.src, baseName(i+1))
	if err != nil {
		return nil, err
	}
	return newTable(tf)
}

const relationshipTypeUUID = "{b606a7e1-fa5b-439c-849c-6e9c2481537b}"

func (db *DB) openV10(iItems int, nameToIdx map[string]int, ignored map[int]bool) error {
	it, err := db.openItemTable(iItems)
	if err != nil {
		return fmt.Errorf("fgdb: GDB_Items: %w", err)
	}
	iUUID, iType, iName := it.FieldIndex("UUID"), it.FieldIndex("Type"), it.FieldIndex("Name")
	iPath, iDef, iDoc := it.FieldIndex("Path"), it.FieldIndex("Definition"), it.FieldIndex("Documentation")
	if iUUID < 0 || iType < 0 || iName < 0 || iPath < 0 || iDef < 0 || iDoc < 0 ||
		it.Fields[iUUID].Type != FieldGlobalID || it.Fields[iType].Type != FieldGUID ||
		it.Fields[iName].Type != FieldString || it.Fields[iPath].Type != FieldString ||
		it.Fields[iDef].Type != FieldXML || it.Fields[iDoc].Type != FieldXML {
		return fmt.Errorf("%w: wrong structure for GDB_Items table", ErrCorrupt)
	}
	type item struct {
		typ, name, path, def, doc string
	}
	var items []item
	for i := int64(0); i < it.t.totalCount; i++ {
		blob, err := it.t.readRowBlob(i)
		if err != nil {
			break
		}
		if blob == nil {
			continue
		}
		row, err := it.decodeRow(i+1, blob)
		if err != nil {
			continue
		}
		s := func(j int) string { v, _ := row.Values[j].(string); return v }
		items = append(items, item{typ: s(iType), name: s(iName), path: s(iPath), def: s(iDef), doc: s(iDoc)})
	}

	// First pass: feature datasets and relationships.
	fdByPath := map[string]int{}
	var defs []string
	for _, r := range items {
		switch {
		case strings.Contains(r.def, "DEFeatureDataset"):
			if r.name != "" && r.path != "" {
				if j, ok := fdByPath[r.path]; ok {
					db.datasets[j] = FeatureDataset{Name: r.name, Path: r.path}
					defs[j] = r.def
					continue
				}
				fdByPath[r.path] = len(db.datasets)
				db.datasets = append(db.datasets, FeatureDataset{Name: r.name, Path: r.path})
				defs = append(defs, r.def)
			}
		case r.def != "" && strings.EqualFold(r.typ, relationshipTypeUUID):
			if rel := parseRelationship(r.def); rel != nil {
				db.relationships = append(db.relationships, rel)
			}
		}
	}

	// Second pass: layers, domains, rasters.
	for _, r := range items {
		switch {
		case strings.Contains(r.def, "DEFeatureClassInfo") || strings.Contains(r.def, "DETableInfo"):
			ti := &TableInfo{CatalogPath: r.path, definition: r.def, documentation: r.doc}
			fd := -1
			if pos := strings.LastIndexByte(r.path, '\\'); pos > 0 {
				if j, ok := fdByPath[r.path[:pos]]; ok {
					fd = j
					ti.FeatureDataset = db.datasets[j].Name
					ti.parentDefinition = defs[j]
				}
			}
			if db.addLayer(r.name, nameToIdx, ti) != nil && fd >= 0 {
				db.datasets[fd].Tables = append(db.datasets[fd].Tables, r.name)
			}
		case strings.Contains(r.def, "GPCodedValueDomain2") || strings.Contains(r.def, "GPRangeDomain2"):
			if d := parseDomain(r.def); d != nil {
				if _, dup := db.domainByName[d.Name]; !dup {
					db.domains = append(db.domains, d)
					db.domainByName[d.Name] = d
				}
			}
		case strings.Contains(r.def, "DERasterDataset"):
			if idx, ok := nameToIdx[r.name]; ok {
				ignored[idx] = true
				for _, p := range []string{"fras_ras_", "fras_aux_", "fras_bnd_", "fras_blk_"} {
					if idx, ok := nameToIdx[p+r.name]; ok {
						ignored[idx] = true
					}
				}
			}
		}
	}
	sort.Slice(db.domains, func(i, j int) bool { return db.domains[i].Name < db.domains[j].Name })
	sort.Slice(db.relationships, func(i, j int) bool { return db.relationships[i].Name < db.relationships[j].Name })
	return nil
}

func (db *DB) openV9(iFC, iOC int, nameToIdx map[string]int, ignored map[int]bool) error {
	oc, err := db.openItemTable(iOC)
	if err != nil {
		return fmt.Errorf("fgdb: GDB_ObjectClasses: %w", err)
	}
	iName, iCLSID := oc.FieldIndex("Name"), oc.FieldIndex("CLSID")
	if iName < 0 || iCLSID < 0 || oc.Fields[iName].Type != FieldString || oc.Fields[iCLSID].Type != FieldString {
		return fmt.Errorf("%w: wrong structure for GDB_ObjectClasses table", ErrCorrupt)
	}
	var names []string
	for i := int64(0); i < oc.t.totalCount; i++ {
		blob, err := oc.t.readRowBlob(i)
		if err != nil {
			break
		}
		if blob == nil {
			names = append(names, "")
			continue
		}
		row, err := oc.decodeRow(i+1, blob)
		if err != nil {
			names = append(names, "")
			continue
		}
		name, ok := row.Values[iName].(string)
		if !ok {
			continue
		}
		clsid, ok := row.Values[iCLSID].(string)
		if !ok {
			continue
		}
		if clsid == "{7A566981-C114-11D2-8A28-006097AFF44E}" {
			names = append(names, "")
			db.addLayer(name, nameToIdx, &TableInfo{v9NoGeometry: true})
		} else {
			names = append(names, name)
		}
	}

	fc, err := db.openItemTable(iFC)
	if err != nil {
		return fmt.Errorf("fgdb: GDB_FeatureClasses: %w", err)
	}
	iOCID, iFT, iGT := fc.FieldIndex("ObjectClassID"), fc.FieldIndex("FeatureType"), fc.FieldIndex("GeometryType")
	if iOCID < 0 || iFT < 0 || iGT < 0 || fc.Fields[iOCID].Type != FieldInt32 ||
		fc.Fields[iFT].Type != FieldInt32 || fc.Fields[iGT].Type != FieldInt32 {
		return fmt.Errorf("%w: wrong structure for GDB_FeatureClasses table", ErrCorrupt)
	}
	for i := int64(0); i < fc.t.totalCount; i++ {
		blob, err := fc.t.readRowBlob(i)
		if err != nil {
			break
		}
		if blob == nil {
			continue
		}
		row, err := fc.decodeRow(i+1, blob)
		if err != nil {
			continue
		}
		gt, ok := row.Values[iGT].(int32)
		if !ok {
			continue
		}
		id, ok := row.Values[iOCID].(int32)
		if !ok || id <= 0 || int(id) > len(names) || names[id-1] == "" {
			continue
		}
		name := names[id-1]
		if ft, _ := row.Values[iFT].(int32); ft == 14 {
			if idx, ok := nameToIdx[name]; ok {
				ignored[idx] = true
				for _, p := range []string{"fras_ras_", "fras_aux_", "fras_bnd_", "fras_blk_"} {
					if idx, ok := nameToIdx[p+name]; ok {
						ignored[idx] = true
					}
				}
			}
			continue
		}
		db.addLayer(name, nameToIdx, &TableInfo{v9GeomType: layerGeomTypeFromTable(byte(gt))})
	}
	return nil
}

func layerGeomTypeFromTable(t byte) GeomType {
	switch t {
	case tableGeomPoint:
		return GeomPoint
	case tableGeomMultiPoint:
		return GeomMultiPoint
	case tableGeomLine:
		return GeomMultiLineString
	case tableGeomPolygon:
		return GeomMultiPolygon
	}
	return GeomUnknown
}

// IsV9 reports whether the geodatabase uses the ArcGIS 9 catalog.
func (db *DB) IsV9() bool { return db.v9 }

// Tables lists the tables OGR lists by default: those of the item
// catalog in its order, then the other non private tables by name.
// Tables stored with the Compressed Data Format, which this package
// cannot read, are left out as OGR leaves them out.
func (db *DB) Tables() []TableInfo {
	out := make([]TableInfo, 0, len(db.layers))
	for _, l := range db.layers {
		if !l.Compressed {
			out = append(out, *l)
		}
	}
	return out
}

// AllTables lists every table, private ones included (as OGR does with
// LIST_ALL_TABLES=YES), and compressed ones (marked Compressed; Table
// returns an error wrapping ErrUnsupported for them).
func (db *DB) AllTables() []TableInfo {
	out := make([]TableInfo, 0, len(db.layers)+len(db.hidden))
	for _, l := range db.layers {
		out = append(out, *l)
	}
	for _, l := range db.hidden {
		out = append(out, *l)
	}
	return out
}

// FeatureDatasets lists the feature datasets with the tables they hold.
func (db *DB) FeatureDatasets() []FeatureDataset {
	out := make([]FeatureDataset, len(db.datasets))
	for i, d := range db.datasets {
		out[i] = d
		out[i].Tables = append([]string(nil), d.Tables...)
	}
	return out
}

// Domains returns the attribute domains, by name.
func (db *DB) Domains() []*Domain { return db.domains }

// Domain returns the named domain, or nil.
func (db *DB) Domain(name string) *Domain { return db.domainByName[name] }

// Relationships returns the relationship classes, by name.
func (db *DB) Relationships() []*Relationship { return db.relationships }

// ErrNoTable is returned by DB.Table for an unknown name.
var ErrNoTable = errors.New("fgdb: no such table")

// Table opens a table by name (case insensitive, private tables
// included). Tables are cached: every call with the same name returns the
// same *Table.
func (db *DB) Table(name string) (*Table, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed {
		return nil, errors.New("fgdb: database closed")
	}
	ti := db.byName[name]
	if ti == nil {
		for _, l := range append(append([]*TableInfo(nil), db.layers...), db.hidden...) {
			if strings.EqualFold(l.Name, name) {
				ti = l
				break
			}
		}
	}
	if ti == nil {
		// A table that exists in the catalog but was ignored (a raster
		// table) can still be opened by name, as OGR's GetLayerByName
		// allows.
		for i, n := range db.catalog {
			if n != "" && strings.EqualFold(n, name) && db.src.exists(baseName(i+1)+".gdbtable") {
				ti = &TableInfo{Name: n, FileName: baseName(i + 1), System: isPrivateName(n), idx: i + 1}
				break
			}
		}
	}
	if ti == nil {
		return nil, fmt.Errorf("%w: %q", ErrNoTable, name)
	}
	if t, ok := db.tables[ti.Name]; ok {
		return t, nil
	}
	t, err := db.buildTable(ti)
	if err != nil {
		return nil, fmt.Errorf("fgdb: table %s: %w", ti.Name, err)
	}
	db.tables[ti.Name] = t
	return t, nil
}
