package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"
)

// Inspect the actual typed datum emitted by the owner before driver output.
// The templates are shared with the independently observed PostgreSQL leaves.
func TestNodeTreeExactRepresentationCatalogOwners(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		"CREATE TABLE exact_owner(a integer,d integer DEFAULT 1,g integer GENERATED ALWAYS AS(a+1) STORED,CONSTRAINT exact_check CHECK(a>1))",
		"CREATE DOMAIN exact_domain AS integer DEFAULT 1 CONSTRAINT exact_domain_check CHECK(VALUE>1)",
		"CREATE INDEX exact_index ON exact_owner ((a+1)) WHERE a>1",
		"CREATE STATISTICS exact_stats ON (a+1),(a+2) FROM exact_owner",
		"CREATE TABLE exact_partition(a integer) PARTITION BY HASH((a+1))",
		"CREATE TABLE exact_leaf PARTITION OF exact_partition FOR VALUES WITH(MODULUS 4,REMAINDER 1)",
		"CREATE FUNCTION exact_return(v integer DEFAULT 1) RETURNS integer RETURN v",
		"CREATE FUNCTION exact_atomic() RETURNS integer BEGIN ATOMIC SELECT 1; END",
		"CREATE FUNCTION exact_quoted() RETURNS integer LANGUAGE SQL AS 'SELECT 1'",
		"CREATE POLICY exact_policy ON exact_owner USING(a>1) WITH CHECK(a>1)",
		"CREATE TABLE exact_unfiltered(a integer)",
		"CREATE PUBLICATION exact_publication FOR TABLE exact_owner WHERE(a>1), exact_unfiltered",
		"CREATE FUNCTION exact_trigger_fn() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
		"CREATE TRIGGER exact_trigger BEFORE INSERT ON exact_owner FOR EACH ROW WHEN(NEW.a>1) EXECUTE FUNCTION exact_trigger_fn()",
	} {
		enginetest.SessionSQL(t, s, q)
	}
	one := nodeTreeIntOne
	v := nodeTreeVar(1, 1, 23, 0)
	plus := nodeTreeIntOp(551, 23, v, one)
	gt := nodeTreeIntOp(521, 16, v, one)
	check := nodeTreeIntOp(521, 16, "{COERCETODOMAINVALUE :typeId 23 :typeMod -1 :collation 0 :location -1}", one)
	zero := nodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0")
	numericZero := "{CONST :consttype 1700 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 6 [ 24 0 0 0 -128 -128 ]}"
	floatCast := func(fn int64, arg string) string {
		return strings.Replace(nodeTreeFunction(fn, 701, 0, 0, arg), ":funcformat 0", ":funcformat 2", 1)
	}
	for _, tc := range []struct{ name, query, want string }{
		{"column default", "SELECT adbin FROM pg_attrdef WHERE adrelid='exact_owner'::regclass AND adnum=2", one},
		{"generated column", "SELECT adbin FROM pg_attrdef WHERE adrelid='exact_owner'::regclass AND adnum=3", plus},
		{"table check", "SELECT conbin FROM pg_constraint WHERE conname='exact_check'", gt},
		{"domain check", "SELECT conbin FROM pg_constraint WHERE conname='exact_domain_check'", check},
		{"domain default", "SELECT typdefaultbin FROM pg_type WHERE typname='exact_domain'", one},
		{"builtin default", "SELECT typdefaultbin FROM pg_type WHERE oid='information_schema.time_stamp'::regtype", nodeTreeTimestamp},
		{"index expressions", "SELECT indexprs FROM pg_index WHERE indexrelid='exact_index'::regclass", "(" + plus + ")"},
		{"index predicate", "SELECT indpred FROM pg_index WHERE indexrelid='exact_index'::regclass", gt},
		{"statistics expressions", "SELECT stxexprs FROM pg_statistic_ext WHERE stxname='exact_stats'", "(" + plus + " " + nodeTreeIntOp(551, 23, v, nodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0")) + ")"},
		{"partition key", "SELECT partexprs FROM pg_partitioned_table WHERE partrelid='exact_partition'::regclass", "(" + plus + ")"},
		{"partition bound", "SELECT relpartbound FROM pg_class WHERE oid='exact_leaf'::regclass", nodeTreeHashBound},
		{"routine defaults", "SELECT proargdefaults FROM pg_proc WHERE proname='exact_return'", "(" + one + ")"},
		{"builtin numeric default", "SELECT proargdefaults FROM pg_proc WHERE oid=3464", "(" + strings.Repeat(zero+" ", 6) + floatCast(1746, numericZero) + ")"},
		{"builtin int defaults", "SELECT proargdefaults FROM pg_proc WHERE oid=6212", "(" + floatCast(316, zero) + " " + floatCast(316, one) + ")"},
		{"routine return", "SELECT prosqlbody FROM pg_proc WHERE proname='exact_return'", nodeTreeReturn(nodeTreeParameter(1, 23, 0))},
		{"routine atomic", "SELECT prosqlbody FROM pg_proc WHERE proname='exact_atomic'", "((" + nodeTreeSelect(one) + "))"},
		{"routine quoted", "SELECT prosqlbody FROM pg_proc WHERE proname='exact_quoted'", ""},
		{"policy using", "SELECT polqual FROM pg_policy WHERE polname='exact_policy'", gt},
		{"policy check", "SELECT polwithcheck FROM pg_policy WHERE polname='exact_policy'", gt},
		{"publication filter", "SELECT prqual FROM pg_publication_rel WHERE prrelid='exact_owner'::regclass", gt},
		{"publication tables filter", "SELECT qual FROM pg_get_publication_tables('exact_publication') WHERE relid='exact_owner'::regclass", gt},
		{"publication tables unfiltered", "SELECT qual FROM pg_get_publication_tables('exact_publication') WHERE relid='exact_unfiltered'::regclass", ""},
		{"trigger condition", "SELECT tgqual FROM pg_trigger WHERE tgname='exact_trigger'", nodeTreeIntOp(521, 16, nodeTreeVar(2, 1, 23, 0), one)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			r := enginetest.SessionSQL(t, s, tc.query)
			var row [1]sqltype.Value
			ok, err := r.Rows.Next(ctx, row[:])
			if !ok || err != nil || row[0].Type() == nil || row[0].Type().ID() != sqltype.PgNodeTree {
				t.Fatal("catalog did not emit a typed tree", row[0].Type(), ok, err)
			}
			if tc.want == "" {
				if !row[0].IsNull() || row[0].ExactNodeTree() != nil {
					t.Fatal("missing tree was not typed SQL NULL")
				}
			} else {
				payload := row[0].ExactNodeTree()
				if payload == nil {
					t.Fatal("catalog emitted a tree without checked release authority")
				}
				if size, err := row[0].NodeTreePayloadSize(ctx); err != nil || size != uint64(len(tc.want)) {
					t.Errorf("count = %d, %v; want %d", size, err, len(tc.want))
				}
				if got, err := payload.AppendPayload(ctx, nil); err != nil || string(got) != tc.want {
					t.Errorf("payload = %s, %v; want %s", got, err, tc.want)
				}
			}
			if ok, err := r.Rows.Next(ctx, row[:]); ok || err != nil {
				t.Fatal("unexpected additional catalog results", ok, err)
			}
		})
	}
}

func TestNodeTreeExactRepresentationCatalogFrontier(t *testing.T) {
	e := engine.New()
	view := e.CatalogRead()
	const oid = 2604
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}
	source := view.MustRelation(address)
	ref := view.CatalogOwner().Domain.Ref(view.Epoch(), address)
	produce, ok := pgcatalog.ProducerFor(oid)
	if !ok {
		t.Fatal("missing pg_attrdef producer")
	}
	in := pgcatalog.Input{Context: t.Context(), Catalog: view, CatalogOwner: view.CatalogOwner(), Ref: ref, Source: source, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}
	for _, mutate := range []func(*pgcatalog.Input){
		func(in *pgcatalog.Input) { source := *in.Source; in.Source = &source },
		func(in *pgcatalog.Input) { in.Ref.Epoch++ },
		func(in *pgcatalog.Input) { in.Ref = new(ids.Domain).Ref(view.Epoch(), address) },
	} {
		bad := in
		mutate(&bad)
		if rows, err := produce(bad); rows != nil || err == nil {
			t.Fatal("foreign catalog frontier accepted despite an empty source", err)
		}
	}
	canceled, cancel := context.WithCancel(in.Context)
	cancel()
	bad := in
	bad.Context = canceled
	if rows, err := produce(bad); rows != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled catalog frontier returned authority", err)
	}
	if rows, err := produce(in); err != nil || rows == nil {
		t.Fatal("failed validation poisoned the genuine owner", err)
	}
}
