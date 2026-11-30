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

func TestBtreeGiSTScalarExclusionBinding(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, `CREATE SCHEMA "Distance Schema"`)
	enginetest.Run(t, e, `CREATE EXTENSION btree_gist WITH SCHEMA "Distance Schema"`)
	enginetest.Run(t, e, `CREATE SCHEMA shadow_exclusion`)
	enginetest.Run(t, e, `CREATE OPERATOR shadow_exclusion.<> (LEFTARG=integer, RIGHTARG=integer, FUNCTION=pg_catalog.int4eq, COMMUTATOR=OPERATOR(shadow_exclusion.<>))`)
	view := e.CatalogRead()
	ctx := context.Background()
	for _, tc := range []struct {
		id               sqltype.ID
		first, equal, ne string
	}{
		{sqltype.Int2, "32767", "32767", "-32768"},
		{sqltype.Int4, "2147483647", "2147483647", "-2147483648"},
		{sqltype.Int8, "9007199254740993", "9007199254740993", "9007199254740992"},
		{sqltype.Float4, "-0", "0", "1e-45"},
		{sqltype.Float8, "NaN", "NaN", "Infinity"},
		{sqltype.Numeric, "1.00", "1.0", "1.00000000000000000000001"},
		{sqltype.Bool, "true", "t", "false"},
	} {
		typ, ok := view.LookupType(tc.id)
		if !ok {
			t.Fatal("missing type", tc.id)
		}
		t.Run(typ.Name(), func(t *testing.T) {
			class, found, err := view.DefaultIndexClass(783, typ)
			if err != nil || !found {
				t.Fatal("missing stock default class", class, err)
			}
			input := func(text string) sqltype.Value {
				t.Helper()
				value, err := typ.Input(ctx, text, -1)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
			a, equal, ne, null := input(tc.first), input(tc.equal), input(tc.ne), sqltype.Null(typ)
			for _, op := range []struct {
				name     string
				strategy int16
			}{
				{"=", 3}, {"<>", 6},
			} {
				predicate, err := routine.BindExclusionOperator(view, typ.Usage(), class, op.name)
				if err != nil {
					t.Fatal(err)
				}
				isEquality := op.strategy == 3
				inputs, err := predicate.OperatorInputs()
				if err != nil || inputs != [2]sqltype.ID{tc.id, tc.id} || predicate.IsEquality() != isEquality {
					t.Fatal("wrong captured exclusion predicate", op, inputs, err)
				}
				for _, pair := range []struct {
					left, right sqltype.Value
					match       bool
				}{
					{a, equal, isEquality}, {a, ne, !isEquality}, {ne, a, !isEquality},
					{a, null, false}, {null, a, false}, {null, null, false},
				} {
					if got, err := predicate.Matches(ctx, pair.left, pair.right); err != nil || got != pair.match {
						t.Fatal("wrong exclusion result", op.name, pair, got, err)
					}
				}
				member, ok := view.FamilyOperator(ids.OID(class.FamilyOID()), ids.OID(tc.id), ids.OID(tc.id), op.strategy, 's')
				if !ok {
					t.Fatal("missing genuine operator family search member", op)
				}
				changed := *member
				changed.Purpose = 'o'
				state := catalog.CloneState(view.State())
				state.SetDescriptor(changed.Address(), &changed)
				if _, err := routine.BindExclusionOperator(view.WithState(state), typ.Usage(), class, op.name); err == nil {
					t.Fatal("search rebind accepted an ordering-only member", op)
				}
			}
		})
	}

	pg := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}
	distance := view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "Distance Schema"})
	shadow := view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "shadow_exclusion"})
	typ, _ := view.LookupType(sqltype.Int4)
	class, ok, err := view.DefaultIndexClass(783, typ)
	if !ok || err != nil {
		t.Fatal("fixture lost default class", err)
	}
	name := func(parts ...string) parser.ObjectName {
		var raw parser.ObjectName
		for _, part := range parts {
			raw.Parts = append(raw.Parts, parser.Identifier{Text: part})
		}
		return raw
	}
	const nonmember = "The exclusion operator must be related to the index operator class for the constraint."
	for _, tc := range []struct {
		raw                   parser.ObjectName
		path                  []ids.ObjectAddress
		code, message, detail string
	}{
		{name("<>"), []ids.ObjectAddress{shadow, pg}, "42809", `operator shadow_exclusion.<>(integer,integer) is not a member of operator family "gist_int4_ops"`, nonmember},
		{name("<"), []ids.ObjectAddress{pg, distance}, "42809", `operator <(integer,integer) is not commutative`, "Only commutative operators can be used in exclusion constraints."},
		{name("<->"), []ids.ObjectAddress{pg, distance}, "42809", `operator "Distance Schema".<->(integer,integer) is not a member of operator family "gist_int4_ops"`, nonmember},
		{name("Distance Schema", "<->"), []ids.ObjectAddress{distance}, "42809", `operator "Distance Schema".<->(integer,integer) is not a member of operator family "gist_int4_ops"`, nonmember},
		{name("<->"), []ids.ObjectAddress{pg, shadow}, "42883", `operator does not exist: integer <-> integer`, ""},
	} {
		_, err := routine.BindNamedExclusionOperator(view, typ.Usage(), class, tc.raw, tc.path)
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != tc.code || diagnostic.Message != tc.message || diagnostic.Detail != tc.detail || diagnostic.Position != "" {
			t.Fatalf("wrong selection diagnostic for %v: %#v", tc.raw.Parts, err)
		}
	}
	if _, err := routine.BindNamedExclusionOperator(view, typ.Usage(), class, name("<>"), []ids.ObjectAddress{pg, shadow}); err != nil {
		t.Fatal("later lookalike shadowed the actual family member", err)
	}

	point, _ := view.LookupType(sqltype.Point)
	pointClass, ok, err := view.DefaultIndexClass(783, point)
	if !ok || err != nil {
		t.Fatal("fixture lost builtin point class", err)
	}
	if _, err := routine.BindExclusionOperator(view, point.Usage(), pointClass, "~="); err != nil {
		t.Fatal("stock scalar binding changed builtin GiST exclusion", err)
	}
	enginetest.Run(t, e, `CREATE TABLE exclusion_binary_input(v varchar, EXCLUDE USING spgist(v WITH =))`)

	// A loose strategy can be customized without authorizing the stock typed
	// predicate to execute a different operator selected through the path.
	enginetest.Run(t, e, `ALTER OPERATOR FAMILY "Distance Schema".gist_int4_ops USING gist DROP OPERATOR 6(integer)`)
	enginetest.Run(t, e, `ALTER OPERATOR FAMILY "Distance Schema".gist_int4_ops USING gist ADD OPERATOR 6 shadow_exclusion.<>(integer,integer)`)
	view = e.CatalogRead()
	_, err = routine.BindNamedExclusionOperator(view, typ.Usage(), class, name("<>"), []ids.ObjectAddress{shadow, pg})
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "42809" ||
		diagnostic.Message != `operator shadow_exclusion.<>(integer,integer) is not a member of operator family "gist_int4_ops"` ||
		diagnostic.Detail != nonmember {
		t.Fatalf("custom family member acquired stock exclusion behavior: %v", err)
	}
	if _, err := routine.BindNamedExclusionOperator(view, typ.Usage(), class, name("="), []ids.ObjectAddress{pg}); err != nil {
		t.Fatal("custom strategy 6 disabled genuine equality exclusion", err)
	}
}
