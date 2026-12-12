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

func TestBtreeGiSTNetworkExclusionBinding(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, `CREATE SCHEMA "Network Dist"`)
	enginetest.Run(t, e, `CREATE EXTENSION btree_gist WITH SCHEMA "Network Dist"`)
	view := e.CatalogRead()
	ctx := context.Background()

	oidType, _ := view.LookupType(sqltype.Oid)
	inetType, _ := view.LookupType(sqltype.Inet)
	cidrType, _ := view.LookupType(sqltype.Cidr)
	macType, _ := view.LookupType(sqltype.Macaddr)
	mac8Type, _ := view.LookupType(sqltype.Macaddr8)
	uuidType, _ := view.LookupType(sqltype.UUID)
	int4Type, _ := view.LookupType(sqltype.Int4)

	inetClass, _, _ := view.DefaultIndexClass(783, inetType)
	cidrClass, _, _ := view.DefaultIndexClass(783, cidrType)
	oidClass, _, _ := view.DefaultIndexClass(783, oidType)

	for _, tc := range []struct {
		name             string
		typ              *sqltype.Descriptor
		class            sqltype.IndexClass
		useDefault       bool
		opInput          sqltype.ID
		first, equal, ne string
	}{
		{"oid", oidType, sqltype.IndexClass{}, true, sqltype.Oid, "100", "100", "200"},
		{"inet", inetType, sqltype.IndexClass{}, true, sqltype.Inet, "10.0.0.1/24", "10.0.0.1/24", "10.0.0.2/24"},
		{"cidr", cidrType, sqltype.IndexClass{}, true, sqltype.Inet, "10.0.0.0/24", "10.0.0.0/24", "192.168.1.0/24"},
		{"cidr_inet_ops", cidrType, inetClass, false, sqltype.Inet, "10.0.0.0/24", "10.0.0.0/24", "192.168.1.0/24"},
		{"macaddr", macType, sqltype.IndexClass{}, true, sqltype.Macaddr, "08:00:2b:01:02:03", "08:00:2b:01:02:03", "ff:ff:ff:ff:ff:ff"},
		{"macaddr8", mac8Type, sqltype.IndexClass{}, true, sqltype.Macaddr8, "08:00:2b:ff:fe:01:02:03", "08:00:2b:ff:fe:01:02:03", "ff:ff:ff:ff:ff:ff:ff:ff"},
		{"uuid", uuidType, sqltype.IndexClass{}, true, sqltype.UUID, "11111111-2222-3333-4444-555555555555", "11111111-2222-3333-4444-555555555555", "ffffffff-ffff-ffff-ffff-ffffffffffff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			class := tc.class
			if tc.useDefault {
				var found bool
				var err error
				class, found, err = view.DefaultIndexClass(783, tc.typ)
				if err != nil || !found {
					t.Fatal("missing stock default class", class, err)
				}
			}
			input := func(text string) sqltype.Value {
				t.Helper()
				v, err := tc.typ.Input(ctx, text, -1)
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
				if err != nil || inputs != [2]sqltype.ID{tc.opInput, tc.opInput} || predicate.IsEquality() != isEquality {
					t.Fatal("wrong captured network exclusion predicate", op, inputs, err)
				}
				for _, pair := range []struct {
					left, right sqltype.Value
					match       bool
				}{
					{a, eq, isEquality}, {a, ne, !isEquality}, {ne, a, !isEquality},
					{a, null, false}, {null, a, false}, {null, null, false},
				} {
					if got, err := predicate.Matches(ctx, pair.left, pair.right); err != nil || got != pair.match {
						t.Fatal("wrong network exclusion result", op.name, pair, got, err)
					}
				}
				member, ok := view.FamilyOperator(ids.OID(class.FamilyOID()), ids.OID(tc.opInput), ids.OID(tc.opInput), op.strategy, 's')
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
	dist := view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "Network Dist"})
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
		{oidType, oidClass, rawName("<"), []ids.ObjectAddress{pg, dist}, "42809", `operator <(oid,oid) is not commutative`, "Only commutative operators can be used in exclusion constraints."},
		{oidType, oidClass, rawName("<->"), []ids.ObjectAddress{pg, dist}, "42809", `operator "Network Dist".<->(oid,oid) is not a member of operator family "gist_oid_ops"`, nonmember},
		{int4Type, oidClass, rawName("="), []ids.ObjectAddress{pg, dist}, "42809", `operator =(integer,integer) is not a member of operator family "gist_oid_ops"`, nonmember},
	} {
		_, err := routine.BindNamedExclusionOperator(view, tc.typ.Usage(), tc.class, tc.raw, tc.path)
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != tc.code || diagnostic.Message != tc.message || diagnostic.Detail != tc.detail || diagnostic.Position != "" {
			t.Fatalf("wrong network exclusion diagnostic for %v: %#v", tc.raw.Parts, err)
		}
	}
	if _, err := routine.BindExclusionOperator(view, inetType.Usage(), cidrClass, "="); err == nil {
		t.Fatal("inet with gist_cidr_ops exclusion binding should fail")
	}
}
