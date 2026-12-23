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
		`CREATE TABLE bl(v varchar(9), x text, i int, b bigint, c char(4), n numeric, p int, q int, d text COLLATE "C", l oid, r real, y xid8, u int, w int, t int, e int, f int, g int)`,
		"CREATE INDEX bl_v ON bl(v)", "CREATE INDEX bl_x ON bl(x)", "CREATE INDEX bl_i ON bl(i)", "CREATE INDEX bl_b ON bl(b)",
		"CREATE INDEX bl_c ON bl(c)", "CREATE INDEX bl_n ON bl(n)", "CREATE INDEX bl_pq ON bl(p, q)", "CREATE INDEX bl_ip ON bl(i, p)",
		`CREATE INDEX bl_d ON bl(d COLLATE "POSIX")`, "CREATE INDEX bl_l ON bl(l)", "CREATE INDEX bl_r ON bl(r)", "CREATE INDEX bl_y ON bl(y)",
		"CREATE UNIQUE INDEX bl_u ON bl(u, w, t)", "CREATE INDEX bl_dir ON bl(e, f DESC, g DESC)",
		"CREATE INDEX bl_partial ON bl(q) WHERE q > 0", "CREATE INDEX bl_expression ON bl((q + 1))",
		"CREATE INDEX bl_lower ON bl(lower(v))", `CREATE INDEX bl_posix ON bl((upper(v) COLLATE "POSIX"))`, "CREATE INDEX bl_mixed ON bl((w + 1), t, (e * 2) DESC)",
		"CREATE FUNCTION half(int) RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT $1 / 2'", "CREATE INDEX bl_half ON bl(half(q))",
		"CREATE INDEX bl_partial_half ON bl(q) WHERE half(q) = 1", "CREATE INDEX bl_x_live ON bl(x) WHERE i = 0", "CREATE INDEX bl_x_seen ON bl(x) WHERE i IS NOT NULL AND w = 7",
		"CREATE DOMAIN small AS int CHECK (half(VALUE) < 500)", "CREATE INDEX bl_domain ON bl(((q::small)::int * 3))", "CREATE INDEX bl_partial_domain ON bl(q) WHERE (q::small)::int = 1",
		"CREATE DOMAIN late AS int", "CREATE INDEX bl_late ON bl(((q::late)::int * 5))", "ALTER DOMAIN late ADD CHECK (VALUE < 500)",
		"CREATE DOMAIN free AS int", "CREATE INDEX bl_free ON bl(((q::free)::int * 7))",
		"CREATE INDEX bl_domains ON bl(array_length(ARRAY[q]::free[], 1))",
		"CREATE TYPE mood AS ENUM ('sad', 'happy')", "ALTER TABLE bl ADD COLUMN m mood", "CREATE INDEX bl_mood ON bl(q) WHERE m = 'happy'",
		"CREATE SCHEMA own", "CREATE FUNCTION own.eq(int, int) RETURNS bool LANGUAGE sql IMMUTABLE AS 'SELECT $1 % 2 = $2 % 2'",
		"CREATE OPERATOR own.= (leftarg = int, rightarg = int, function = own.eq)",
		"CREATE FUNCTION own.lt(int, int) RETURNS bool LANGUAGE sql IMMUTABLE AS 'SELECT $1 > $2'",
		"CREATE OPERATOR own.< (leftarg = int, rightarg = int, function = own.lt)",
	} {
		enginetest.SessionSQL(t, s, q)
	}
	free := settings.DefaultPlannerCosts()
	dear := free
	dear.IndexTuple = 1e6
	for _, tc := range []struct {
		predicate, index string
		conditions       int
		methods          settings.PlannerMethods
		costs            settings.PlannerCosts
	}{
		{predicate: "v = 'a'", index: "bl_v", conditions: 1},
		{predicate: "'a' = v", index: "bl_v", conditions: 1},
		{predicate: "v = $1", index: "bl_v", conditions: 1},
		{predicate: "v = 'a'::varchar(3)", index: "bl_v", conditions: 1},
		{predicate: "x = 'a' AND q > 3", index: "bl_x", conditions: 1},
		{predicate: "x = 'a' AND q IN (SELECT 1)", index: "bl_x", conditions: 1},
		{predicate: "b = 7", index: "bl_b", conditions: 1},
		{predicate: "7::smallint = b", index: "bl_b", conditions: 1},
		{predicate: "i = 7::bigint", index: "bl_i", conditions: 1},
		{predicate: "i = 3 AND p = 4", index: "bl_ip", conditions: 2},
		{predicate: "p = 4", index: "bl_pq", conditions: 1},
		{predicate: "c = 'a'", index: "bl_c", conditions: 1},
		{predicate: "n = 1", index: "bl_n", conditions: 1},
		{predicate: "x = lower($1::text)", index: "bl_x", conditions: 1},
		{predicate: `d = 'a' COLLATE "POSIX"`, index: "bl_d", conditions: 1},
		{predicate: "l = 5", index: "bl_l", conditions: 1},

		{predicate: "d = 'a'"},
		{predicate: `x = 'a' COLLATE "C"`},
		{predicate: "c = 'a'::text"},
		{predicate: "i = 1.0"},
		{predicate: "r = 1::float8"},
		{predicate: "y = '1'::xid8"},
		{predicate: "i OPERATOR(own.=) 7"},
		{predicate: "i = p"},
		{predicate: "i = (SELECT 1)"},
		{predicate: "x = 'a' OR x = 'b'"},
		{predicate: "b = random()::int"},

		{predicate: "x > 'a'", index: "bl_x", conditions: 1},
		{predicate: "'a' >= v", index: "bl_v", conditions: 1},
		{predicate: "i < 7::bigint", index: "bl_i", conditions: 1},
		{predicate: "b BETWEEN 3 AND $1", index: "bl_b", conditions: 2},
		{predicate: "x IS NULL", index: "bl_x", conditions: 1},
		{predicate: "v IS NULL", index: "bl_v", conditions: 1},
		{predicate: "l IS NOT NULL", index: "bl_l", conditions: 1, methods: settings.PlannerMethods{NoSeqScan: true}},
		{predicate: "i = 7 AND random() < 2", index: "bl_i", conditions: 1},
		{predicate: "x IN ('a', 'b', $1)", index: "bl_x", conditions: 1},
		{predicate: "v IN ('a', 'b')", index: "bl_v", conditions: 1},
		{predicate: "v = ANY ($1)", index: "bl_v", conditions: 1},
		{predicate: "b = ANY ('{1,2}'::int[])", index: "bl_b", conditions: 1},
		{predicate: "i = 3 AND p > 4", index: "bl_ip", conditions: 2},
		{predicate: "i > 3 AND p = 4 AND q = 5", index: "bl_pq", conditions: 2},
		{predicate: "p IN (1, 2) AND q > 5 AND q < 9", index: "bl_pq", conditions: 3},
		{predicate: "u = 1 AND t = 3", index: "bl_u", conditions: 2},
		{predicate: "(u, w) >= ($1, 4)", index: "bl_u", conditions: 1},
		{predicate: "(4, 5) > (u, w)", index: "bl_u", conditions: 1},
		{predicate: "(e, f) < (1, 2)", index: "bl_dir", conditions: 1},
		{predicate: "e = 1 AND (f, g) < (1, 2)", index: "bl_dir", conditions: 2},
		{predicate: "(u, q) < (1, random())", index: "bl_u", conditions: 1},

		{predicate: "w = 1"},
		{predicate: "(w, u) >= (1, 2)"},
		{predicate: "(u, w) = (random(), 2)"},
		{predicate: "(u, w) <> (1, 2)"},
		{predicate: "u <> 1"},
		{predicate: "x NOT IN ('a', 'b')"},
		{predicate: "u < ANY ('{1,2}')"},
		{predicate: "u = ALL ('{1,2}')"},
		{predicate: "u IN (1, w)"},
		{predicate: "u BETWEEN SYMMETRIC 1 AND 2"},
		{predicate: "u NOT BETWEEN 1 AND 2"},
		{predicate: "u OPERATOR(own.<) 7"},
		{predicate: "u < random()::int"},
		{predicate: "u = ANY (ARRAY[1, random()::int])"},
		{predicate: "u < 1.5"},
		{predicate: "r < 1::float8"},
		{predicate: "y < '1'::xid8"},
		{predicate: "d < 'a'"},
		{predicate: "c < 'a'::text"},

		{predicate: "q + 1 = 4", index: "bl_expression", conditions: 1},
		{predicate: "4 = q + 1", index: "bl_expression", conditions: 1},
		{predicate: "q + 1 < 4::bigint", index: "bl_expression", conditions: 1},
		{predicate: "q + 1 BETWEEN $1 AND 9", index: "bl_expression", conditions: 2},
		{predicate: "q + 1 IS NULL", index: "bl_expression", conditions: 1},
		{predicate: "q + 1 IN (1, 2)", index: "bl_expression", conditions: 1},
		{predicate: "lower(v) = 'a'", index: "bl_lower", conditions: 1},
		{predicate: "'a' <= lower(v)", index: "bl_lower", conditions: 1},
		{predicate: "lower(v) = lower($1)", index: "bl_lower", conditions: 1},
		{predicate: `upper(v) = 'A' COLLATE "POSIX"`, index: "bl_posix", conditions: 1},
		{predicate: "w + 1 = 4 AND e * 2 > 6", index: "bl_mixed", conditions: 2},
		{predicate: "w + 1 = 4 AND t = 5 AND e * 2 = 6", index: "bl_mixed", conditions: 3},
		{predicate: "(w + 1, t) > (4, 5)", index: "bl_mixed", conditions: 1},

		{predicate: "q = 4", index: "bl_partial", conditions: 1},
		{predicate: "q > 0 AND q < $1", index: "bl_partial", conditions: 2},
		{predicate: "x = 'a' AND i = 0", index: "bl_x_live", conditions: 1},
		{predicate: "x = 'a' AND i = 1", index: "bl_x", conditions: 1},
		{predicate: "x = 'a' AND i = 1 AND w = 7", index: "bl_x_seen", conditions: 1},
		{predicate: "q = 0"},
		{predicate: "q = $1"},
		{predicate: "q > -1"},
		{predicate: "q = 0", methods: settings.PlannerMethods{NoSeqScan: true}},
		{predicate: "half(q) = 1 AND q = -1"},

		{predicate: "1 + q = 4"},
		{predicate: "q + 2 = 4"},
		{predicate: "u + 1 = 4"},
		{predicate: "q + 1::bigint = 4"},
		{predicate: "e * 2 = 6"},
		{predicate: "upper(v) = 'A'"},
		{predicate: `lower(v) = 'a' COLLATE "C"`},
		{predicate: "lower(x) = 'a'"},
		{predicate: "half(q) = 1"},
		{predicate: "q + 1 = p"},
		// The CHECK of a domain can change, or call what changes.
		{predicate: "(q::small)::int * 3 = 6"},
		{predicate: "(q::small)::int * 3 = 6", methods: settings.PlannerMethods{NoSeqScan: true}},
		{predicate: "(q::small)::int = 1 AND q = -1"},
		{predicate: "(q::late)::int * 5 = 10"},
		{predicate: "(q::free)::int * 7 = 14"},
		{predicate: "array_length(ARRAY[q]::free[], 1) = 1"},
		{predicate: "q = -1 AND m = 'happy'", index: "bl_mood", conditions: 1},

		{predicate: "i = 7", methods: settings.PlannerMethods{NoIndexScan: true}},
		{predicate: "i = 7", costs: dear},
		{predicate: "i = 7", index: "bl_i", conditions: 1, costs: dear, methods: settings.PlannerMethods{NoSeqScan: true}},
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
			if len(table.Indexes) != 22 {
				t.Fatal("captured indexes", len(table.Indexes))
			}
			lookup, ok := table.Choose(exec.HashQueryFilter(q.Root).Predicate, source.Ref, 1, q.Root.(*plan.ProjectNode).Frame)
			name := ""
			if ok {
				name = lookup.Index.Name()
			}
			if name != tc.index || len(lookup.Conditions) != tc.conditions {
				t.Fatalf("index %q with %d conditions, want %q with %d", name, len(lookup.Conditions), tc.index, tc.conditions)
			}
		})
	}
}
