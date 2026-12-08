package core_test

import (
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// unownedAliasTree is a regclass[] Const over {owned relation, plain number}.
func unownedAliasTree(t *testing.T, c exactReplayCatalog, owned, number string, mark bool) sqltype.Value {
	t.Helper()
	array, _ := c.read.LookupType(2210)
	regclass := array.Element()
	datum, err := sqltype.OwnedArrayValue(array, []sqltype.ArrayDimension{{Lower: 1, Length: 2}},
		[]sqltype.Value{sqltype.String(regclass, owned), sqltype.String(regclass, number)})
	if err != nil {
		t.Fatal(err)
	}
	root, err := sqltype.NewNodeTreeConst(t.Context(), array.Usage(), datum)
	if err != nil {
		t.Fatal(err)
	}
	if mark {
		leaves, err := catalog.UnownedAliasLeaves(c.read, nil, nil, datum)
		if err != nil || len(leaves) != 1 || leaves[0] != 1 {
			t.Fatal("capture did not separate the number from the object", leaves, err)
		}
		if root, err = root.WithUnownedAliases(leaves...); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := plan.CatalogTree(c.tree, plan.LiteralExpr{Info: expr.Info{Usage: array.Usage(), ReleaseTree: root}, Value: datum})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func replayUnownedAlias(t *testing.T, source, destination exactReplayCatalog, value sqltype.Value) (sqltype.Value, *typedef.DomainReplayNode, error) {
	t.Helper()
	row := *source.row
	row.Columns, row.Attributes = row.Columns[:1], row.Attributes[:1]
	dump := table.DumpRelation{
		Descriptor: &row, Columns: row.Columns, Attributes: row.Attributes, Frontier: 1,
		Versions: []storage.RowVersion{{Row: 1, Version: 1, Born: 1, Values: []sqltype.Value{value}}},
	}
	var text strings.Builder
	if err := dump.EmitRows(t.Context(), source.read, func(s string) error { text.WriteString(s); return nil }); err != nil {
		return sqltype.Value{}, nil, err
	}
	var records []typedef.PositionedDomainReplay
	statements, err := parser.ParseWithOptions(text.String(), parser.Options{Context: t.Context(), LineComment: func(comment string, p parser.Position) error {
		r, found, err := typedef.DecodeDomainReplay(comment)
		if found && err == nil {
			records = append(records, typedef.PositionedDomainReplay{Record: r, End: p.Offset + len(comment)})
		}
		return err
	}})
	if err != nil || len(records) != 1 || len(statements) != 1 {
		t.Fatal(len(statements), len(records), err)
	}
	cell := records[0].Record.Cells[0].Value
	env := typedef.DomainReplayEnv{Context: t.Context(), Catalog: destination.read}
	got, _, err := typedef.RestoreDomainReplayNode(&env, destination.tree.Usage(), cell)
	return got, cell, err
}

func assertUnownedAlias(t *testing.T, value sqltype.Value, owned, number uint32) {
	t.Helper()
	root := value.ExactNodeTree()
	_, datum, ok := root.ConstDatum()
	if !ok {
		t.Fatal("lost Const root")
	}
	for i, want := range []uint32{owned, number} {
		if oid, err := datum.ArrayElement(i).ClassOID(); err != nil || oid != want {
			t.Fatal("reg* leaf", i, oid, "want", want, err)
		}
		if root.UnownedAlias(i) != (i == 1) {
			t.Fatal("lost number/object distinction at leaf", i)
		}
	}
}

func TestNodeTreeExactRepresentationUnownedAliasReplay(t *testing.T) {
	source, middle, last := newExactReplayCatalog(t, 60000), newExactReplayCatalog(t, 700000), newExactReplayCatalog(t, 800000)
	// The number equals the OID of a real relation of the middle destination.
	value := unownedAliasTree(t, source, "60007", "700007", true)
	assertUnownedAlias(t, value, 60007, 700007)
	first, record, err := replayUnownedAlias(t, source, middle, value)
	if err != nil {
		t.Fatal(err)
	}
	assertUnownedAlias(t, first, 700007, 700007)
	second, _, err := replayUnownedAlias(t, middle, last, first)
	if err != nil {
		t.Fatal(err)
	}
	assertUnownedAlias(t, second, 800007, 700007)

	if _, _, err := replayUnownedAlias(t, source, middle, unownedAliasTree(t, source, "60007", "700007", false)); err == nil {
		t.Fatal("an unchecked source OID without number provenance was accepted")
	}
	elements := *record.ExactTree.Constants[0].Datum.Array.Elements
	env := typedef.DomainReplayEnv{Context: t.Context(), Catalog: middle.read}
	zero := uint32(0)
	for name, bad := range map[string]typedef.DomainReplayTreeDatum{
		"zero":      {Number: &zero},
		"two_forms": {Number: elements[1].Number, Alias: elements[0].Alias},
	} {
		saved := elements[1]
		elements[1] = bad
		if got, _, err := typedef.RestoreDomainReplayNode(&env, middle.tree.Usage(), record); err == nil {
			t.Fatal("malformed number accepted", name, got)
		}
		elements[1] = saved
	}
	if _, _, err := typedef.RestoreDomainReplayNode(&env, middle.tree.Usage(), record); err != nil {
		t.Fatal("rejected record poisoned later reuse", err)
	}
}

func TestNodeTreeExactRepresentationUnownedAliasRemap(t *testing.T) {
	c := newExactReplayCatalog(t, 60000)
	value := unownedAliasTree(t, c, "60007", "60008", true)
	_, datum, _ := value.ExactNodeTree().ConstDatum()
	literal := plan.LiteralExpr{Info: expr.Info{Usage: datum.Type().Usage(), ReleaseTree: value.ExactNodeTree()}, Value: datum}
	// A chain: the owned identity moves onto the number, which an object map
	// entry would move on again.
	chain := func(old ids.ObjectRef) ids.ObjectRef {
		switch old.Address.ObjectID {
		case 60007:
			old.Address.ObjectID = 60008
		case 60008:
			old.Address.ObjectID = 60009
		}
		return old
	}
	mapped, err := stored.RemapExpression(literal, chain, nil)
	if err != nil {
		t.Fatal(err)
	}
	next := mapped.(plan.LiteralExpr)
	tree, err := plan.CatalogTree(c.tree, next)
	if err != nil {
		t.Fatal(err)
	}
	assertUnownedAlias(t, tree, 60008, 60008)
	for i := range 2 {
		if oid, err := next.Value.ArrayElement(i).ClassOID(); err != nil || oid != 60008 {
			t.Fatal("executable datum disagrees with its payload", i, oid, err)
		}
	}
	assertUnownedAlias(t, value, 60007, 60008)
}

// withAliasRange adds a range family over regclass.
func withAliasRange(t *testing.T, c exactReplayCatalog, base sqltype.ID) (exactReplayCatalog, *sqltype.Descriptor, *sqltype.Descriptor) {
	t.Helper()
	regclass, _ := c.read.LookupType(sqltype.Regclass)
	boolean, _ := c.read.LookupType(sqltype.Bool)
	class, ok, err := c.read.DefaultIndexClass(403, regclass)
	if err != nil || !ok {
		t.Fatal("missing regclass class", err)
	}
	if class, err = routine.BindClassSupport(c.read, class); err != nil {
		t.Fatal(err)
	}
	ordering, err := routine.BindIndexOrdering(c.read, regclass.Usage(), class)
	if err != nil {
		t.Fatal(err)
	}
	span, spans, err := sqltype.NewRangeFamily(base+8, "class_span", "public.class_span", base+9, "class_spans", "public.class_spans", sqltype.RangeDefinition{Subtype: regclass.Usage(), Class: class, Ordering: ordering}, boolean)
	if err != nil {
		t.Fatal(err)
	}
	state := catalog.CloneState(c.read.State())
	for _, d := range []*sqltype.Descriptor{span, spans} {
		typ := &catalog.Type{SQLType: d, ObjectNamespace: c.row.ObjectNamespace}
		state.SetDescriptor(typ.Address(), typ)
		state.BindName(catalog.DescriptorNameKey(typ), typ.Address())
	}
	c.read = c.read.WithState(state)
	return c, span, spans
}

// The endpoints of a range over regclass are identities like any other: an
// object moves with its catalog, a plain number stays, even where the number
// equals the OID of a destination object.
func TestNodeTreeExactRepresentationUnownedAliasRange(t *testing.T) {
	source, span, spans := withAliasRange(t, newExactReplayCatalog(t, 60000), 60000)
	middle, middleSpan, middleSpans := withAliasRange(t, newExactReplayCatalog(t, 700000), 700000)
	last, lastSpan, lastSpans := withAliasRange(t, newExactReplayCatalog(t, 800000), 800000)
	for _, tc := range []struct {
		name, text                string
		source, middle, last      *sqltype.Descriptor
		ownedLeaves, numberLeaves []int
	}{
		{"range", "[60007,700006)", span, middleSpan, lastSpan, []int{0}, []int{1}},
		{"multirange", "{[60007,700006),(700007,700008]}", spans, middleSpans, lastSpans, []int{0}, []int{1, 2, 3}},
		{"half", "[60007,)", span, middleSpan, lastSpan, []int{0}, nil},
		{"numbers", "[700006,700007)", span, middleSpan, lastSpan, nil, []int{0, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			datum, err := tc.source.Input(t.Context(), tc.text, -1)
			if err != nil {
				t.Fatal(err)
			}
			root, err := sqltype.NewNodeTreeConst(t.Context(), tc.source.Usage(), datum)
			if err != nil {
				t.Fatal(err)
			}
			leaves, err := catalog.UnownedAliasLeaves(source.read, nil, nil, datum)
			if err != nil || !slices.Equal(leaves, tc.numberLeaves) {
				t.Fatal("capture did not separate the numbers from the object", leaves, err)
			}
			if root, err = root.WithUnownedAliases(leaves...); err != nil {
				t.Fatal(err)
			}
			tree, err := plan.CatalogTree(source.tree, plan.LiteralExpr{Info: expr.Info{Usage: tc.source.Usage(), ReleaseTree: root}, Value: datum})
			if err != nil {
				t.Fatal(err)
			}
			check := func(value sqltype.Value, typ *sqltype.Descriptor, owned uint32) {
				t.Helper()
				root := value.ExactNodeTree()
				usage, datum, ok := root.ConstDatum()
				if !ok || usage.Type != typ {
					t.Fatal("lost range Const", usage.Type)
				}
				var oids []uint32
				if err := datum.VisitRangeEndpoints(func(endpoint sqltype.Value) error {
					oid, err := endpoint.ClassOID()
					oids = append(oids, oid)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				for _, leaf := range tc.ownedLeaves {
					if oids[leaf] != owned || root.UnownedAlias(leaf) {
						t.Fatal("object endpoint", leaf, oids, root.UnownedAlias(leaf))
					}
				}
				for _, leaf := range tc.numberLeaves {
					if oids[leaf] < 700006 || oids[leaf] > 700008 || !root.UnownedAlias(leaf) {
						t.Fatal("number endpoint", leaf, oids, root.UnownedAlias(leaf))
					}
				}
			}
			check(tree, tc.source, 60007)
			first, record, err := replayUnownedAlias(t, source, middle, tree)
			if err != nil {
				t.Fatal(err)
			}
			check(first, tc.middle, 700007)
			second, _, err := replayUnownedAlias(t, middle, last, first)
			if err != nil {
				t.Fatal(err)
			}
			check(second, tc.last, 800007)

			slot := &record.ExactTree.Constants[0].Datum
			saved := *slot
			env := typedef.DomainReplayEnv{Context: t.Context(), Catalog: middle.read}
			short, long := []typedef.DomainReplayTreeDatum{}, append(slices.Clone(*saved.Endpoints), (*saved.Endpoints)[0])
			null := true
			nulls := slices.Clone(*saved.Endpoints)
			nulls[0] = typedef.DomainReplayTreeDatum{Null: &null}
			for name, bad := range map[string]typedef.DomainReplayTreeDatum{
				"no endpoints":   {Binary: saved.Binary},
				"no shape":       {Endpoints: saved.Endpoints},
				"few endpoints":  {Binary: saved.Binary, Endpoints: &short},
				"many endpoints": {Binary: saved.Binary, Endpoints: &long},
				"null endpoint":  {Binary: saved.Binary, Endpoints: &nulls},
			} {
				*slot = &bad
				if got, _, err := typedef.RestoreDomainReplayNode(&env, middle.tree.Usage(), record); err == nil {
					t.Fatal("malformed range accepted", name, got)
				}
			}
			*slot = saved
			if _, _, err := typedef.RestoreDomainReplayNode(&env, middle.tree.Usage(), record); err != nil {
				t.Fatal("rejected record poisoned later reuse", err)
			}
		})
	}
}
