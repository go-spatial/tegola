// Layer definitions: geometry type, spatial reference, field defaults and
// domains from the XML definition, subtypes.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/ogropenfilegdblayer.cpp
// (BuildGeometryColumnGDBv10, TryToDetectMultiPatchKind,
// BuildLayerDefinition) and ogropenfilegdbdatasource.cpp (BuildSRS).
// Original author: Even Rouault.
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// newTable wraps a table file without any XML definition.
func newTable(tf *tableFile) (*Table, error) {
	t := &Table{t: tf, Fields: tf.fields, OIDField: tf.oidField, GeomField: tf.geomField, AreaField: -1, LengthField: -1}
	if t.GeomField >= 0 {
		t.dec = newGeomDecoder(t.Fields[t.GeomField].Geom)
	}
	return t, nil
}

func (db *DB) buildTable(ti *TableInfo) (*Table, error) {
	tf, err := openTableFile(db.src, ti.FileName)
	if err != nil {
		return nil, err
	}
	t, err := newTable(tf)
	if err != nil {
		return nil, err
	}
	t.Info = *ti
	t.db = db
	t.GeometryType = GeomUnknown

	var info *xnode
	if ti.definition != "" {
		root := parseXML(ti.definition)
		info = root.search("DEFeatureClassInfo")
		if info == nil {
			info = root.search("DETableInfo")
		}
		if info != nil {
			t.Definition = ti.definition
		}
	}
	t.Documentation = ti.documentation

	xmlGeom := false
	if info != nil {
		t.AliasName = info.str("AliasName")
		t.TimeInUTC = cplTestBool(defaultStr(info, "IsTimeInUTC", "false"))
		shapeType, ok1 := info.value("ShapeType")
		shapeField, ok2 := info.value("ShapeFieldName")
		if ok1 && ok2 {
			xmlGeom = true
			t.GeometryType = geomTypeFromESRI(shapeType)
			if shapeType == "esriGeometryMultiPatch" && t.GeomField >= 0 {
				t.detectMultiPatchKind()
			}
			t.HasZ = cplTestBool(defaultStr(info, "HasZ", "NO"))
			t.HasM = cplTestBool(defaultStr(info, "HasM", "NO"))
			t.ShapeFieldName = shapeField
			if fi := findFieldInfo(info, shapeField); fi != nil {
				t.GeomNullable = cplTestBool(defaultStr(fi, "IsNullable", "TRUE"))
			} else {
				t.GeomNullable = true
			}
			var parent *SRS
			if ti.parentDefinition != "" {
				if fd := parseXML(ti.parentDefinition).search("DEFeatureDataset"); fd != nil {
					parent = buildSRS(fd)
				}
			}
			t.SRS = buildSRS(info)
			if parent != nil {
				t.SRS = parent
			}
		} else {
			t.GeometryType = GeomNone
		}
	}
	if t.GeomField >= 0 && (t.Definition == "" || !xmlGeom) {
		// The ArcGIS 9 case: everything from the .gdbtable.
		t.GeometryType = layerGeomTypeFromTable(tf.geomType)
		if tf.geomType == tableGeomMultiPatch {
			t.detectMultiPatchKind()
		}
		t.HasZ, t.HasM = tf.hasZ, tf.hasM
		gf := t.Fields[t.GeomField]
		t.ShapeFieldName = gf.Name
		t.GeomNullable = gf.Nullable
		if wkt := gf.Geom.WKT; wkt != "" && wkt[0] != '{' {
			t.SRS = srsFromWKT(wkt)
		}
	} else if t.Definition == "" && t.GeomField < 0 {
		t.GeometryType = GeomNone
	}

	var fieldInfos *xnode
	areaField, lengthField := "", ""
	if info != nil {
		fieldInfos = info.child("GPFieldInfoExs")
		areaField = info.str("AreaFieldName")
		lengthField = info.str("LengthFieldName")
		t.Info.CatalogPath = info.str("CatalogPath")
	}

	// Copy the fields so that per table settings from the XML do not
	// alter the table file's own descriptions.
	fields := make([]*Field, len(t.Fields))
	for i, f := range t.Fields {
		c := *f
		fields[i] = &c
	}
	t.Fields = fields
	for i, f := range t.Fields {
		if i == t.GeomField || i == t.OIDField {
			continue
		}
		var fi *xnode
		if fieldInfos != nil {
			fi = findFieldInfo(info, f.Name)
		}
		if fi != nil && f.Type == FieldDateTime && strings.EqualFold(fi.str("HighPrecision"), "true") {
			f.HighPrecision = true
		}
		f.DefaultString = ogrDefault(f, fi)
		if fi != nil {
			f.Domain = fi.str("DomainName")
		}
		real := f.Type == FieldFloat32 || f.Type == FieldFloat64
		if areaField != "" && areaField == f.Name && real {
			f.DefaultString = "FILEGEODATABASE_SHAPE_AREA"
			t.AreaField = i
		} else if lengthField != "" && lengthField == f.Name && real {
			f.DefaultString = "FILEGEODATABASE_SHAPE_LENGTH"
			t.LengthField = i
		}
	}
	if t.GeomField >= 0 {
		// The decoder must see the same geometry header.
		t.dec = newGeomDecoder(t.Fields[t.GeomField].Geom)
	}

	if info != nil {
		t.parseSubtypes(info)
	}
	return t, nil
}

func defaultStr(n *xnode, p, def string) string {
	if v, ok := n.value(p); ok {
		return v
	}
	return def
}

func findFieldInfo(info *xnode, name string) *xnode {
	fis := info.child("GPFieldInfoExs")
	if fis == nil {
		return nil
	}
	for _, c := range fis.children {
		if strings.EqualFold(c.name, "GPFieldInfoEx") && strings.EqualFold(c.str("Name"), name) {
			return c
		}
	}
	return nil
}

// ogrFieldIsString reports whether OGR maps the field to a string.
func ogrFieldIsString(f *Field) bool {
	switch f.Type {
	case FieldString, FieldGUID, FieldGlobalID, FieldXML:
		return true
	case FieldRaster:
		return f.RasterKind == RasterExternal
	}
	return false
}

// ogrDefault computes the default value string OGR reports.
func ogrDefault(f *Field, fi *xnode) string {
	if f.Default == nil {
		return ""
	}
	if ogrFieldIsString(f) {
		s, ok := f.Default.(string)
		if !ok {
			return ""
		}
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	switch f.Type {
	case FieldInt16, FieldInt32, FieldInt64, FieldFloat32, FieldFloat64:
		if fi == nil {
			return ""
		}
		for _, k := range []string{"DefaultValueNumeric", "DefaultValue", "DefaultValueInteger"} {
			if v, ok := fi.value(k); ok {
				return v
			}
		}
		return ""
	case FieldDateTime:
		d, ok := f.Default.(time.Time)
		if !ok {
			return ""
		}
		return fmt.Sprintf("'%04d/%02d/%02d %02d:%02d:%02d'", d.Year(), int(d.Month()), d.Day(), d.Hour(), d.Minute(), d.Second())
	case FieldDateTimeWithOffset:
		d, ok := f.Default.(time.Time)
		if !ok {
			return ""
		}
		_, off := d.Zone()
		sign := byte('+')
		if off < 0 {
			sign = '-'
			off = -off
		}
		sec := float64(d.Second()) + float64(d.Nanosecond())/1e9
		return fmt.Sprintf("'%04d/%02d/%02d %02d:%02d:%06.3f%c%02d:%02d'", d.Year(), int(d.Month()), d.Day(), d.Hour(), d.Minute(), sec, sign, off/3600, (off%3600)/60)
	case FieldDate:
		d, ok := f.Default.(time.Time)
		if !ok {
			return ""
		}
		return fmt.Sprintf("'%04d/%02d/%02d'", d.Year(), int(d.Month()), d.Day())
	case FieldTime:
		d, ok := f.Default.(time.Time)
		if !ok {
			return ""
		}
		return fmt.Sprintf("'%02d:%02d:%02d'", d.Hour(), d.Minute(), d.Second())
	}
	return ""
}

// detectMultiPatchKind follows TryToDetectMultiPatchKind: when the first
// and last rows have the same geometry type, it becomes the layer type.
func (t *Table) detectMultiPatchKind() {
	tf := t.t
	if tf.totalCount == 0 {
		return
	}
	first := int64(-1)
	var g1 *Geometry
	for i := int64(0); i < tf.totalCount; i++ {
		i = tf.nextBlockRow(i)
		if i >= tf.totalCount {
			return
		}
		blob, err := tf.readRowBlob(i)
		if err != nil {
			return
		}
		if blob != nil {
			first = i
			row, err := t.decodeRow(i+1, blob)
			if err != nil {
				return
			}
			g1 = row.Geometry(t)
			break
		}
	}
	if first < 0 || g1 == nil {
		return
	}
	last := tf.totalCount - 1
	for last > first {
		off, _, err := tf.rowOffset(last)
		if err != nil {
			return
		}
		if off != 0 {
			break
		}
		last--
	}
	if last <= first {
		return
	}
	blob, err := tf.readRowBlob(last)
	if err != nil || blob == nil {
		return
	}
	row, err := t.decodeRow(last+1, blob)
	if err != nil {
		return
	}
	g2 := row.Geometry(t)
	if g2 == nil {
		t.GeometryType = g1.Type
		return
	}
	if g1.Type == g2.Type && g1.HasZ == g2.HasZ && g1.HasM == g2.HasM {
		t.GeometryType = g1.Type
	}
}

// buildSRS reads the SpatialReference of a DEFeatureClassInfo or
// DEFeatureDataset element.
func buildSRS(info *xnode) *SRS {
	sr := info.child("SpatialReference")
	if sr == nil {
		return nil
	}
	s := &SRS{
		WKID:          int(atoi(sr.str("WKID"))),
		LatestWKID:    int(atoi(sr.str("LatestWKID"))),
		VCSWKID:       int(atoi(sr.str("VCSWKID"))),
		LatestVCSWKID: int(atoi(sr.str("LatestVCSWKID"))),
	}
	s.WKT, _ = sr.value("WKT")
	if s.WKT != "" && s.WKT[0] == '{' {
		s.WKT = ""
	}
	code := s.LatestWKID
	if code <= 0 {
		code = s.WKID
	}
	if code > 0 {
		s.Code = code
		s.Authority = "EPSG"
		if code > 32767 {
			s.Authority = "ESRI"
		}
	} else if s.WKT != "" {
		auth, c := authorityFromWKT(s.WKT)
		s.Authority, s.Code = auth, c
	}
	if s.WKT == "" && s.Code == 0 {
		return nil
	}
	return s
}

func srsFromWKT(wkt string) *SRS {
	s := &SRS{WKT: wkt}
	s.Authority, s.Code = authorityFromWKT(wkt)
	return s
}

// authorityFromWKT returns the last AUTHORITY["EPSG",code] or the
// trailing ESRI WKT identifier, if any. OGR identifies a WKT without one
// through the PROJ database, which is not available here.
func authorityFromWKT(wkt string) (string, int) {
	i := strings.LastIndex(wkt, "AUTHORITY[")
	if i < 0 {
		// The two systems found most often without an identifier.
		const wgs84 = `GEOGCS["GCS_WGS_1984",DATUM["D_WGS_1984",SPHEROID["WGS_1984",6378137.0,298.257223563]],PRIMEM["Greenwich",0.0],UNIT["Degree",`
		switch {
		case strings.HasPrefix(wkt, wgs84) && strings.HasSuffix(wkt, "]]"):
			// The degree is written with 15 to 17 digits.
			u, err := strconv.ParseFloat(wkt[len(wgs84):len(wkt)-2], 64)
			if err == nil && math.Abs(u-math.Pi/180) < 1e-15 {
				return "EPSG", 4326
			}
		case strings.HasPrefix(wkt, `PROJCS["WGS_1984_Web_Mercator_Auxiliary_Sphere"`):
			return "EPSG", 3857
		}
		return "", 0
	}
	rest := wkt[i+len("AUTHORITY["):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return "", 0
	}
	parts := strings.Split(rest[:end], ",")
	if len(parts) != 2 {
		return "", 0
	}
	auth := strings.Trim(parts[0], `" `)
	code, err := strconv.Atoi(strings.Trim(parts[1], `" `))
	if err != nil {
		return "", 0
	}
	return auth, code
}

// parseSubtypes reads SubtypeFieldName, DefaultSubtypeCode and Subtypes.
func (t *Table) parseSubtypes(info *xnode) {
	t.SubtypeField = info.str("SubtypeFieldName")
	t.DefaultSubtype = int(atoi(info.str("DefaultSubtypeCode")))
	st := info.child("Subtypes")
	if st == nil {
		return
	}
	for _, c := range st.children {
		if !strings.EqualFold(c.name, "Subtype") {
			continue
		}
		s := Subtype{Name: c.str("SubtypeName"), Code: int(atoi(c.str("SubtypeCode")))}
		if fis := c.child("FieldInfos"); fis != nil {
			for _, fi := range fis.children {
				if !strings.EqualFold(fi.name, "SubtypeFieldInfo") {
					continue
				}
				s.Fields = append(s.Fields, SubtypeField{
					FieldName:    fi.str("FieldName"),
					DomainName:   fi.str("DomainName"),
					DefaultValue: fi.str("DefaultValue"),
				})
			}
		}
		t.Subtypes = append(t.Subtypes, s)
	}
}
