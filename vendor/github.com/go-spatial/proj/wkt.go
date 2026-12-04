// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package proj

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/go-spatial/proj/internal/registry"
	"github.com/go-spatial/proj/support"
)

// wktNode is one keyword of a WKT tree: KEYWORD[arg, arg, ...]. An
// argument is a quoted string, a number or bare word (kept as text), or a
// child node.
type wktNode struct {
	key  string
	args []wktArg
}

type wktArg struct {
	text   string
	quoted bool
	node   *wktNode
}

var wktRoots = []string{"PROJCS", "GEOGCS", "COMPD_CS", "GEOCCS", "VERT_CS", "LOCAL_CS",
	"PROJCRS", "GEOGCRS", "GEODCRS", "BOUNDCRS", "COMPOUNDCRS", "PROJECTEDCRS", "GEOGRAPHICCRS"}

func isWKT(s string) bool {
	u := strings.ToUpper(s)
	for _, r := range wktRoots {
		if strings.HasPrefix(u, r) {
			rest := strings.TrimSpace(u[len(r):])
			if strings.HasPrefix(rest, "[") || strings.HasPrefix(rest, "(") {
				return true
			}
		}
	}
	return false
}

// parseWKT reads a WKT string into a tree.
func parseWKT(s string) (*wktNode, error) {
	p := &wktParser{s: s}
	n, err := p.node()
	if err != nil {
		return nil, err
	}
	p.space()
	if p.i != len(p.s) {
		return nil, fmt.Errorf("proj: WKT: unexpected text at offset %d", p.i)
	}
	return n, nil
}

type wktParser struct {
	s string
	i int
}

func (p *wktParser) space() {
	for p.i < len(p.s) && strings.IndexByte(" \t\r\n", p.s[p.i]) >= 0 {
		p.i++
	}
}

func (p *wktParser) word() string {
	p.space()
	j := p.i
	for p.i < len(p.s) && strings.IndexByte("[](),\" \t\r\n", p.s[p.i]) < 0 {
		p.i++
	}
	return p.s[j:p.i]
}

func (p *wktParser) node() (*wktNode, error) {
	key := p.word()
	if key == "" {
		return nil, fmt.Errorf("proj: WKT: keyword expected at offset %d", p.i)
	}
	n := &wktNode{key: strings.ToUpper(key)}
	p.space()
	if p.i >= len(p.s) || (p.s[p.i] != '[' && p.s[p.i] != '(') {
		return n, nil // bare keyword, e.g. an axis direction
	}
	closer := byte(']')
	if p.s[p.i] == '(' {
		closer = ')'
	}
	p.i++
	for {
		p.space()
		if p.i >= len(p.s) {
			return nil, errors.New("proj: WKT: unterminated")
		}
		switch c := p.s[p.i]; {
		case c == '"':
			p.i++
			var b strings.Builder
			for {
				if p.i >= len(p.s) {
					return nil, errors.New("proj: WKT: unterminated string")
				}
				if p.s[p.i] == '"' {
					if p.i+1 < len(p.s) && p.s[p.i+1] == '"' {
						b.WriteByte('"')
						p.i += 2
						continue
					}
					p.i++
					break
				}
				b.WriteByte(p.s[p.i])
				p.i++
			}
			n.args = append(n.args, wktArg{text: b.String(), quoted: true})
		case c == '-' || c == '+' || c == '.' || (c >= '0' && c <= '9'):
			n.args = append(n.args, wktArg{text: p.word()})
		default:
			save := p.i
			w := p.word()
			p.space()
			if p.i < len(p.s) && (p.s[p.i] == '[' || p.s[p.i] == '(') {
				p.i = save
				child, err := p.node()
				if err != nil {
					return nil, err
				}
				n.args = append(n.args, wktArg{node: child})
			} else {
				if w == "" {
					return nil, fmt.Errorf("proj: WKT: unexpected %q at offset %d", c, p.i)
				}
				n.args = append(n.args, wktArg{text: w})
			}
		}
		p.space()
		if p.i >= len(p.s) {
			return nil, errors.New("proj: WKT: unterminated")
		}
		if p.s[p.i] == ',' {
			p.i++
			continue
		}
		if p.s[p.i] == closer {
			p.i++
			return n, nil
		}
		return nil, fmt.Errorf("proj: WKT: unexpected %q at offset %d", p.s[p.i], p.i)
	}
}

// child returns the first child node with the key.
func (n *wktNode) child(key string) *wktNode {
	for _, a := range n.args {
		if a.node != nil && a.node.key == key {
			return a.node
		}
	}
	return nil
}

func (n *wktNode) children(key string) []*wktNode {
	var l []*wktNode
	for _, a := range n.args {
		if a.node != nil && a.node.key == key {
			l = append(l, a.node)
		}
	}
	return l
}

// str returns argument i as text.
func (n *wktNode) str(i int) string {
	if n == nil || i >= len(n.args) || n.args[i].node != nil {
		return ""
	}
	return n.args[i].text
}

// num returns argument i as a number.
func (n *wktNode) num(i int) (float64, bool) {
	s := n.str(i)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}

// authority returns the AUTHORITY (WKT1) or ID (WKT2) of the node.
func (n *wktNode) authority() (string, int, bool) {
	for _, k := range []string{"AUTHORITY", "ID"} {
		if a := n.child(k); a != nil {
			code, err := strconv.Atoi(strings.TrimSpace(a.str(1)))
			if err == nil {
				return strings.ToUpper(a.str(0)), code, true
			}
		}
	}
	return "", 0, false
}

// FromWKT returns the CRS described by WKT1, in the OGC or the Esri
// flavour. A PROJCS or GEOGCS carrying an EPSG or ESRI AUTHORITY is taken
// from the registry; otherwise the CRS is built from the WKT's
// parameters. When the datum has no TOWGS84, its shift is taken from the
// registry by datum name (EPSG names and Esri D_ names are both
// recognised). WKT2 is accepted only when it carries an authority ID.
func FromWKT(s string) (*CRS, error) {
	root, err := parseWKT(strings.TrimSpace(s))
	if err != nil {
		return nil, err
	}
	switch root.key {
	case "COMPD_CS", "COMPOUNDCRS":
		// use the horizontal part
		for _, a := range root.args {
			if a.node != nil && (a.node.key == "PROJCS" || a.node.key == "GEOGCS" ||
				a.node.key == "PROJCRS" || a.node.key == "GEOGCRS") {
				return fromWKTNode(a.node)
			}
		}
		return nil, fmt.Errorf("%w: compound WKT without a horizontal CRS", ErrUnsupportedCRS)
	}
	return fromWKTNode(root)
}

func fromWKTNode(n *wktNode) (*CRS, error) {
	if auth, code, ok := n.authority(); ok && (auth == "EPSG" || auth == "ESRI") {
		if e, ok := registry.LookupInt(auth, code); ok {
			return fromEntry(e)
		}
	}
	switch n.key {
	case "PROJCS":
		c, err := projcsToCRS(n)
		if err != nil {
			// an Esri WKT whose name the registry knows
			if l := registry.ByName(n.str(0)); len(l) > 0 && l[0].Kind == registry.Projected {
				return fromEntry(l[0])
			}
			return nil, err
		}
		return c, nil
	case "GEOGCS":
		def, entry, err := geogcsProj(n)
		if err != nil {
			return nil, err
		}
		return finishWKT(n.str(0), "+proj=longlat"+def+" +no_defs", entry)
	}
	return nil, fmt.Errorf("%w: WKT %s without an EPSG or ESRI identifier", ErrUnsupportedCRS, n.key)
}

func finishWKT(name, def string, datumEntry *registry.Entry) (*CRS, error) {
	c, err := newCRS(def)
	if err != nil {
		return nil, err
	}
	c.name = name
	if datumEntry != nil {
		c.setDatumFrom(datumEntry, "datum taken from "+datumEntry.ID())
	}
	return c, nil
}

// geogcsProj returns the PROJ terms (with a leading space) for the
// ellipsoid, prime meridian and datum shift of a GEOGCS, and the
// registry entry the shift came from, if any.
func geogcsProj(g *wktNode) (string, *registry.Entry, error) {
	d := g.child("DATUM")
	if d == nil {
		return "", nil, errors.New("proj: WKT: GEOGCS without DATUM")
	}
	sph := d.child("SPHEROID")
	if sph == nil {
		sph = d.child("ELLIPSOID")
	}
	a, ok1 := sph.num(1)
	rf, ok2 := sph.num(2)
	if sph == nil || !ok1 || !ok2 || a <= 0 {
		return "", nil, errors.New("proj: WKT: bad SPHEROID")
	}
	var b strings.Builder
	if rf == 0 {
		fmt.Fprintf(&b, " +R=%s", fnum(a))
	} else {
		fmt.Fprintf(&b, " +a=%s +rf=%s", fnum(a), fnum(rf))
	}

	if pm := g.child("PRIMEM"); pm != nil {
		name := strings.ToLower(pm.str(0))
		if _, ok := support.MeridiansTable[name]; ok && name != "greenwich" {
			fmt.Fprintf(&b, " +pm=%s", name)
		} else if v, ok := pm.num(1); ok && v != 0 {
			// GDAL and Esri write the prime meridian in degrees
			// whatever the GEOGCS unit
			fmt.Fprintf(&b, " +pm=%s", fnum(v))
		}
	}

	var entry *registry.Entry
	if t := d.child("TOWGS84"); t != nil {
		var vals []string
		for i := range t.args {
			if v, ok := t.num(i); ok {
				vals = append(vals, fnum(v))
			}
		}
		if len(vals) == 7 && vals[3] == "0" && vals[4] == "0" && vals[5] == "0" && vals[6] == "0" {
			vals = vals[:3]
		}
		if len(vals) == 3 || len(vals) == 7 {
			b.WriteString(" +towgs84=" + strings.Join(vals, ","))
		}
		return b.String(), nil, nil
	}
	// no TOWGS84: take the datum's shift from the registry
	if auth, code, ok := g.authority(); ok {
		if e, ok := registry.LookupInt(auth, code); ok && e.Kind != registry.Projected {
			entry = e
		}
	}
	if entry == nil {
		if l := registry.ByDatum(d.str(0)); len(l) > 0 {
			entry = l[0]
		}
	}
	if entry != nil {
		if t := projTerm(entry.Proj, "towgs84"); t != "" {
			b.WriteString(" +towgs84=" + t)
		} else if projTerm(entry.Proj, "nadgrids") == "@null" {
			b.WriteString(" +nadgrids=@null")
		} else if _, ok := entry.ToWGS84(); !ok {
			entry = nil
		}
	}
	return b.String(), entry, nil
}

// angularUnit returns the size of the GEOGCS angular unit in degrees.
func angularUnit(g *wktNode) float64 {
	if u := g.child("UNIT"); u != nil {
		if v, ok := u.num(1); ok && v > 0 {
			deg := v * 180 / math.Pi
			if math.Abs(deg-1) < 1e-9 {
				return 1
			}
			return deg
		}
	}
	return 1
}

// projTerm returns the value of +key= in a PROJ string.
func projTerm(def, key string) string {
	for _, f := range strings.Fields(def) {
		if strings.HasPrefix(f, "+"+key+"=") {
			return f[len(key)+2:]
		}
	}
	return ""
}

func fnum(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

// wktMethod maps a WKT1 projection method to a PROJ operation. params
// maps a normalized WKT parameter name to a PROJ key; extra is appended.
type wktMethod struct {
	proj  string
	extra string
}

// methods, keyed by normalized name (see wktKey); OGC and Esri spellings
var wktMethods = map[string]wktMethod{
	"transverse_mercator":                            {"tmerc", ""},
	"gauss_kruger":                                   {"tmerc", ""},
	"transverse_mercator_south_orientated":           {"tmerc", " +axis=wsu"},
	"lambert_conformal_conic_1sp":                    {"lcc", ""},
	"lambert_conformal_conic_2sp":                    {"lcc", ""},
	"lambert_conformal_conic":                        {"lcc", ""},
	"lambert_conformal_conic_2sp_belgium":            {"lcc", ""},
	"mercator_1sp":                                   {"merc", ""},
	"mercator_2sp":                                   {"merc", ""},
	"mercator":                                       {"merc", ""},
	"mercator_auxiliary_sphere":                      {"merc", ""},
	"popular_visualisation_pseudo_mercator":          {"merc", ""},
	"albers_conic_equal_area":                        {"aea", ""},
	"albers":                                         {"aea", ""},
	"polar_stereographic":                            {"stere", ""},
	"stereographic_north_pole":                       {"stere", " +lat_0=90"},
	"stereographic_south_pole":                       {"stere", " +lat_0=-90"},
	"oblique_stereographic":                          {"sterea", ""},
	"double_stereographic":                           {"sterea", ""},
	"stereographic":                                  {"stere", ""},
	"hotine_oblique_mercator":                        {"omerc", " +no_uoff"},
	"hotine_oblique_mercator_azimuth_natural_origin": {"omerc", " +no_uoff"},
	"oblique_mercator":                               {"omerc", ""},
	"hotine_oblique_mercator_azimuth_center":         {"omerc", ""},
	"lambert_azimuthal_equal_area":                   {"laea", ""},
	"cassini_soldner":                                {"cass", ""},
	"cassini":                                        {"cass", ""},
	"polyconic":                                      {"poly", ""},
	"equidistant_conic":                              {"eqdc", ""},
	"cylindrical_equal_area":                         {"cea", ""},
	"behrmann":                                       {"cea", " +lat_ts=30"},
	"krovak":                                         {"krovak", ""},
	"new_zealand_map_grid":                           {"nzmg", ""},
	"swiss_oblique_cylindrical":                      {"somerc", ""},
	"equirectangular":                                {"eqc", ""},
	"equidistant_cylindrical":                        {"eqc", ""},
	"plate_carree":                                   {"eqc", ""},
	"azimuthal_equidistant":                          {"aeqd", ""},
	"orthographic":                                   {"ortho", ""},
	"equal_earth":                                    {"eqearth", ""},
}

// parameters: normalized WKT name to PROJ key and kind ('a' angle in the
// GEOGCS unit, 'l' length in the PROJCS unit, 's' plain number)
var wktParams = map[string]struct {
	key  string
	kind byte
}{
	"central_meridian":               {"lon_0", 'a'},
	"longitude_of_origin":            {"lon_0", 'a'},
	"longitude_of_natural_origin":    {"lon_0", 'a'},
	"longitude_of_center":            {"lon_0", 'a'},
	"longitude_of_centre":            {"lon_0", 'a'},
	"latitude_of_origin":             {"lat_0", 'a'},
	"latitude_of_natural_origin":     {"lat_0", 'a'},
	"latitude_of_center":             {"lat_0", 'a'},
	"latitude_of_centre":             {"lat_0", 'a'},
	"standard_parallel_1":            {"lat_1", 'a'},
	"standard_parallel_2":            {"lat_2", 'a'},
	"scale_factor":                   {"k_0", 's'},
	"scale_factor_at_natural_origin": {"k_0", 's'},
	"false_easting":                  {"x_0", 'l'},
	"false_northing":                 {"y_0", 'l'},
	"azimuth":                        {"alpha", 'a'},
	"rectified_grid_angle":           {"gamma", 'a'},
}

// wktKey normalizes a WKT method or parameter name.
func wktKey(s string) string { return registry.NormalizeName(s) }

// projcsToCRS builds a CRS from a WKT1 PROJCS.
func projcsToCRS(n *wktNode) (*CRS, error) {
	g := n.child("GEOGCS")
	if g == nil {
		return nil, errors.New("proj: WKT: PROJCS without GEOGCS")
	}
	geo, entry, err := geogcsProj(g)
	if err != nil {
		return nil, err
	}
	pnode := n.child("PROJECTION")
	if pnode == nil {
		return nil, errors.New("proj: WKT: PROJCS without PROJECTION")
	}
	mname := wktKey(pnode.str(0))
	m, ok := wktMethods[mname]
	if !ok {
		return nil, fmt.Errorf("%w: WKT projection method %q", ErrUnsupportedCRS, pnode.str(0))
	}

	toMeter := 1.0
	if u := n.child("UNIT"); u != nil {
		if v, ok := u.num(1); ok && v > 0 {
			toMeter = v
		}
	}
	unit := angularUnit(g)

	vals := map[string]float64{}
	raw := map[string]float64{}
	for _, p := range n.children("PARAMETER") {
		v, ok := p.num(1)
		if !ok {
			continue
		}
		k := wktKey(p.str(0))
		raw[k] = v
		d, ok := wktParams[k]
		if !ok {
			continue
		}
		switch d.kind {
		case 'a':
			v *= unit
		case 'l':
			v *= toMeter
		}
		if _, dup := vals[d.key]; !dup {
			vals[d.key] = v
		}
	}

	var b strings.Builder
	b.WriteString("+proj=" + m.proj)
	switch mname {
	case "lambert_conformal_conic_1sp":
		vals["lat_1"] = vals["lat_0"]
	case "lambert_conformal_conic":
		// Esri: one standard parallel and a scale factor is the 1SP form
		if _, ok := vals["lat_2"]; !ok {
			if _, ok := vals["lat_1"]; ok {
				vals["lat_2"] = vals["lat_1"]
			}
		}
	case "mercator_2sp", "mercator", "cylindrical_equal_area", "equirectangular",
		"equidistant_cylindrical", "plate_carree":
		if v, ok := vals["lat_1"]; ok {
			vals["lat_ts"] = v
			delete(vals, "lat_1")
		}
	case "polar_stereographic":
		// OGC: latitude_of_origin is the latitude of true scale
		if v, ok := vals["lat_0"]; ok {
			vals["lat_ts"] = v
			vals["lat_0"] = math.Copysign(90, v)
		}
	case "stereographic_north_pole", "stereographic_south_pole":
		if v, ok := vals["lat_1"]; ok {
			vals["lat_ts"] = v
			delete(vals, "lat_1")
		}
		delete(vals, "lat_0")
	case "hotine_oblique_mercator", "oblique_mercator",
		"hotine_oblique_mercator_azimuth_natural_origin", "hotine_oblique_mercator_azimuth_center":
		if v, ok := vals["lon_0"]; ok {
			vals["lonc"] = v
			delete(vals, "lon_0")
		}
	case "krovak":
		// Esri: X_Scale -1 and XY_Plane_Rotation 90 give easting and
		// northing (EPSG:5514); X_Scale 1 and rotation 0 the
		// south-west orientation (EPSG:5513)
		if xs, ok := raw["x_scale"]; ok && xs > 0 {
			m.extra += " +axis=swu"
		}
		if _, ok := vals["k_0"]; ok {
			vals["k"] = vals["k_0"]
			delete(vals, "k_0")
		}
	}
	order := []string{"lat_0", "lat_1", "lat_2", "lat_ts", "lonc", "lon_0", "alpha", "gamma", "k_0", "k", "x_0", "y_0"}
	for _, k := range order {
		if v, ok := vals[k]; ok {
			fmt.Fprintf(&b, " +%s=%s", k, fnum(v))
		}
	}
	b.WriteString(m.extra)
	if mname == "mercator_auxiliary_sphere" || mname == "popular_visualisation_pseudo_mercator" {
		// Web Mercator: spherical formulas on the major axis, geographic
		// coordinates taken as WGS 84
		sph := g.child("DATUM").child("SPHEROID")
		a, _ := sph.num(1)
		fmt.Fprintf(&b, " +a=%s +b=%s +nadgrids=@null", fnum(a), fnum(a))
		entry = nil
	} else {
		b.WriteString(geo)
	}
	if toMeter != 1 {
		fmt.Fprintf(&b, " +to_meter=%s", fnum(toMeter))
	}
	b.WriteString(" +no_defs")
	return finishWKT(n.str(0), b.String(), entry)
}
