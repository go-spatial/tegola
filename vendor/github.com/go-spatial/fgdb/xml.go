// XML definitions from GDB_Items: a small element tree with the lookup
// rules of GDAL's CPLGetXMLValue, and the parsers of domain and
// relationship definitions.
//
// The domain parser is ported from GDAL
// ogr/ogrsf_frmts/openfilegdb/filegdb_fielddomain.h (ParseXMLFieldDomainDef,
// original author Even Rouault, Copyright (c) 2021, Even Rouault), the
// relationship parser from filegdb_relationship.h (ParseXMLRelationshipDef,
// original author Nyall Dawson, Copyright (c) 2022, Nyall Dawson).
// Licensed under the MIT licence; see LICENSE.

package fgdb

import (
	"bytes"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
	"time"
)

// xnode is an XML element with namespace prefixes stripped (as
// CPLStripXMLNamespace does).
type xnode struct {
	name     string
	attrs    map[string]string
	children []*xnode
	text     strings.Builder
	hasText  bool
}

const maxXMLDepth = 256

func parseXML(s string) *xnode {
	dec := xml.NewDecoder(strings.NewReader(s))
	dec.Strict = false
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	root := &xnode{name: ""}
	stack := []*xnode{root}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		cur := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			if len(stack) > maxXMLDepth {
				return root
			}
			n := &xnode{name: t.Name.Local}
			for _, a := range t.Attr {
				if n.attrs == nil {
					n.attrs = map[string]string{}
				}
				n.attrs[strings.ToLower(a.Name.Local)] = a.Value
			}
			cur.children = append(cur.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 || cur.hasText {
				cur.text.Write(t)
				cur.hasText = true
			}
		}
	}
	return root
}

// search finds the first element with the given name, depth first (as
// CPLSearchXMLNode with "=name").
func (n *xnode) search(name string) *xnode {
	if n == nil {
		return nil
	}
	if strings.EqualFold(n.name, name) {
		return n
	}
	for _, c := range n.children {
		if r := c.search(name); r != nil {
			return r
		}
	}
	return nil
}

// child returns the first child element with that name.
func (n *xnode) child(name string) *xnode {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if strings.EqualFold(c.name, name) {
			return c
		}
	}
	return nil
}

// path follows a dotted path of child names.
func (n *xnode) path(p string) *xnode {
	for _, part := range strings.Split(p, ".") {
		n = n.child(part)
		if n == nil {
			return nil
		}
	}
	return n
}

// value returns the text of the element at path p, following
// CPLGetXMLValue: only a leaf element with text has a value; the last
// path component may also name an attribute.
func (n *xnode) value(p string) (string, bool) {
	parts := strings.Split(p, ".")
	cur := n
	for i, part := range parts {
		next := cur.child(part)
		if next == nil {
			if i == len(parts)-1 && cur != nil && cur.attrs != nil {
				if v, ok := cur.attrs[strings.ToLower(localName(part))]; ok {
					return v, true
				}
			}
			return "", false
		}
		cur = next
	}
	if len(cur.children) == 0 && cur.hasText {
		return cur.text.String(), true
	}
	return "", false
}

func localName(s string) string {
	if i := strings.IndexByte(s, ':'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func (n *xnode) str(p string) string {
	v, _ := n.value(p)
	return v
}

// cplTestBool follows CPLTestBool: false for "NO", "FALSE", "OFF", "0".
func cplTestBool(s string) bool {
	switch strings.ToUpper(s) {
	case "NO", "FALSE", "OFF", "0":
		return false
	}
	return true
}

// atoi parses a leading integer like C atoi (0 when there is none).
func atoi(s string) int64 {
	s = strings.TrimLeft(s, " \t\n\r")
	end := 0
	if end < len(s) && (s[end] == '-' || s[end] == '+') {
		end++
	}
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	v, _ := strconv.ParseInt(s[:end], 10, 64)
	return v
}

// atof parses a leading float like C atof (0 when there is none).
func atof(s string) float64 {
	s = strings.TrimSpace(s)
	for end := len(s); end > 0; end-- {
		if v, err := strconv.ParseFloat(s[:end], 64); err == nil {
			return v
		}
	}
	return 0
}

// DomainType is the kind of an attribute domain.
type DomainType int

// Domain kinds.
const (
	DomainCoded DomainType = iota
	DomainRange
)

// CodedValue is one entry of a coded value domain.
type CodedValue struct {
	Code string
	Name string
}

// Domain is an attribute domain from GDB_Items.
type Domain struct {
	Name        string
	Description string
	Type        DomainType
	// FieldType is the Esri field type name (esriFieldTypeInteger, ...).
	FieldType string
	// Coded holds the values of a coded value domain, in file order.
	Coded []CodedValue
	// Min and Max bound a range domain: int64 for integer types, float64
	// for float types, time.Time for dates, string otherwise.
	Min, Max    any
	MergePolicy string // esriMPTDefaultValue, esriMPTSumValues, esriMPTAreaWeighted
	SplitPolicy string // esriSPTDefaultValue, esriSPTDuplicate, esriSPTGeometryRatio
	Definition  string // the raw XML
}

func parseDomain(def string) *Domain {
	root := parseXML(def)
	var d *xnode
	coded, rng := false, false
	for _, c := range root.children {
		switch strings.ToLower(c.name) {
		case "domain":
			d = c
		case "codedvaluedomain", "gpcodedvaluedomain2":
			d, coded = c, true
		case "rangedomain", "gprangedomain2":
			d, rng = c, true
		}
		if d != nil {
			break
		}
	}
	if d == nil {
		return nil
	}
	typ := localName(d.str("type"))
	if typ == "CodedValueDomain" {
		coded = true
	} else if typ == "RangeDomain" {
		rng = true
	}
	out := &Domain{
		Name:        d.str("DomainName"),
		Description: d.str("Description"),
		FieldType:   d.str("FieldType"),
		MergePolicy: "esriMPTDefaultValue",
		SplitPolicy: "esriSPTDefaultValue",
		Definition:  def,
	}
	if v, ok := d.value("MergePolicy"); ok {
		out.MergePolicy = v
	}
	if v, ok := d.value("SplitPolicy"); ok {
		out.SplitPolicy = v
	}
	switch {
	case coded:
		out.Type = DomainCoded
		cv := d.child("CodedValues")
		if cv == nil {
			return nil
		}
		for _, c := range cv.children {
			if c.name == "CodedValue" {
				out.Coded = append(out.Coded, CodedValue{Code: c.str("Code"), Name: c.str("Name")})
			}
		}
	case rng:
		out.Type = DomainRange
		lo, hi := d.str("MinValue"), d.str("MaxValue")
		switch out.FieldType {
		case "esriFieldTypeSmallInteger", "esriFieldTypeInteger", "esriFieldTypeBigInteger":
			out.Min, out.Max = atoi(lo), atoi(hi)
		case "esriFieldTypeSingle", "esriFieldTypeDouble":
			out.Min, out.Max = atof(lo), atof(hi)
		case "esriFieldTypeDate", "esriFieldTypeDateOnly", "esriFieldTypeTimestampOffset":
			a, ok1 := parseXMLDateTime(lo)
			b, ok2 := parseXMLDateTime(hi)
			if !ok1 || !ok2 {
				return nil
			}
			out.Min, out.Max = a, b
		default:
			out.Min, out.Max = lo, hi
		}
	default:
		return nil
	}
	return out
}

func parseXMLDateTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Cardinality of a relationship class.
type Cardinality int

// Relationship cardinalities.
const (
	OneToOne Cardinality = iota
	OneToMany
	ManyToMany
)

func (c Cardinality) String() string {
	switch c {
	case OneToOne:
		return "OneToOne"
	case ManyToMany:
		return "ManyToMany"
	}
	return "OneToMany"
}

// Relationship is a relationship class, reported as OGR reports it.
type Relationship struct {
	Name string
	// LeftTable is the origin table, RightTable the destination.
	LeftTable, RightTable string
	Cardinality           Cardinality
	// MappingTable is set for many to many relationships (OGR assumes it
	// is named after the relationship).
	MappingTable string
	// Key fields: the origin primary keys (Left), the destination keys
	// (Right: origin foreign keys for one to one and one to many, else
	// destination primary keys), and for many to many the mapping table
	// keys.
	LeftFields, RightFields               []string
	LeftMappingFields, RightMappingFields []string
	ForwardPathLabel, BackwardPathLabel   string
	Composite                             bool   // false: association
	RelatedTableType                      string // "media" for attachments, else "features"
	Definition                            string
}

func parseRelationship(def string) *Relationship {
	root := parseXML(def)
	var r *xnode
	for _, c := range root.children {
		if strings.EqualFold(c.name, "DERelationshipClassInfo") {
			r = c
			break
		}
	}
	if r == nil {
		return nil
	}
	origin, ok := r.value("OriginClassNames.Name")
	if !ok {
		return nil
	}
	dest, ok := r.value("DestinationClassNames.Name")
	if !ok {
		return nil
	}
	out := &Relationship{Name: r.str("Name"), LeftTable: origin, RightTable: dest, Definition: def}
	switch strings.ToLower(r.str("Cardinality")) {
	case "esrirelcardinalityonetoone":
		out.Cardinality = OneToOne
	case "esrirelcardinalityonetomany":
		out.Cardinality = OneToMany
	case "esrirelcardinalitymanytomany":
		out.Cardinality = ManyToMany
		out.MappingTable = out.Name
	default:
		return nil
	}
	ok2 := r.child("OriginClassKeys")
	if ok2 == nil {
		return nil
	}
	for _, k := range ok2.children {
		if k.name != "RelationshipClassKey" {
			continue
		}
		name := k.str("ObjectKeyName")
		switch strings.ToLower(k.str("KeyRole")) {
		case "esrirelkeyroleoriginprimary":
			out.LeftFields = append(out.LeftFields, name)
		case "esrirelkeyroleoriginforeign":
			if out.Cardinality == ManyToMany {
				out.LeftMappingFields = append(out.LeftMappingFields, name)
			} else {
				out.RightFields = append(out.RightFields, name)
			}
		default:
			return nil
		}
	}
	if dk := r.child("DestinationClassKeys"); dk != nil {
		for _, k := range dk.children {
			if k.name != "RelationshipClassKey" {
				continue
			}
			name := k.str("ObjectKeyName")
			switch strings.ToLower(k.str("KeyRole")) {
			case "esrirelkeyroledestinationprimary":
				out.RightFields = append(out.RightFields, name)
			case "esrirelkeyroledestinationforeign":
				out.RightMappingFields = append(out.RightMappingFields, name)
			default:
				return nil
			}
		}
	}
	out.ForwardPathLabel = r.str("ForwardPathLabel")
	out.BackwardPathLabel = r.str("BackwardPathLabel")
	out.Composite = strings.EqualFold(r.str("IsComposite"), "true")
	out.RelatedTableType = "features"
	if strings.EqualFold(r.str("IsAttachmentRelationship"), "true") {
		out.RelatedTableType = "media"
	}
	return out
}

// geomTypeFromESRI maps an XML ShapeType to the layer type OGR uses
// (FileGDBOGRGeometryConverter::GetGeometryTypeFromESRI).
func geomTypeFromESRI(s string) GeomType {
	switch s {
	case "esriGeometryPoint":
		return GeomPoint
	case "esriGeometryMultipoint":
		return GeomMultiPoint
	case "esriGeometryLine", "esriGeometryPolyline":
		return GeomMultiLineString
	case "esriGeometryPolygon":
		return GeomMultiPolygon
	}
	return GeomUnknown
}
