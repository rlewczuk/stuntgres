package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// pgGinCase is one partitioned GIN index scenario. build runs once per backend
// on the route under test; verify and scan run on both routes, and again on the
// native engine after a Dump/Restore round trip.
type pgGinCase struct {
	tables []string
	build  []fixture.Step
	verify []fixture.Step
	scan   []fixture.Step // run in a transaction with sequential scans disabled
}

func pgGinRun(t *testing.T, c pgGinCase) {
	for _, prepared := range []bool{false, true} {
		route := "direct"
		if prepared {
			route = "prepared"
		}
		t.Run(route, func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				cleanup := "DROP TABLE IF EXISTS public." + strings.Join(c.tables, ", public.") + " CASCADE"
				defer func() {
					ctx, cancel := context.WithTimeout(context.Background(), fixture.ScenarioBudget)
					defer cancel()
					for _, db := range []*sql.DB{p.Native, b.DB} {
						if _, err := db.ExecContext(ctx, cleanup); err != nil {
							t.Error(err)
						}
					}
				}()
				check := func(db *sql.DB, recorder *fixture.Recorder) {
					for _, s := range c.verify {
						fixture.RunStep(t, p.Ctx, db, recorder, s)
						fixture.RunStep(t, p.Ctx, db, recorder, fixture.Prepared(s))
					}
					if len(c.scan) == 0 {
						return
					}
					tx, err := db.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = tx.Rollback() }()
					fixture.RunStep(t, p.Ctx, tx, recorder, fixture.Exec("SET LOCAL enable_seqscan = off", 0))
					for _, s := range c.scan {
						fixture.RunStep(t, p.Ctx, tx, recorder, s)
						fixture.RunStep(t, p.Ctx, tx, recorder, fixture.Prepared(s))
					}
				}
				for _, s := range c.build {
					s.Prepared = prepared
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
				}
				check(b.DB, b.Recorder)
				if !b.PG {
					dump := fixture.CheckDump(t, p)
					if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
						t.Fatal(err)
					}
					fixture.CheckRoundtrip(t, p, dump)
					check(b.DB, b.Recorder)
				}
			})
		})
	}
}

func pgGinList(names ...string) string { return "'" + strings.Join(names, "','") + "'" }

// pgGinIndexes lists the GIN indexes of the tables; rows are {index, table, relkind, valid, definition}.
func pgGinIndexes(tables []string, rows ...[]any) fixture.Step {
	s := fixture.Select("SELECT c.relname,t.relname,c.relkind,am.amname,i.indisvalid,i.indisready,i.indislive,pg_get_indexdef(c.oid) AS definition FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid JOIN pg_am am ON am.oid=c.relam WHERE am.amname='gin' AND t.relname IN ("+pgGinList(tables...)+")",
		[]string{"relname", "relname", "relkind", "amname", "indisvalid", "indisready", "indislive", "definition"}, []string{"NAME", "NAME", "CHAR", "NAME", "BOOL", "BOOL", "BOOL", "TEXT"}, rows)
	s.Bag = true
	return s
}

func pgGinRow(index, table string, only, valid bool, def string) []any {
	kind, scope := "i", ""
	if only {
		kind, scope = "I", "ONLY "
	}
	return []any{index, table, kind, "gin", valid, true, true, fmt.Sprintf("CREATE INDEX %s ON %spublic.%s USING gin %s", index, scope, table, def)}
}

// pgGinEdges lists the pg_inherits edges below the named parent indexes as {child, parent, seqno}.
func pgGinEdges(parents []string, rows ...[]any) fixture.Step {
	s := fixture.Select("SELECT c.relname,p.relname,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE p.relname IN ("+pgGinList(parents...)+")",
		[]string{"relname", "relname", "inhseqno", "inhdetachpending"}, []string{"NAME", "NAME", "INT4", "BOOL"}, rows)
	s.Bag = true
	return s
}

func pgGinExec(queries ...string) []fixture.Step {
	steps := make([]fixture.Step, len(queries))
	for i, q := range queries {
		n := int64(0)
		if strings.HasPrefix(q, "INSERT") {
			n = int64(strings.Count(q, "),(") + 1)
		}
		steps[i] = fixture.Exec(q, n)
	}
	return steps
}

func pgGinIDs(query string, ids ...int64) fixture.Step {
	rows := make([][]any, len(ids))
	for i, id := range ids {
		rows[i] = []any{id}
	}
	return fixture.Select(query+" ORDER BY id", []string{"id"}, []string{"INT4"}, rows)
}

func pgGinConcurrent(query, table string) fixture.Step {
	s := fixture.ImplicitError(query, fixture.ControlsReferenceDiagnostic("0A000", `cannot create index on partitioned table "`+table+`" concurrently`))
	s.ErrorStage = "execute"
	return s
}

func TestReferencePGIndexPartitionedGinOnlyAndRegular(t *testing.T) {
	const ops = "(meta jsonb_path_ops)"
	pgGinRun(t, pgGinCase{
		tables: []string{"pgg_a", "pgg_b"},
		build: pgGinExec(
			"CREATE TABLE pgg_a (id int, meta jsonb) PARTITION BY RANGE (id)",
			"CREATE TABLE pgg_a_1 PARTITION OF pgg_a FOR VALUES FROM (1) TO (2)",
			"CREATE INDEX pgg_a_only ON ONLY pgg_a USING gin (meta jsonb_path_ops)",
			"CREATE INDEX IF NOT EXISTS pgg_a_only ON ONLY pgg_a USING gin (meta jsonb_path_ops)",
			"CREATE TABLE pgg_b (id int, meta jsonb) PARTITION BY RANGE (id)",
			"CREATE TABLE pgg_b_1 PARTITION OF pgg_b FOR VALUES FROM (1) TO (2)",
			"CREATE INDEX pgg_b_ix ON pgg_b USING gin (meta jsonb_path_ops)",
			"CREATE INDEX IF NOT EXISTS pgg_b_ix ON pgg_b USING gin (meta jsonb_path_ops)"),
		verify: []fixture.Step{
			pgGinIndexes([]string{"pgg_a", "pgg_a_1", "pgg_b", "pgg_b_1"},
				pgGinRow("pgg_a_only", "pgg_a", true, false, ops),
				pgGinRow("pgg_b_ix", "pgg_b", true, true, ops),
				pgGinRow("pgg_b_1_meta_idx", "pgg_b_1", false, true, ops)),
			pgGinEdges([]string{"pgg_a_only", "pgg_b_ix"}, []any{"pgg_b_1_meta_idx", "pgg_b_ix", int64(1), false}),
		},
	})
}

func TestReferencePGIndexPartitionedGinOnlyAttach(t *testing.T) {
	const ops = "(meta jsonb_path_ops)"
	valid := func(want bool) fixture.Step {
		return fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='pgg_c_only'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{want}})
	}
	build := pgGinExec(
		"CREATE TABLE pgg_c (id int, meta jsonb) PARTITION BY RANGE (id)",
		"CREATE TABLE pgg_c_1 PARTITION OF pgg_c FOR VALUES FROM (1) TO (2)",
		"CREATE INDEX pgg_c_only ON ONLY pgg_c USING gin (meta jsonb_path_ops)",
		"CREATE INDEX pgg_c_1_gin ON pgg_c_1 USING gin (meta jsonb_path_ops)")
	build = append(build, valid(false), fixture.Exec("ALTER INDEX pgg_c_only ATTACH PARTITION pgg_c_1_gin", 0), valid(true))
	pgGinRun(t, pgGinCase{
		tables: []string{"pgg_c"},
		build:  build,
		verify: []fixture.Step{
			pgGinIndexes([]string{"pgg_c", "pgg_c_1"}, pgGinRow("pgg_c_only", "pgg_c", true, true, ops), pgGinRow("pgg_c_1_gin", "pgg_c_1", false, true, ops)),
			pgGinEdges([]string{"pgg_c_only"}, []any{"pgg_c_1_gin", "pgg_c_only", int64(1), false}),
			valid(true),
		},
	})
}

func TestReferencePGIndexPartitionedGinMethodsAndOptions(t *testing.T) {
	var rows, edges [][]any
	var parents []string
	family := func(table string, children ...string) {
		for i, spec := range []struct{ suffix, args string }{
			{"gin", "(meta jsonb_path_ops)"}, {"gin_ops", "(meta)"}, {"gin_p", "(meta jsonb_path_ops) WHERE (id > 1)"},
		} {
			if table != "pgg_r" && i > 0 {
				break
			}
			parent := table + "_" + spec.suffix
			rows = append(rows, pgGinRow(parent, table, true, true, spec.args))
			parents = append(parents, parent)
			for _, child := range children {
				name := child + "_meta_idx"
				if i > 0 {
					name += fmt.Sprint(i)
				}
				rows = append(rows, pgGinRow(name, child, false, true, spec.args))
				edges = append(edges, []any{name, parent, int64(1), false})
			}
		}
	}
	family("pgg_r", "pgg_r1", "pgg_r2")
	family("pgg_l", "pgg_l1")
	family("pgg_h", "pgg_h0", "pgg_h1")
	tables := []string{"pgg_r", "pgg_r1", "pgg_r2", "pgg_l", "pgg_l1", "pgg_h", "pgg_h0", "pgg_h1"}
	build := pgGinExec(
		"CREATE TABLE pgg_r (id int, meta jsonb) PARTITION BY RANGE (id)",
		"CREATE TABLE pgg_r1 PARTITION OF pgg_r FOR VALUES FROM (0) TO (10)",
		"INSERT INTO pgg_r VALUES (1,'{\"a\":1}'),(2,'{\"a\":2}'),(3,NULL)",
		"CREATE INDEX pgg_r_gin ON pgg_r USING gin (meta jsonb_path_ops)",
		"CREATE INDEX pgg_r_gin_ops ON pgg_r USING gin (meta)",
		"CREATE INDEX pgg_r_gin_p ON pgg_r USING gin (meta jsonb_path_ops) WHERE id > 1",
		"CREATE TABLE pgg_r2 PARTITION OF pgg_r FOR VALUES FROM (10) TO (20)",
		"INSERT INTO pgg_r VALUES (11,'{\"a\":1}'),(12,'{\"b\":2}')",
		"CREATE TABLE pgg_l (id int, meta jsonb) PARTITION BY LIST (id)",
		"CREATE TABLE pgg_l1 PARTITION OF pgg_l FOR VALUES IN (1,2)",
		"CREATE INDEX pgg_l_gin ON pgg_l USING gin (meta jsonb_path_ops)",
		"CREATE TABLE pgg_h (id int, meta jsonb) PARTITION BY HASH (id)",
		"CREATE TABLE pgg_h0 PARTITION OF pgg_h FOR VALUES WITH (MODULUS 2, REMAINDER 0)",
		"CREATE TABLE pgg_h1 PARTITION OF pgg_h FOR VALUES WITH (MODULUS 2, REMAINDER 1)",
		"INSERT INTO pgg_h VALUES (1,'{\"a\":1}'),(2,'{\"a\":2}'),(3,'{\"a\":1}')",
		"CREATE INDEX pgg_h_gin ON pgg_h USING gin (meta jsonb_path_ops)")
	pgGinRun(t, pgGinCase{
		tables: tables,
		build:  build,
		verify: []fixture.Step{pgGinIndexes(tables, rows...), pgGinEdges(parents, edges...)},
		scan: []fixture.Step{
			pgGinIDs(`SELECT id FROM pgg_r WHERE meta @> '{"a":1}'`, 1, 11),
			pgGinIDs(`SELECT id FROM pgg_r WHERE meta @> '{"a":1}' AND id > 1`, 11),
			pgGinIDs(`SELECT id FROM pgg_r WHERE meta @> '{"b":2}'`, 12),
			pgGinIDs(`SELECT id FROM pgg_h WHERE meta @> '{"a":1}'`, 1, 3),
		},
	})
}

func TestReferencePGIndexPartitionedGinHatchetMigration(t *testing.T) {
	const ops = "(additional_metadata jsonb_path_ops)"
	columns := "(id bigint NOT NULL, inserted_at timestamptz NOT NULL, readable_status text NOT NULL, additional_metadata jsonb, PRIMARY KEY (inserted_at, id, readable_status))"
	migration := func(kind string) []string {
		q := "CREATE INDEX IF NOT EXISTS ix_v1_" + kind + "_olap_additional_metadata_gin ON ONLY v1_" + kind + "_olap USING gin (additional_metadata jsonb_path_ops)"
		return []string{q, q}
	}
	build := pgGinExec("CREATE TABLE v1_tasks_olap "+columns+" PARTITION BY RANGE (inserted_at)", "CREATE TABLE v1_runs_olap "+columns+" PARTITION BY RANGE (inserted_at)")
	build = append(build, pgGinExec(migration("tasks")...)...)
	build = append(build, pgGinExec(migration("runs")...)...)
	build = append(build, pgGinExec(
		"CREATE TABLE pgg_d1 (LIKE v1_tasks_olap INCLUDING INDEXES) PARTITION BY LIST (readable_status)",
		"CREATE TABLE pgg_l1 (LIKE pgg_d1 INCLUDING INDEXES)",
		"ALTER TABLE pgg_d1 ATTACH PARTITION pgg_l1 FOR VALUES IN ('QUEUED')",
		"ALTER TABLE v1_tasks_olap ATTACH PARTITION pgg_d1 FOR VALUES FROM ('2026-01-01') TO ('2026-01-02')",
		"CREATE TABLE pgg_l2 "+columns,
		"CREATE INDEX pgg_l2_gin ON pgg_l2 USING gin (additional_metadata jsonb_path_ops)",
		"ALTER TABLE v1_runs_olap ATTACH PARTITION pgg_l2 FOR VALUES FROM ('2026-01-01') TO ('2026-01-02')",
		"ALTER INDEX ix_v1_runs_olap_additional_metadata_gin ATTACH PARTITION pgg_l2_gin",
		"INSERT INTO v1_tasks_olap VALUES (1,'2026-01-01 10:00+00','QUEUED','{\"k\":\"v\"}'),(2,'2026-01-01 11:00+00','QUEUED','{\"k\":\"w\"}')")...)
	tasks, runs := "ix_v1_tasks_olap_additional_metadata_gin", "ix_v1_runs_olap_additional_metadata_gin"
	tables := []string{"v1_tasks_olap", "v1_runs_olap", "pgg_d1", "pgg_l1", "pgg_l2"}
	pgGinRun(t, pgGinCase{
		tables: tables,
		build:  build,
		verify: []fixture.Step{
			pgGinIndexes(tables,
				pgGinRow(tasks, "v1_tasks_olap", true, true, ops),
				pgGinRow(runs, "v1_runs_olap", true, true, ops),
				pgGinRow("pgg_d1_additional_metadata_idx", "pgg_d1", true, true, ops),
				pgGinRow("pgg_l1_additional_metadata_idx", "pgg_l1", false, true, ops),
				pgGinRow("pgg_l2_gin", "pgg_l2", false, true, ops)),
			pgGinEdges([]string{tasks, runs, "pgg_d1_additional_metadata_idx"},
				[]any{"pgg_d1_additional_metadata_idx", tasks, int64(1), false},
				[]any{"pgg_l1_additional_metadata_idx", "pgg_d1_additional_metadata_idx", int64(1), false},
				[]any{"pgg_l2_gin", runs, int64(1), false}),
		},
		scan: []fixture.Step{pgGinIDs(`SELECT id::int AS id FROM v1_tasks_olap WHERE additional_metadata @> '{"k":"v"}'`, 1)},
	})
}

func TestReferencePGIndexPartitionedGinConcurrently(t *testing.T) {
	const ops = "(meta jsonb_path_ops)"
	build := pgGinExec(
		"CREATE TABLE pgg_k (id int, meta jsonb) PARTITION BY RANGE (id)",
		"CREATE TABLE pgg_k_1 PARTITION OF pgg_k FOR VALUES FROM (1) TO (2)",
		"CREATE INDEX pgg_k_ix ON pgg_k USING gin (meta jsonb_path_ops)")
	build = append(build,
		pgGinConcurrent("CREATE INDEX CONCURRENTLY pgg_k_cx ON pgg_k USING gin (meta jsonb_path_ops)", "pgg_k"),
		pgGinConcurrent("CREATE INDEX CONCURRENTLY IF NOT EXISTS pgg_k_ix ON pgg_k USING gin (meta jsonb_path_ops)", "pgg_k"))
	pgGinRun(t, pgGinCase{
		tables: []string{"pgg_k"},
		build:  build,
		verify: []fixture.Step{
			pgGinIndexes([]string{"pgg_k", "pgg_k_1"}, pgGinRow("pgg_k_ix", "pgg_k", true, true, ops), pgGinRow("pgg_k_1_meta_idx", "pgg_k_1", false, true, ops)),
			pgGinEdges([]string{"pgg_k_ix"}, []any{"pgg_k_1_meta_idx", "pgg_k_ix", int64(1), false}),
		},
	})
}
