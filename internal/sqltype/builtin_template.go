package sqltype

import (
	"slices"
	"sync"
)

// builtinTemplate is one builtin generation built from the compiled tables,
// with each descriptor's position. Builtins copies it: every descriptor
// pointer of a builtin points into its own generation. The only composite
// definition is the fixed catalog pg_statistic description, copied below.
type builtinTemplate struct {
	types    []*Descriptor
	position map[*Descriptor]int
	peers    map[ID][]ID
}

var builtins = sync.OnceValue(func() builtinTemplate {
	t := builtinTemplate{types: buildBuiltins()}
	t.position = make(map[*Descriptor]int, len(t.types))
	for i, d := range t.types {
		if d.enum != nil || d.composite != nil && d.id != PgStatistic || d.customRange != nil {
			panic("stuntgres: builtin type template holds a definition it cannot copy")
		}
		t.position[d] = i
	}
	links := make(map[ID]map[ID]bool)
	link := func(a, b ID) {
		if links[a] == nil {
			links[a] = make(map[ID]bool)
		}
		links[a][b] = true
	}
	for _, d := range t.types {
		for _, p := range d.descriptorPointers() {
			if target := *p; target != nil && target != d {
				link(d.id, target.id)
				link(target.id, d.id)
			}
		}
	}
	t.peers = make(map[ID][]ID, len(links))
	for id, set := range links {
		for peer := range set {
			t.peers[id] = append(t.peers[id], peer)
		}
		slices.Sort(t.peers[id])
	}
	return t
})

// BuiltinGenerationPeers returns the IDs of the builtin types whose
// descriptors point to builtin id, or that id points to, in every builtin
// generation. Bound operations check these links by descriptor identity, so a
// catalog that keeps one generation's descriptor must keep its peers too.
// The result is shared and must not be modified.
func BuiltinGenerationPeers(id ID) []ID { return builtins().peers[id] }

// captureTimeStampDefault seals the released default of the information_schema
// time_stamp domain, CURRENT_TIMESTAMP(2), for its own generation.
func (d *Descriptor) captureTimeStampDefault() {
	if d.id != InfoTimeStamp {
		return
	}
	root, err := NewNodeTreeNode(NodeTreeSQLValueFunction, NodeTreeInt(4), NodeTreeType(d.base.Type), NodeTreeInt(2), NodeTreeLocation())
	if err != nil {
		panic(err)
	}
	d.pgTypeDefaultTree = root
}

// cloneBuiltins returns a fresh generation equal to buildBuiltins(): one copy
// of each template descriptor whose descriptor pointers are moved to the
// copies.
func cloneBuiltins() []*Descriptor {
	t := builtins()
	copies := make([]Descriptor, len(t.types))
	out := make([]*Descriptor, len(t.types))
	for i, d := range t.types {
		copies[i] = *d
		out[i] = &copies[i]
		if d.composite != nil {
			definition := &compositeDefinition{members: append([]CompositeMember(nil), d.composite.members...), attributes: d.composite.attributes}
			copies[i].composite = definition
		}
	}
	move := func(p **Descriptor) {
		if *p != nil {
			i, ok := t.position[*p]
			if !ok {
				panic("stuntgres: builtin type points outside its generation")
			}
			*p = &copies[i]
		}
	}
	for i := range copies {
		for _, p := range copies[i].descriptorPointers() {
			move(p)
		}
		if copies[i].composite != nil {
			for j := range copies[i].composite.members {
				move(&copies[i].composite.members[j].Usage.Type)
			}
		}
		copies[i].captureTimeStampDefault()
	}
	return out
}

// descriptorPointers lists d's fields that point to descriptors of the same
// generation. A new such field must be added here; TestBuiltinsCopyTemplate
// checks that a copy points only into itself.
func (d *Descriptor) descriptorPointers() [33]**Descriptor {
	return [33]**Descriptor{
		&d.base.Type, &d.element, &d.rangeSubtype, &d.rangeBoolean, &d.multirangeRange,
		&d.multirangeCompanion, &d.network.cidr, &d.network.masklen, &d.network.boolean,
		&d.geometry.point, &d.geometry.circleBoolean, &d.geometry.circleFloat, &d.geometry.pointBoolean, &d.geometry.pointFloat,
		&d.geometry.polygonBoolean, &d.geometry.polygonPoint, &d.geometry.polygonInt, &d.geometry.pathInt, &d.fts.boolean,
		&d.fts.distance, &d.fts.text, &d.fts.char, &d.fts.textArray, &d.fts.charArray,
		&d.fts.vector, &d.fts.query,
		&d.fts.real, &d.fts.realArray, &d.fts.config,
		&d.catalogNullOwner, &d.queryNullOwner, &d.polymorphicOwner,
		&d.statisticsProducerOwner,
	}
}
