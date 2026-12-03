package exec

import (
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// Candidate data validation is not current-owner or whole-guard admission.
// No State, Host, Authority, receipt, lock or producer is constructed or copied.
func TestJoinAssociationCapturedData(t *testing.T) {
	var integer, boolean *sqltype.Descriptor
	for _, descriptor := range sqltype.Builtins() {
		switch descriptor.ID() {
		case sqltype.Int4:
			integer = descriptor
		case sqltype.Bool:
			boolean = descriptor
		}
	}
	if integer == nil || boolean == nil {
		t.Fatal("missing builtin data types")
	}
	store := catalog.NewStore(catalog.Owner{}, 16384, 1)
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 2615}
	relation := &catalog.Relation{ObjectAddress: address, ObjectRevision: 1, RelationKind: catalog.CatalogRelation, Columns: []catalog.Column{{Usage: integer.Usage()}}}
	snapshot := catalog.NewState(1)
	snapshot.SetDescriptor(address, relation)
	store.PublishLocked(snapshot)
	read := store.Current()
	ref := read.Domain().Ref(read.Epoch(), address)
	value, err := sqltype.Integer(integer, 7)
	if err != nil {
		t.Fatal(err)
	}
	foreign := catalog.NewStore(catalog.Owner{}, 16384, 1)
	foreignRef := foreign.Domain.Ref(read.Epoch(), address)
	for _, kind := range []SourceKind{SourceAnonymous, SourceMaterialized} {
		candidate := func() (*plan.SourceNode, *Source) {
			node := &plan.SourceNode{Ref: ref, Occurrence: 1, QuerySchema: append(plan.QuerySchema(nil), relation.Columns...)}
			data := &Source{Kind: kind, Ref: ref, Identity: SourceIdentity{Occurrence: 1}, Planner: SourcePlanner{Columns: 1}, Anonymous: [][]sqltype.Value{{value}}}
			if kind == SourceMaterialized {
				data.Flat.Width, data.Flat.Count = 1, 1
			}
			return node, data
		}
		for _, empty := range []bool{false, true} {
			node, data := candidate()
			if empty {
				data.Anonymous = [][]sqltype.Value{}
				data.Flat.Count = 0
			}
			if !associationCapturedData(node, data, read) {
				t.Fatal("healthy owned data control refused", kind, empty)
			}
		}
		for _, tc := range []struct {
			name   string
			change func(*plan.SourceNode, *Source)
		}{
			{"missing reference", func(_ *plan.SourceNode, c *Source) { c.Ref = ids.ObjectRef{} }},
			{"wrong reference", func(_ *plan.SourceNode, c *Source) { c.Ref.Address.ObjectID++ }},
			{"stale epoch", func(_ *plan.SourceNode, c *Source) { c.Ref.Epoch++ }},
			{"foreign domain", func(_ *plan.SourceNode, c *Source) { c.Ref = foreignRef }},
			{"occurrence", func(_ *plan.SourceNode, c *Source) { c.Identity.Occurrence++ }},
			{"planner width", func(_ *plan.SourceNode, c *Source) { c.Planner.Columns++ }},
			{"missing backing", func(_ *plan.SourceNode, c *Source) { c.Anonymous = nil }},
			{"unknown kind", func(_ *plan.SourceNode, c *Source) { c.Kind = SourceKind(255) }},
			{"schema width", func(n *plan.SourceNode, _ *Source) { n.QuerySchema = append(n.QuerySchema, catalog.Column{}) }},
			{"schema usage", func(n *plan.SourceNode, _ *Source) { n.QuerySchema[0].Usage = boolean.Usage() }},
		} {
			t.Run(tc.name+"/"+string(rune('0'+kind)), func(t *testing.T) {
				node, data := candidate()
				if !associationCapturedData(node, data, read) {
					t.Fatal("single-property negative lacks healthy data control")
				}
				tc.change(node, data)
				expectedNode, expectedData := *node, *data
				expectedNode.QuerySchema = slices.Clone(node.QuerySchema)
				if data.Anonymous != nil {
					expectedData.Anonymous = slices.Clone(data.Anonymous)
					for i, row := range data.Anonymous {
						expectedData.Anonymous[i] = slices.Clone(row)
					}
				}
				schemaBacking, rowBacking := reflect.ValueOf(node.QuerySchema).Pointer(), reflect.ValueOf(data.Anonymous).Pointer()
				if associationCapturedData(node, data, read) {
					t.Fatal("malformed owned candidate data admitted")
				}
				if !reflect.DeepEqual(node, &expectedNode) || !reflect.DeepEqual(data, &expectedData) || reflect.ValueOf(node.QuerySchema).Pointer() != schemaBacking || reflect.ValueOf(data.Anonymous).Pointer() != rowBacking || store.Current() != read || read.CatalogOwner() != &store.Owner || read.MustRelation(address) != relation {
					t.Fatal("pure validation mutated candidate backing or catalog owner")
				}
			})
		}
		if kind == SourceMaterialized {
			for _, count := range []bool{false, true} {
				node, data := candidate()
				if !associationCapturedData(node, data, read) {
					t.Fatal("materialized negative lacks healthy data control")
				}
				if count {
					data.Flat.Count++
				} else {
					data.Flat.Width++
				}
				if associationCapturedData(node, data, read) {
					t.Fatal("malformed materialized physical shape admitted", count)
				}
			}
		}
	}
}
