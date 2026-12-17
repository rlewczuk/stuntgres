package sqltype

import (
	"slices"
	"sync"
)

// builtinTemplate is one builtin generation built from the compiled tables,
// with each descriptor's position. Builtins copies it: every descriptor
// pointer of a builtin points into its own generation, and all descriptors
// share the generation's copied builtinPeers table. The only composite
// definition is the fixed catalog pg_statistic description, copied below.
type builtinTemplate struct {
	types    []*Descriptor
	position map[*Descriptor]int
	peers    *builtinPeers
	peerIDs  map[ID][]ID
}

var builtins = sync.OnceValue(func() builtinTemplate {
	types, peers := buildBuiltins()
	t := builtinTemplate{types: types, peers: peers}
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
		for _, target := range d.generationTargets() {
			link(d.id, target.id)
			link(target.id, d.id)
		}
	}
	t.peerIDs = make(map[ID][]ID, len(links))
	for id, set := range links {
		for peer := range set {
			t.peerIDs[id] = append(t.peerIDs[id], peer)
		}
		slices.Sort(t.peerIDs[id])
	}
	return t
})

// BuiltinGenerationPeers returns the IDs of the builtin types whose
// descriptors point to builtin id, or that id points to, in every builtin
// generation. Bound operations check these links by descriptor identity, so a
// catalog that keeps one generation's descriptor must keep its peers too.
// The result is shared and must not be modified.
func BuiltinGenerationPeers(id ID) []ID { return builtins().peerIDs[id] }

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
// of each template descriptor, one copy of the template peers table, and every
// descriptor pointer moved to the copies.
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
	peers := *t.peers
	for _, p := range peers.descriptorPointers() {
		move(p)
	}
	for i := range copies {
		copies[i].peers = &peers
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

// descriptorPointers lists d's structural and self-owner fields that point to
// descriptors of the same generation. A new such field must be added here;
// TestBuiltinsCopyTemplate checks that a copy points only into itself.
func (d *Descriptor) descriptorPointers() [10]**Descriptor {
	return [10]**Descriptor{
		&d.base.Type, &d.element, &d.rangeSubtype, &d.rangeBoolean, &d.multirangeRange,
		&d.multirangeCompanion,
		&d.catalogNullOwner, &d.queryNullOwner, &d.polymorphicOwner,
		&d.statisticsProducerOwner,
	}
}

// descriptorPointers lists the fixed peer roles of the generation table.
func (b *builtinPeers) descriptorPointers() [23]**Descriptor {
	return [23]**Descriptor{
		&b.networkCidr, &b.networkMasklen, &b.networkBoolean,
		&b.geometryPoint, &b.geometryCircleBoolean, &b.geometryCircleFloat,
		&b.geometryPointBoolean, &b.geometryPointFloat, &b.geometryPolygonBoolean,
		&b.geometryPolygonPoint, &b.geometryPolygonInt, &b.geometryPathInt,
		&b.ftsBoolean, &b.ftsDistance, &b.ftsText, &b.ftsChar, &b.ftsTextArray,
		&b.ftsCharArray, &b.ftsVector, &b.ftsQuery, &b.ftsReal, &b.ftsRealArray,
		&b.ftsConfig,
	}
}

// generationTargets lists the generation-internal descriptors d points to
// through structural fields or masked peer roles, excluding d itself.
func (d *Descriptor) generationTargets() []*Descriptor {
	var targets []*Descriptor
	add := func(target *Descriptor) {
		if target != nil && target != d {
			targets = append(targets, target)
		}
	}
	for _, p := range d.descriptorPointers() {
		add(*p)
	}
	network := d.networkPeers()
	add(network.cidr)
	add(network.masklen)
	add(network.boolean)
	geometry := d.geometryPeers()
	add(geometry.point)
	add(geometry.circleBoolean)
	add(geometry.circleFloat)
	add(geometry.pointBoolean)
	add(geometry.pointFloat)
	add(geometry.polygonBoolean)
	add(geometry.polygonPoint)
	add(geometry.polygonInt)
	add(geometry.pathInt)
	fts := d.ftsPeers()
	add(fts.boolean)
	add(fts.distance)
	add(fts.text)
	add(fts.char)
	add(fts.textArray)
	add(fts.charArray)
	add(fts.vector)
	add(fts.query)
	add(fts.real)
	add(fts.realArray)
	add(fts.config)
	return targets
}
