package enginetests

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
)

func TestBtreeLookup(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		`CREATE TABLE bl(v varchar(9), x text, i int, b bigint, c char(4), n numeric, p int, q int, d text COLLATE "C", l oid, r real, y xid8)`,
		"CREATE INDEX bl_v ON bl(v)", "CREATE INDEX bl_x ON bl(x)", "CREATE INDEX bl_i ON bl(i)", "CREATE INDEX bl_b ON bl(b)",
		"CREATE INDEX bl_c ON bl(c)", "CREATE INDEX bl_n ON bl(n)", "CREATE INDEX bl_pq ON bl(p, q)", "CREATE INDEX bl_ip ON bl(i, p)",
		`CREATE INDEX bl_d ON bl(d COLLATE "POSIX")`, "CREATE INDEX bl_l ON bl(l)", "CREATE INDEX bl_r ON bl(r)", "CREATE INDEX bl_y ON bl(y)",
		"CREATE INDEX bl_partial ON bl(q) WHERE q > 0", "CREATE INDEX bl_expression ON bl((q + 1))",
		"CREATE SCHEMA own", "CREATE FUNCTION own.eq(int, int) RETURNS bool LANGUAGE sql IMMUTABLE AS 'SELECT $1 % 2 = $2 % 2'",
		"CREATE OPERATOR own.= (leftarg = int, rightarg = int, function = own.eq)",
	} {
		enginetest.SessionSQL(t, s, q)
	}
	free := settings.DefaultPlannerCosts()
	dear := free
	dear.IndexTuple = 1e6
	for _, tc := range []struct {
		predicate, index string
		keys             int
		methods          settings.PlannerMethods
		costs            settings.PlannerCosts
	}{
		{predicate: "v = 'a'", index: "bl_v", keys: 1},
		{predicate: "'a' = v", index: "bl_v", keys: 1},
		{predicate: "v = $1", index: "bl_v", keys: 1},
		{predicate: "v = 'a'::varchar(3)", index: "bl_v", keys: 1},
		{predicate: "x = 'a' AND q > 3", index: "bl_x", keys: 1},
		{predicate: "x = 'a' AND q IN (SELECT 1)", index: "bl_x", keys: 1},
		{predicate: "b = 7", index: "bl_b", keys: 1},
		{predicate: "7::smallint = b", index: "bl_b", keys: 1},
		{predicate: "i = 7::bigint", index: "bl_i", keys: 1},
		{predicate: "i = 3 AND p = 4", index: "bl_ip", keys: 2},
		{predicate: "p = 4", index: "bl_pq", keys: 1},
		{predicate: "c = 'a'", index: "bl_c", keys: 1},
		{predicate: "n = 1", index: "bl_n", keys: 1},
		{predicate: "x = lower($1::text)", index: "bl_x", keys: 1},
		{predicate: `d = 'a' COLLATE "POSIX"`, index: "bl_d", keys: 1},
		{predicate: "l = 5", index: "bl_l", keys: 1},

		{predicate: "d = 'a'"},
		{predicate: `x = 'a' COLLATE "C"`},
		{predicate: "c = 'a'::text"},
		{predicate: "i = 1.0"},
		{predicate: "r = 1::float8"},
		{predicate: "y = '1'::xid8"},
		{predicate: "q = 4"},
		{predicate: "q + 1 = 4"},
		{predicate: "i OPERATOR(own.=) 7"},
		{predicate: "i = p"},
		{predicate: "i = (SELECT 1)"},
		{predicate: "x = 'a' OR x = 'b'"},
		{predicate: "x > 'a'"},
		{predicate: "x IS NULL"},
		{predicate: "i = 7 AND random() < 2"},
		{predicate: "b = random()::int"},

		{predicate: "i = 7", methods: settings.PlannerMethods{NoIndexScan: true}},
		{predicate: "i = 7", costs: dear},
		{predicate: "i = 7", index: "bl_i", keys: 1, costs: dear, methods: settings.PlannerMethods{NoSeqScan: true}},
	} {
		t.Run(tc.predicate, func(t *testing.T) {
			op, _, err := s.AcquireCommand(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer op.Done()
			q, source, release := enginetest.HashCaptureQuery(t, e, op, "SELECT 1 FROM bl WHERE "+tc.predicate)
			defer release()
			if tc.costs == (settings.PlannerCosts{}) {
				tc.costs = free
			}
			source.Planner.Costs = tc.costs
			table := source.Heap.BtreeLookup.Table(source.View.Catalog(), source.Planner, tc.methods)
			if len(table.Indexes) != 12 {
				t.Fatal("captured indexes", len(table.Indexes))
			}
			lookup, ok := table.Choose(exec.HashQueryFilter(q.Root).Predicate, source.Ref, 1, q.Root.(*plan.ProjectNode).Frame)
			name := ""
			if ok {
				name = lookup.Index.Name()
			}
			if name != tc.index || len(lookup.Conditions) != tc.keys {
				t.Fatalf("index %q with %d keys, want %q with %d", name, len(lookup.Conditions), tc.index, tc.keys)
			}
		})
	}
}
