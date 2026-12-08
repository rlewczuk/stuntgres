package core_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type exactReplayCatalog struct {
	engine                        *core.Engine
	read                          catalog.Read
	row, reference                *catalog.Relation
	tree, physical, domain, array *sqltype.Descriptor
	tuple                         *sqltype.Descriptor
}

func newExactReplayCatalog(t *testing.T, base sqltype.ID) exactReplayCatalog {
	t.Helper()
	e := engine.New()
	read := e.CatalogRead()
	tree, _ := read.LookupType(sqltype.PgNodeTree)
	regclass, _ := read.LookupType(sqltype.Regclass)
	text, _ := read.LookupType(sqltype.Text)
	physical, err := sqltype.Composite(base, "const_pair", "public.const_pair", base+1, []sqltype.CompositeMember{{Attribute: 1, Name: "a", Usage: regclass.Usage()}, {Attribute: 2, Name: "b", Usage: text.Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	domain, err := sqltype.Domain(base+2, "tree_domain", "public.tree_domain", tree.Usage())
	if err != nil {
		t.Fatal(err)
	}
	array, err := sqltype.Array(base+3, "_tree_domain", domain)
	if err != nil {
		t.Fatal(err)
	}
	tuple, err := sqltype.Composite(base+4, "tree_tuple", "public.tree_tuple", base+5, []sqltype.CompositeMember{{Attribute: 1, Name: "leaves", Usage: array.Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	schema := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	row := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(base + 6)}, ObjectNamespace: schema, ObjectName: "stored_trees", RelationKind: catalog.TableRelation}
	row.Columns = []catalog.Column{{Name: "leaf", Usage: tree.Usage()}, {Name: "bundle", Usage: tuple.Usage()}}
	row.Attributes = []int32{1, 2}
	row.Index = map[string]int{"leaf": 0, "bundle": 1}
	reference := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(base + 7)}, ObjectNamespace: schema, ObjectName: "referenced_table", RelationKind: catalog.TableRelation}
	state := catalog.CloneState(read.State())
	add := func(d catalog.Descriptor) {
		state.SetDescriptor(d.Address(), d)
		state.BindName(catalog.DescriptorNameKey(d), d.Address())
	}
	add(row)
	add(reference)
	add(&catalog.Type{SQLType: physical, ObjectNamespace: schema})
	add(&catalog.Type{SQLType: domain, ObjectNamespace: schema, Array: array.ID()})
	add(&catalog.Type{SQLType: array, ObjectNamespace: schema})
	add(&catalog.Type{SQLType: tuple, ObjectNamespace: schema})
	return exactReplayCatalog{e, read.WithState(state), row, reference, tree, physical, domain, array, tuple}
}

func exactReplayFixtureValues(t *testing.T, c exactReplayCatalog) []sqltype.Value {
	t.Helper()
	regclass, text := c.physical.CompositeMember(0).Usage.Type, c.physical.CompositeMember(1).Usage.Type
	alias := sqltype.String(regclass, "60007")
	pair, err := sqltype.CompositeValue(c.physical, []sqltype.Value{alias, sqltype.String(text, "é")})
	if err != nil {
		t.Fatal(err)
	}
	u := c.physical.Usage()
	root, err := sqltype.NewNodeTreeConst(t.Context(), u, pair)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := plan.CatalogTree(c.tree, plan.LiteralExpr{Info: expr.Info{Usage: u, ReleaseTree: root}, Value: pair})
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := c.domain.Wrap(leaf)
	if err != nil {
		t.Fatal(err)
	}
	array, err := sqltype.OwnedArrayValue(c.array, []sqltype.ArrayDimension{{Lower: -2, Length: 2}}, []sqltype.Value{wrapped, sqltype.Null(c.domain)})
	if err != nil {
		t.Fatal(err)
	}
	tuple, err := sqltype.OwnedCompositeValue(c.tuple, []sqltype.Value{array})
	if err != nil {
		t.Fatal(err)
	}
	return []sqltype.Value{leaf, tuple}
}

const exactReplaySource = "{CONST :consttype 60000 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 31 [ 124 0 0 0 -1 -1 -1 -1 96 -22 0 0 -1 -1 -1 -1 0 0 2 0 2 0 24 0 103 -22 0 0 7 -61 -87 ]}"
const exactReplayTarget = "{CONST :consttype 700000 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 31 [ 124 0 0 0 -1 -1 -1 -1 96 -82 10 0 -1 -1 -1 -1 0 0 2 0 2 0 24 0 103 -82 10 0 7 -61 -87 ]}"

func assertExactReplayLeaf(t *testing.T, got sqltype.Value, c exactReplayCatalog, want string) {
	t.Helper()
	if got.Type() != c.tree || got.ExactNodeTree() == nil {
		t.Fatal("lost destination tree type or producer root")
	}
	root := got.ExactNodeTree()
	size, err := got.NodeTreePayloadSize(t.Context())
	if err != nil || size != uint64(len(want)) {
		t.Fatal("incorrect exact tree size", size, len(want), err)
	}
	raw, err := root.AppendPayload(t.Context(), nil)
	if err != nil || string(raw) != want {
		t.Fatalf("wrong physical tree\n%s\nwant\n%s\n%v", raw, want, err)
	}
	u, datum, ok := root.ConstDatum()
	if !ok || u.Type != c.physical || datum.Type() != c.physical {
		t.Fatal("incorrect physical Const descriptor ownership")
	}
	if oid, err := datum.CompositeField(0).ClassOID(); err != nil || ids.OID(oid) != c.reference.Address().ObjectID {
		t.Fatal("Const member reused source relation address", oid, err)
	}
}

func exactReplayNestedLeaf(t *testing.T, tuple sqltype.Value, c exactReplayCatalog) sqltype.Value {
	t.Helper()
	if tuple.Type() != c.tuple {
		t.Fatal("wrong tuple descriptor")
	}
	leaves := tuple.CompositeField(0)
	if leaves.Type() != c.array || leaves.ArrayDimension(0) != (sqltype.ArrayDimension{Lower: -2, Length: 2}) || !leaves.ArrayElement(1).IsNull() || leaves.ArrayElement(0).Type() != c.domain {
		t.Fatal("lost array bounds, nested domain descriptor or null member")
	}
	leaf, err := leaves.ArrayElement(0).BaseValue()
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

func TestNodeTreeExactRepresentationReplayNested(t *testing.T) {
	ctx := t.Context()
	source := newExactReplayCatalog(t, 60000)
	destination := newExactReplayCatalog(t, 700000)
	values := exactReplayFixtureValues(t, source)
	root := values[0].ExactNodeTree()
	assertExactReplayLeaf(t, values[0], source, exactReplaySource)
	before, err := source.tree.Output(ctx, values[0])
	if err != nil {
		t.Fatal(err)
	}
	dump := table.DumpRelation{Descriptor: source.row, Columns: source.row.Columns, Attributes: source.row.Attributes, Frontier: 1, Versions: []storage.RowVersion{{Row: 1, Version: 1, Born: 1, Values: values}}}
	var references []ids.ObjectAddress
	if err := dump.RowReplayReferences(ctx, source.read, func(a ids.ObjectAddress) error { references = append(references, a); return nil }); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(references, source.reference.Address()) || !slices.Contains(references, ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 60000}) {
		t.Fatal("missing actual serialized identity prerequisite", references)
	}
	var text strings.Builder
	if err := dump.EmitRows(ctx, source.read, func(s string) error { text.WriteString(s); return nil }); err != nil {
		t.Fatal(err)
	}
	var records []typedef.PositionedDomainReplay
	statements, err := parser.ParseWithOptions(text.String(), parser.Options{Context: ctx, LineComment: func(comment string, p parser.Position) error {
		r, found, err := typedef.DecodeDomainReplay(comment)
		if found && err == nil {
			records = append(records, typedef.PositionedDomainReplay{Record: r, End: p.Offset + len(comment)})
		}
		return err
	}})
	if err != nil || len(statements) != 1 {
		t.Fatal(statements, err)
	}
	pairs, err := typedef.PairDomainReplay(text.String(), statements, records)
	if err != nil || len(pairs) != 1 {
		t.Fatal(pairs, err)
	}
	insert := statements[0].(*parser.Insert)
	cells := pairs[insert].Cells
	env := typedef.DomainReplayEnv{Context: ctx, Catalog: destination.read}
	admitted, err := typedef.DomainReplayCells(&env, insert, cells, destination.row, []int{0, 1})
	if err != nil || len(admitted) != 2 {
		t.Fatal(admitted, err)
	}
	leaf := admitted[0].Value
	assertExactReplayLeaf(t, leaf, destination, exactReplayTarget)
	assertExactReplayLeaf(t, exactReplayNestedLeaf(t, admitted[1].Value, destination), destination, exactReplayTarget)
	key, err := leaf.Type().Output(ctx, leaf)
	if err != nil || key != before || leaf.ExactNodeTree() == root || values[0].ExactNodeTree() != root {
		t.Fatal("grouping key or immutable source/destination backing changed", err)
	}
	assertExactReplayLeaf(t, values[0], source, exactReplaySource)
	foreign := env
	foreign.Catalog = source.read
	if _, _, err := typedef.RestoreDomainReplayNode(&foreign, destination.tree.Usage(), cells[0].Value); err == nil {
		t.Fatal("cross-owner descriptor admitted")
	}
	for name, change := range map[string]func(*typedef.DomainReplayTree){
		"wrong_class":      func(r *typedef.DomainReplayTree) { r.References[0].Class = ids.RelationClassID },
		"wrong_signature":  func(r *typedef.DomainReplayTree) { r.References[0].Flavor = 2 },
		"wrong_const_type": func(r *typedef.DomainReplayTree) { r.Constants[0].Type = 2 },
		"unused_reference": func(r *typedef.DomainReplayTree) { r.References = append(r.References, r.References[0]) },
		"wrong_owner":      func(r *typedef.DomainReplayTree) { r.Owner = typedef.ReplayTreeTrigger },
	} {
		t.Run(name, func(t *testing.T) {
			bad := *cells[0].Value
			recipe := *bad.ExactTree
			recipe.References, recipe.Constants = slices.Clone(recipe.References), slices.Clone(recipe.Constants)
			change(&recipe)
			bad.ExactTree = &recipe
			badCells := []typedef.DomainReplayCell{cells[1], {Column: cells[0].Column, Value: &bad}}
			if got, err := typedef.DomainReplayCells(&env, insert, badCells, destination.row, []int{0, 1}); got != nil || err == nil {
				t.Fatal("counterfeit replay published a partial row", got, err)
			}
		})
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	env.Context = canceled
	if got, err := typedef.DomainReplayCells(&env, insert, cells, destination.row, []int{0, 1}); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled replay published a partial row", got, err)
	}
	env.Context = ctx
	if _, err := typedef.DomainReplayCells(&env, insert, cells, destination.row, []int{0, 1}); err != nil {
		t.Fatal("canceled replay poisoned later admission", err)
	}
}

func TestNodeTreeExactRepresentationReplayStatistics(t *testing.T) {
	ctx := t.Context()
	source := newExactReplayCatalog(t, 60000)
	destination := newExactReplayCatalog(t, 700000)
	values := exactReplayFixtureValues(t, source)
	sourceCodec := core.StatisticsSnapshotCodec(ctx, source.engine, source.read)
	destinationCodec := core.StatisticsSnapshotCodec(ctx, destination.engine, destination.read)
	raw, err := sourceCodec.Encode(source.tuple.Usage(), values[1])
	if err != nil {
		t.Fatal(err)
	}
	got, err := destinationCodec.Decode(destination.tuple.Usage(), raw)
	if err != nil {
		t.Fatal(err)
	}
	exact := exactReplayNestedLeaf(t, got, destination)
	assertExactReplayLeaf(t, exact, destination, exactReplayTarget)
	text, err := destination.tree.Output(ctx, exact)
	if err != nil {
		t.Fatal(err)
	}
	groupEquivalent, err := sqltype.StatisticsRetainedTreeValue(destination.tree.Usage(), text)
	if err != nil {
		t.Fatal(err)
	}
	mcv := func(leaf sqltype.Value) []byte {
		data := &storage.ExtendedMCV{Rows: 1, Items: []storage.ExtendedMCVItem{{Count: 1, MarginalCounts: [8]uint64{1}}}}
		data.Dictionaries[0] = []sqltype.Value{leaf}
		d, _ := destination.read.LookupType(sqltype.PgMCVList)
		value, err := storage.BuildExtendedMCV(ctx, d, []sqltype.Usage{destination.tree.Usage()}, data)
		if err != nil {
			t.Fatal(err)
		}
		p, err := d.AppendBinaryWithEnvironment(ctx, nil, value, sqltype.OutputEnvironment{})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if !bytes.Equal(mcv(exact), mcv(groupEquivalent)) {
		t.Fatal("exact capability changed native MCV dictionary bytes")
	}
	key, err := sqltype.StatisticsRetainedTreeValue(source.tree.Usage(), "retained grouping only")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := table.CaptureDomainReplayNode(ctx, source.read, source.tree.Usage(), key); err == nil {
		t.Fatal("grouping-only key gained row replay authority")
	}
	groupRaw, err := sourceCodec.Encode(source.tree.Usage(), key)
	if err != nil {
		t.Fatal(err)
	}
	group, err := destinationCodec.Decode(destination.tree.Usage(), groupRaw)
	if err != nil {
		t.Fatal(err)
	}
	if group.ExactNodeTree() != nil {
		t.Fatal("statistics-only key gained exact authority")
	}
	if _, err := group.NodeTreePayloadSize(ctx); err == nil {
		t.Fatal("statistics-only key reported an exact size")
	}
}
