package sqltype

import (
	"reflect"
	"testing"
)

// descriptorFieldCount counts the fields of t, including fields of nested
// structs, that hold a *Descriptor.
func descriptorFieldCount(t reflect.Type) int {
	n := 0
	for i := range t.NumField() {
		switch f := t.Field(i).Type; {
		case f == reflect.TypeFor[*Descriptor]():
			n++
		case f.Kind() == reflect.Struct:
			n += descriptorFieldCount(f)
		}
	}
	return n
}

// descriptorTargets appends the non-nil *Descriptor fields of v.
func descriptorTargets(v reflect.Value, out []uintptr) []uintptr {
	switch {
	case v.Type() == reflect.TypeFor[*Descriptor]():
		if !v.IsNil() {
			out = append(out, v.Pointer())
		}
	case v.Kind() == reflect.Struct:
		for i := range v.NumField() {
			out = descriptorTargets(v.Field(i), out)
		}
	}
	return out
}

// forgePeers points d at an independent copy of its peers table after alter
// changes one role, mirroring a descriptor from another generation.
func forgePeers(d *Descriptor, alter func(*builtinPeers)) {
	peers := *d.peers
	alter(&peers)
	d.peers = &peers
}

// Builtins copies its template: each call is a new generation equal to one
// built from the compiled tables, whose descriptor pointers stay inside it.
func TestBuiltinsCopyTemplate(t *testing.T) {
	if n := descriptorFieldCount(reflect.TypeFor[Descriptor]()); n != 10 || n != len((&Descriptor{}).descriptorPointers()) {
		t.Fatalf("Descriptor has %d descriptor pointer fields; expected 10 and descriptorPointers lists %d", n, len((&Descriptor{}).descriptorPointers()))
	}
	if n := descriptorFieldCount(reflect.TypeFor[builtinPeers]()); n != 23 || n != len((&builtinPeers{}).descriptorPointers()) {
		t.Fatalf("builtinPeers has %d descriptor pointer fields; expected 23 and descriptorPointers lists %d", n, len((&builtinPeers{}).descriptorPointers()))
	}
	first, second := Builtins(), Builtins()
	built, builtPeers := buildBuiltins()
	if builtPeers == nil || !reflect.DeepEqual(first, built) {
		t.Fatal("a copied generation differs from a built one")
	}
	own := make(map[uintptr]bool, len(first))
	for i, d := range first {
		if d == second[i] || d == builtins().types[i] {
			t.Fatal("generations share a descriptor", d.Name())
		}
		own[reflect.ValueOf(d).Pointer()] = true
	}
	nextOwn := make(map[uintptr]bool, len(second))
	for _, d := range second {
		nextOwn[reflect.ValueOf(d).Pointer()] = true
	}
	if first[0].peers == second[0].peers {
		t.Fatal("generations share a peers table")
	}
	for _, generation := range []struct {
		name       string
		types      []*Descriptor
		own, other map[uintptr]bool
	}{
		{"first", first, own, nextOwn},
		{"second", second, nextOwn, own},
	} {
		peers := generation.types[0].peers
		if peers == nil || peers == builtins().peers || peers == builtPeers {
			t.Fatalf("%s generation peers table is missing or shared", generation.name)
		}
		for _, p := range peers.descriptorPointers() {
			if *p == nil {
				t.Fatalf("%s generation peers table has an empty role", generation.name)
			}
			target := reflect.ValueOf(*p).Pointer()
			if !generation.own[target] || generation.other[target] {
				t.Fatalf("%s generation peer %s escaped its generation", generation.name, (*p).Name())
			}
		}
		for _, d := range generation.types {
			if d.peers != peers {
				t.Fatalf("%s does not share its generation peers table", d.Name())
			}
			for _, target := range descriptorTargets(reflect.ValueOf(*d), nil) {
				if !generation.own[target] || generation.other[target] {
					t.Fatalf("%s points outside its generation", d.Name())
				}
			}
		}
	}
	byID := make(map[ID]*Descriptor, len(first))
	for _, d := range first {
		byID[d.id] = d
	}
	nextByID := make(map[ID]*Descriptor, len(second))
	for _, d := range second {
		nextByID[d.id] = d
	}
	for _, chain := range [][3]ID{{1006, Int2Vector, Int2}, {1013, OidVector, Oid}} {
		for _, generation := range []map[ID]*Descriptor{byID, nextByID} {
			outer, vector, number := generation[chain[0]], generation[chain[1]], generation[chain[2]]
			if outer.element != vector || vector.element != number || vector.associatedArray != outer.id || !vector.IsCatalogVector() {
				t.Fatal("catalog vector chain escaped generation", chain)
			}
		}
		for _, id := range chain {
			if byID[id] == nextByID[id] {
				t.Fatal("catalog vector chain shares a descriptor", id)
			}
		}
	}
	vector := byID[TSVector]
	if vector.ftsPeers().real != byID[Float4] || vector.ftsPeers().realArray != byID[1021] || vector.ftsPeers().config != byID[Regconfig] || vector.ftsPeers().realArray.element != byID[Float4] || byID[Regconfig].ftsPeers().vector != vector || byID[1021].ftsPeers().vector != vector {
		t.Fatal("ranking/headline companions escaped the cloned generation")
	}
}

// Generation peers are the symmetric closure of builtin descriptor links.
func TestBuiltinGenerationPeers(t *testing.T) {
	linked := func(a, b ID) bool {
		for _, id := range BuiltinGenerationPeers(a) {
			if id == b {
				return true
			}
		}
		return false
	}
	for _, d := range builtins().types {
		for _, target := range d.generationTargets() {
			if !linked(d.id, target.id) || !linked(target.id, d.id) {
				t.Fatalf("%s and %s are not generation peers", d.Name(), target.Name())
			}
		}
		for _, id := range BuiltinGenerationPeers(d.id) {
			if id == d.id || !linked(id, d.id) {
				t.Fatalf("%s peer %d is a self or one-way link", d.Name(), id)
			}
		}
	}
	for _, pair := range [][2]ID{{TSVector, TSQuery}, {TSVector, Text}, {TSQuery, Bool}, {Bool, Point}, {Int4Range, Bool}, {Int4, 1007}, {1006, Int2Vector}, {Int2Vector, Int2}, {1013, OidVector}, {OidVector, Oid}} {
		if !linked(pair[0], pair[1]) {
			t.Fatal("missing generation peer", pair)
		}
	}
	if linked(TSVector, Int8) {
		t.Fatal("unlinked builtins became peers")
	}
	for _, pair := range [][2]ID{{1006, OidVector}, {1013, Int2Vector}, {Int2Vector, Oid}, {OidVector, Int2}, {1006, Int2}, {1013, Oid}} {
		if linked(pair[0], pair[1]) || linked(pair[1], pair[0]) {
			t.Fatal("unlinked vector family descriptors became peers", pair)
		}
	}
}

// Builtin peer roles stay masked to the descriptor identities that owned them.
func TestBuiltinPeerRoleMasks(t *testing.T) {
	types := Builtins()
	byID := make(map[ID]*Descriptor, len(types))
	for _, d := range types {
		byID[d.id] = d
	}
	vector, query, text := byID[TSVector], byID[TSQuery], byID[Text]
	network := networkCompanions{cidr: byID[Cidr], masklen: byID[Int4], boolean: byID[Bool]}
	fullFTS := ftsCompanions{
		boolean: byID[Bool], distance: byID[Int4], text: text, char: byID[Char],
		textArray: byID[TextArray], charArray: byID[CharArray], vector: vector,
		query: query, real: byID[Float4], realArray: byID[Float4Array], config: byID[Regconfig],
	}
	for _, d := range types {
		var wantNetwork networkCompanions
		if d.id == Inet || d.id == Cidr {
			wantNetwork = network
		}
		if got := d.networkPeers(); got != wantNetwork {
			t.Fatalf("%s network peer mask = %+v, want %+v", d.Name(), got, wantNetwork)
		}
		var wantGeometry geometryCompanions
		switch d.id {
		case Box, Lseg, Line:
			wantGeometry.point = byID[Point]
		case Path:
			wantGeometry.point, wantGeometry.pathInt = byID[Point], byID[Int4]
		case Circle:
			wantGeometry.circleBoolean, wantGeometry.circleFloat = byID[Bool], byID[Float8]
		case Point:
			wantGeometry.pointBoolean, wantGeometry.pointFloat = byID[Bool], byID[Float8]
		case Polygon:
			wantGeometry.polygonBoolean, wantGeometry.polygonPoint, wantGeometry.polygonInt = byID[Bool], byID[Point], byID[Int4]
		}
		if got := d.geometryPeers(); got != wantGeometry {
			t.Fatalf("%s geometry peer mask = %+v, want %+v", d.Name(), got, wantGeometry)
		}
		var wantFTS ftsCompanions
		switch d.id {
		case TSVector:
			wantFTS = fullFTS
		case TSQuery:
			wantFTS = ftsCompanions{boolean: byID[Bool], distance: byID[Int4], text: text, vector: vector, query: query}
		case TextArray:
			wantFTS = ftsCompanions{text: text, vector: vector}
		case Float4Array, Regconfig:
			wantFTS = ftsCompanions{vector: vector}
		case Text:
			wantFTS = ftsCompanions{boolean: byID[Bool], text: text, vector: vector, query: query}
		}
		if got := d.ftsPeers(); got != wantFTS {
			t.Fatalf("%s fts peer mask = %+v, want %+v", d.Name(), got, wantFTS)
		}
	}
	for _, custom := range []*Descriptor{nil, {id: 99999, name: "custom"}, {id: Inet, name: "lookalike_inet"}, {id: Point, name: "lookalike_point"}, {id: TSVector, name: "lookalike_vector"}} {
		if custom.networkPeers() != (networkCompanions{}) || custom.geometryPeers() != (geometryCompanions{}) || custom.ftsPeers() != (ftsCompanions{}) {
			t.Fatal("custom or peerless descriptor exposed builtin peers")
		}
	}
}
