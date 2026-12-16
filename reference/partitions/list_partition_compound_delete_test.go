package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionCompoundDelete(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := listCompoundDeleteRun(t, p, b, b.DB)
			run(fixture.Exec("CREATE TABLE item(bucket text,id int,PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)", 0))
			run(fixture.Exec("CREATE TABLE item_blue PARTITION OF item FOR VALUES IN ('blue')", 0))
			run(fixture.Exec("CREATE UNLOGGED TABLE item_default PARTITION OF item DEFAULT", 0))
			run(fixture.Exec("INSERT INTO item VALUES ('blue',1),('blue',2),('red',1)", 3))
			run(fixture.Exec("CREATE TABLE item_tag(bucket text,item_id int,tag text)", 0))
			run(fixture.Exec("CREATE TABLE item_tag_list(bucket text,item_id int,tag text) PARTITION BY LIST(bucket)", 0))
			run(fixture.Exec("CREATE TABLE item_tag_blue PARTITION OF item_tag_list FOR VALUES IN ('blue')", 0))
			run(fixture.Exec("CREATE UNLOGGED TABLE item_tag_default PARTITION OF item_tag_list DEFAULT", 0))
			for _, source := range []struct{ name, table string }{
				{"ordinary", "item_tag"},
				{"list", "item_tag_list"},
			} {
				run(fixture.Exec("INSERT INTO "+source.table+" VALUES ('blue',1,'done'),('blue',2,'pending'),('red',1,'done')", 3))
				t.Run(source.name, func(t *testing.T) {
					for _, route := range listCompoundDeleteRoutes {
						t.Run(route.name, func(t *testing.T) {
							listCompoundDeleteItemTrials(t, p, b, route.prepared, source.table)
						})
					}
				})
			}
		})
	}
}

func listCompoundDeleteItemTrials(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool, source string) {
	blue1, blue2, red1 := []any{"blue", int64(1)}, []any{"blue", int64(2)}, []any{"red", int64(1)}
	original := [][]any{blue1, blue2, red1}
	survivors := [][]any{blue2, red1}
	blueDone, bluePending, redDone := []any{"blue", int64(1), "done"}, []any{"blue", int64(2), "pending"}, []any{"red", int64(1), "done"}
	tags := [][]any{blueDone, bluePending, redDone}
	tagRows := func(table string, rows [][]any) fixture.Step {
		return fixture.Select("SELECT bucket,item_id,tag FROM "+table+" ORDER BY bucket,item_id NULLS LAST,tag",
			[]string{"bucket", "item_id", "tag"}, []string{"TEXT", "INT4", "TEXT"}, rows)
	}
	check := func(t *testing.T, step fixture.Step, insertTag string, after, sourceRows [][]any, namedSource bool) {
		t.Helper()
		listCompoundDeleteRollback(t, p, b, func(run func(fixture.Step)) {
			if insertTag != "" {
				run(fixture.Exec("INSERT INTO "+source+" VALUES "+insertTag, 1))
			}
			run(step)
			run(listCompoundDeleteItemRows("item", after))
			run(tagRows(source, sourceRows))
			if namedSource {
				run(tagRows("item_tag_blue", tags[:2]))
			}
		})
		run := listCompoundDeleteRun(t, p, b, b.DB)
		run(listCompoundDeleteItemRows("item", original))
		run(tagRows(source, tags))
	}
	using := func(target, table string, count int64) fixture.Step {
		prefix := "DELETE FROM " + target + " i USING " + table + " t WHERE i.bucket=t.bucket AND i.id=t.item_id AND "
		return listCompoundDeleteStep(prepared, count, prefix+"t.bucket='blue' AND t.tag='done'", prefix+"t.bucket=$1 AND t.tag=$2", "blue", "done")
	}
	notIn := func(target, tag string, count int64) fixture.Step {
		prefix := "DELETE FROM " + target + " i WHERE i.bucket="
		query := " AND i.id NOT IN (SELECT item_id FROM " + source + " WHERE bucket="
		return listCompoundDeleteStep(prepared, count,
			prefix+"'blue'"+query+"'blue' AND tag='"+tag+"')", prefix+"$1"+query+"$1 AND tag=$2)", "blue", tag)
	}
	for _, tc := range []struct {
		name       string
		step       fixture.Step
		insertTag  string
		after      [][]any
		sourceRows [][]any
	}{
		{"using", using("item", source, 1), "", survivors, tags},
		{"not_in", notIn("item", "pending", 1), "", survivors, tags},
		{"plain", listCompoundDeleteStep(prepared, 1, "DELETE FROM item WHERE bucket='blue' AND id=1",
			"DELETE FROM item WHERE bucket=$1 AND id=$2", "blue", int64(1)), "", survivors, tags},
		{"only_using", using("ONLY item", source, 0), "", original, tags},
		{"only_not_in", notIn("ONLY item", "pending", 0), "", original, tags},
		{"duplicate", using("item", source, 1), "('blue',1,'done')", survivors, [][]any{blueDone, blueDone, bluePending, redDone}},
		{"null", notIn("item", "pending", 0), "('blue',NULL,'pending')", original, [][]any{blueDone, bluePending, {"blue", nil, "pending"}, redDone}},
		{"empty", notIn("item", "absent", 2), "", [][]any{red1}, tags},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check(t, tc.step, tc.insertTag, tc.after, tc.sourceRows, false)
		})
	}
	if source == "item_tag_list" {
		t.Run("named_list_source", func(t *testing.T) {
			check(t, using("item", "item_tag_blue", 1), "", survivors, tags, true)
		})
	}
}

func TestReferenceListPartitionCompoundDeleteRecheck(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := listCompoundDeleteRun(t, p, b, b.DB)
			run(fixture.Exec("CREATE TABLE rw_item(bucket text,id int,PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)", 0))
			run(fixture.Exec("CREATE TABLE rw_item_blue PARTITION OF rw_item FOR VALUES IN ('blue')", 0))
			run(fixture.Exec("CREATE TABLE rw_item_default PARTITION OF rw_item DEFAULT", 0))
			run(fixture.Exec("CREATE TABLE rw_pick(k int)", 0))
			for _, route := range listCompoundDeleteRoutes {
				t.Run(route.name, func(t *testing.T) {
					for _, tc := range []struct {
						name, direct, prepared string
						oldSource, newSource   int64
					}{
						{"using", "DELETE FROM rw_item d USING rw_pick s WHERE d.bucket='blue' AND d.id<=s.k",
							"DELETE FROM rw_item d USING rw_pick s WHERE d.bucket=$1 AND d.id<=s.k", 1, 2},
						{"not_in", "DELETE FROM rw_item d WHERE d.bucket='blue' AND d.id NOT IN (SELECT k FROM rw_pick)",
							"DELETE FROM rw_item d WHERE d.bucket=$1 AND d.id NOT IN (SELECT k FROM rw_pick)", 2, 3},
					} {
						t.Run(tc.name, func(t *testing.T) {
							step := listCompoundDeleteStep(route.prepared, 0, tc.direct, tc.prepared, "blue")
							listCompoundDeleteRecheck(t, p, b, step, tc.oldSource, tc.newSource)
						})
					}
				})
			}
		})
	}
}

func listCompoundDeleteRecheck(t *testing.T, p *fixture.Pair, b fixture.Backend, step fixture.Step, oldSource, newSource int64) {
	t.Helper()
	observe := listCompoundDeleteRun(t, p, b, b.DB)
	observe(fixture.Exec("TRUNCATE rw_item, rw_pick", 0))
	observe(fixture.Exec("INSERT INTO rw_item VALUES ('blue',1),('red',9)", 2))
	observe(fixture.Exec("INSERT INTO rw_pick VALUES ($1)", 1, oldSource))
	holderConn, workerConn := fixture.LockConnections(t, p.Ctx, b.DB)
	var holderPID, workerPID int
	if b.PG {
		holderPID = fixture.LockPID(t, p.Ctx, holderConn)
		workerPID = fixture.LockPID(t, p.Ctx, workerConn)
	}
	begin := func(conn *sql.Conn) *sql.Tx {
		t.Helper()
		tx, err := conn.BeginTx(p.Ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback() })
		return tx
	}
	holder, worker := begin(holderConn), begin(workerConn)
	change := listCompoundDeleteRun(t, p, b, holder)
	change(fixture.Exec("UPDATE rw_item_blue SET id=2 WHERE bucket='blue' AND id=1", 1))
	change(fixture.Exec("UPDATE rw_pick SET k=$1", 1, newSource))

	execute := func(ctx context.Context) (sql.Result, error) { return worker.ExecContext(ctx, step.Query) }
	if step.Prepared {
		stmt, err := worker.PrepareContext(p.Ctx, step.Query)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := stmt.Close(); err != nil {
				t.Error(err)
			}
		})
		execute = func(ctx context.Context) (sql.Result, error) { return stmt.ExecContext(ctx, step.Args...) }
	}
	finished := make(chan struct{})
	join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(finished)
		result, err := execute(ctx)
		return fixture.RelationOutcome{Result: result, Err: err}
	})
	// The worker must first see the old qualifying pair and block on the blue row.
	// After the commit, the latest target with the still-old source must not qualify.
	if b.PG {
		fixture.RelationLockPending(t, p, b, workerPID, holderPID, 0, "", finished)
	} else {
		fixture.NativeDeleteRowWait(t, p.Ctx, finished)
	}
	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}
	outcome := join()
	if outcome.Err != nil {
		t.Fatal(outcome.Err)
	}
	fixture.LockAffected(t, outcome.Result, step.Affected)
	if err := worker.Commit(); err != nil {
		t.Fatal(err)
	}
	observe(listCompoundDeleteItemRows("rw_item", [][]any{{"blue", int64(2)}, {"red", int64(9)}}))
	observe(fixture.Select("SELECT k FROM rw_pick", []string{"k"}, []string{"INT4"}, [][]any{{newSource}}))
}

func TestReferenceListPartitionCompoundDeleteSourceBoundary(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := listCompoundDeleteRun(t, p, b, b.DB)
			for _, q := range []string{
				"CREATE TABLE src_range(k int) PARTITION BY RANGE(k)",
				"CREATE TABLE src_range_low PARTITION OF src_range FOR VALUES FROM (0) TO (10)",
				"CREATE TABLE src_nested(k int) PARTITION BY RANGE(k)",
				"CREATE TABLE src_nested_low PARTITION OF src_nested FOR VALUES FROM (0) TO (10) PARTITION BY LIST(k)",
				"CREATE TABLE src_nested_leaf PARTITION OF src_nested_low DEFAULT",
				"CREATE VIEW src_inner AS SELECT k FROM src_range",
				"CREATE VIEW src_outer AS SELECT k FROM src_inner",
				"CREATE TABLE dst(id int) PARTITION BY LIST(id)",
				"CREATE TABLE dst_default PARTITION OF dst DEFAULT",
				"CREATE TABLE plain_dst(id int)",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO src_range VALUES (1)", 1))
			run(fixture.Exec("INSERT INTO src_nested VALUES (1)", 1))
			run(fixture.Exec("INSERT INTO dst VALUES (1),(2)", 2))
			run(fixture.Exec("INSERT INTO plain_dst VALUES (1),(2)", 2))
			original := [][]any{{int64(1)}, {int64(2)}}
			survivors := [][]any{{int64(2)}}
			ids := func(table string, rows [][]any) fixture.Step {
				return fixture.Select("SELECT id FROM "+table+" ORDER BY id", []string{"id"}, []string{"INT4"}, rows)
			}
			for _, tc := range []struct {
				name, query string
				nested      bool
			}{
				{"range_root", "DELETE FROM dst d USING src_range s WHERE d.id=s.k", false},
				{"range_leaf", "DELETE FROM dst d USING src_range_low s WHERE d.id=s.k", false},
				{"stored_view_using", "DELETE FROM dst d USING src_outer s WHERE d.id=s.k", false},
				{"stored_view_exists", "DELETE FROM dst d WHERE EXISTS(SELECT 1 FROM src_outer s WHERE s.k=d.id)", false},
				{"nested", "DELETE FROM dst d USING src_nested s WHERE d.id=s.k", true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					run := listCompoundDeleteRun(t, p, b, b.DB)
					if tc.nested && !b.PG {
						// A source whose child is itself partitioned stays outside the one-level executor.
						step := fixture.ImplicitError(tc.query, fixture.Diagnostic{
							Code:    "0A000",
							Message: "deleting from partition hierarchies is unsupported",
						})
						step.ErrorStage = "execute"
						run(step)
					} else {
						listCompoundDeleteRollback(t, p, b, func(run func(fixture.Step)) {
							run(fixture.Exec(tc.query, 1))
							run(ids("dst", survivors))
						})
					}
					run(ids("dst", original))
				})
			}
			view := fixture.Select("SELECT k FROM src_outer", []string{"k"}, []string{"INT4"}, [][]any{{int64(1)}})
			run(view)
			run(fixture.Exec("DELETE FROM plain_dst d USING src_outer s WHERE d.id=s.k", 1))
			run(ids("plain_dst", survivors))
			run(ids("dst", original))
			run(view)
		})
	}
}

func TestReferenceListPartitionCompoundDeleteSourceAdmission(t *testing.T) {
	const actor = "compound_source_actor"
	const policyData = "admission_policy_data"
	fixture.RoleReferenceCleanup(t, []string{actor})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			actorConn, owner := fixture.LockConnections(t, p.Ctx, b.DB)
			run := listCompoundDeleteRun(t, p, b, owner)
			as := listCompoundDeleteRun(t, p, b, actorConn)
			for _, q := range []string{
				"CREATE ROLE " + actor,
				"GRANT USAGE ON SCHEMA public TO " + actor,
				"CREATE TABLE admission_target(id int) PARTITION BY LIST(id)",
				"CREATE TABLE admission_target_leaf PARTITION OF admission_target DEFAULT",
				"CREATE TABLE admission_range(id int) PARTITION BY RANGE(id)",
				"CREATE TABLE admission_range_leaf PARTITION OF admission_range FOR VALUES FROM (0) TO (10)",
				"CREATE TABLE admission_heap(id int)",
				"CREATE MATERIALIZED VIEW " + policyData + " AS SELECT 1 AS id WITH NO DATA",
				"ALTER TABLE admission_target ENABLE ROW LEVEL SECURITY",
				"CREATE POLICY admission_check ON admission_target USING (EXISTS (SELECT 1 FROM " + policyData + " p WHERE p.id=admission_target.id))",
				"GRANT SELECT, DELETE ON admission_target TO " + actor,
				"GRANT SELECT ON admission_range, admission_heap, " + policyData + " TO " + actor,
			} {
				run(fixture.Exec(q, 0))
			}
			for _, table := range []string{"admission_target", "admission_range", "admission_heap"} {
				run(fixture.Exec("INSERT INTO "+table+" VALUES (1)", 1))
			}
			fixture.RoleGrantActor(as, actor, func() {
				for _, form := range []string{
					"DELETE FROM admission_target d USING %s s WHERE d.id=s.id",
					"DELETE FROM admission_target d WHERE EXISTS (SELECT 1 FROM %s s WHERE d.id=s.id)",
				} {
					for _, source := range []string{"admission_range", "admission_heap"} {
						q := fmt.Sprintf(form, source)
						want := fixture.MaterializedViewUnpopulated(policyData)
						want.Query, want.SelectRows = q, false
						as(want)
					}
				}
			})
			run(fixture.Select("SELECT id FROM admission_target", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}))
		})
	}
}

var listCompoundDeleteRoutes = []struct {
	name     string
	prepared bool
}{
	{"direct", false},
	{"prepared", true},
}

func listCompoundDeleteStep(prepared bool, count int64, direct, parameterized string, args ...any) fixture.Step {
	if prepared {
		return fixture.Prepared(fixture.Exec(parameterized, count, args...))
	}
	return fixture.Exec(direct, count)
}

func listCompoundDeleteRun(t *testing.T, p *fixture.Pair, b fixture.Backend, x fixture.Executor) func(fixture.Step) {
	t.Helper()
	return func(step fixture.Step) {
		t.Helper()
		fixture.RunStep(t, p.Ctx, x, b.Recorder, step)
	}
}

func listCompoundDeleteRollback(t *testing.T, p *fixture.Pair, b fixture.Backend, check func(func(fixture.Step))) {
	t.Helper()
	tx, err := b.DB.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	check(listCompoundDeleteRun(t, p, b, tx))
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func listCompoundDeleteItemRows(table string, rows [][]any) fixture.Step {
	return fixture.Select("SELECT bucket,id FROM "+table+" ORDER BY bucket,id", []string{"bucket", "id"}, []string{"TEXT", "INT4"}, rows)
}
