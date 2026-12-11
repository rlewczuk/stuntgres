package enginetests_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTCompoundExclusionBinding(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, `CREATE SCHEMA "Compound Dist"`)
	enginetest.Run(t, e, `CREATE EXTENSION btree_gist WITH SCHEMA "Compound Dist"`)
	enginetest.Run(t, e, `CREATE TYPE cg_excl_enum AS ENUM('z','a','m')`)
	view := e.CatalogRead()
	ctx := context.Background()

	enumAddr := view.NameAddress(ids.NameKey{ClassID: ids.TypeClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, Name: "cg_excl_enum"})
	enumType := view.MustType(enumAddr).SQLType
	moneyType, _ := view.LookupType(sqltype.Money)
	bitType, _ := view.LookupType(sqltype.Bit)
	vbitType, _ := view.LookupType(sqltype.VarBit)

	for _, tc := range []struct {
		typ              *sqltype.Descriptor
		classInput       sqltype.ID
		typmod           int32
		first, equal, ne string
	}{
		{moneyType, sqltype.Money, -1, "$1.25", "1.25", "-$1.25"},
		{bitType, sqltype.Bit, 3, "100", "100", "011"},
		{vbitType, sqltype.VarBit, -1, "00", "00", "0"},
		{enumType, sqltype.AnyEnum, -1, "a", "a", "z"},
	} {
		t.Run(tc.typ.Name(), func(t *testing.T) {
			class, found, err := view.DefaultIndexClass(783, tc.typ)
			if err != nil || !found {
				t.Fatal("missing stock default class", class, err)
			}
			input := func(text string) sqltype.Value {
				t.Helper()
				v, err := tc.typ.Input(ctx, text, tc.typmod)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			a, eq, ne, null := input(tc.first), input(tc.equal), input(tc.ne), sqltype.Null(tc.typ)
			for _, op := range []struct {
				name     string
				strategy int16
			}{
				{"=", 3}, {"<>", 6},
			} {
				predicate, err := routine.BindExclusionOperator(view, tc.typ.Usage(), class, op.name)
				if err != nil {
					t.Fatal(err)
				}
				isEquality := op.strategy == 3
				inputs, err := predicate.OperatorInputs()
				if err != nil || inputs != [2]sqltype.ID{tc.classInput, tc.classInput} || predicate.IsEquality() != isEquality {
					t.Fatal("wrong captured compound exclusion predicate", op, inputs, err)
				}
				for _, pair := range []struct {
					left, right sqltype.Value
					match       bool
				}{
					{a, eq, isEquality}, {a, ne, !isEquality}, {ne, a, !isEquality},
					{a, null, false}, {null, a, false}, {null, null, false},
				} {
					if got, err := predicate.Matches(ctx, pair.left, pair.right); err != nil || got != pair.match {
						t.Fatal("wrong compound exclusion result", op.name, pair, got, err)
					}
				}
				member, ok := view.FamilyOperator(ids.OID(class.FamilyOID()), ids.OID(tc.classInput), ids.OID(tc.classInput), op.strategy, 's')
				if !ok {
					t.Fatal("missing genuine operator family search member", op)
				}
				changed := *member
				changed.Purpose = 'o'
				state := catalog.CloneState(view.State())
				state.SetDescriptor(changed.Address(), &changed)
				if _, err := routine.BindExclusionOperator(view.WithState(state), tc.typ.Usage(), class, op.name); err == nil {
					t.Fatal("search rebind accepted an ordering-only member", op)
				}
			}
		})
	}

	pg := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}
	dist := view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "Compound Dist"})
	moneyClass, _, _ := view.DefaultIndexClass(783, moneyType)
	vbitClass, _, _ := view.DefaultIndexClass(783, vbitType)
	rawName := func(parts ...string) parser.ObjectName {
		var raw parser.ObjectName
		for _, part := range parts {
			raw.Parts = append(raw.Parts, parser.Identifier{Text: part})
		}
		return raw
	}
	const nonmember = "The exclusion operator must be related to the index operator class for the constraint."
	for _, tc := range []struct {
		typ                   *sqltype.Descriptor
		class                 sqltype.IndexClass
		raw                   parser.ObjectName
		path                  []ids.ObjectAddress
		code, message, detail string
	}{
		{moneyType, moneyClass, rawName("<"), []ids.ObjectAddress{pg, dist}, "42809", `operator <(money,money) is not commutative`, "Only commutative operators can be used in exclusion constraints."},
		{moneyType, moneyClass, rawName("<->"), []ids.ObjectAddress{pg, dist}, "42809", `operator "Compound Dist".<->(money,money) is not a member of operator family "gist_cash_ops"`, nonmember},
		{bitType, vbitClass, rawName("="), []ids.ObjectAddress{pg, dist}, "42809", `operator =(bit,bit) is not a member of operator family "gist_vbit_ops"`, nonmember},
	} {
		_, err := routine.BindNamedExclusionOperator(view, tc.typ.Usage(), tc.class, tc.raw, tc.path)
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != tc.code || diagnostic.Message != tc.message || diagnostic.Detail != tc.detail || diagnostic.Position != "" {
			t.Fatalf("wrong compound exclusion diagnostic for %v: %#v", tc.raw.Parts, err)
		}
	}
}
