package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePartitionAddColumnNullable(t *testing.T) {
	fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
		}
		run(fixture.Exec("CREATE TABLE p (k int) PARTITION BY RANGE(k)", 0))
		run(fixture.Exec("CREATE TABLE c PARTITION OF p FOR VALUES FROM (0) TO (2)", 0))
		run(fixture.Exec("INSERT INTO p VALUES (1)", 1))
		run(fixture.Exec("ALTER TABLE p ADD COLUMN scope text", 0))
		run(fixture.Exec("ALTER TABLE p ADD COLUMN filter_id uuid", 0))
		run(fixture.Select("SELECT k, scope IS NULL AS missing_scope, filter_id IS NULL AS missing_filter FROM c",
			[]string{"k", "missing_scope", "missing_filter"}, []string{"INT4", "BOOL", "BOOL"},
			[][]any{{int64(1), true, true}}))

		const filterID = "123e4567-e89b-12d3-a456-426614174000"
		run(fixture.Exec("INSERT INTO p (k, scope, filter_id) VALUES (0, 'event', '"+filterID+"')", 1))
		run(fixture.Exec("INSERT INTO p (k) VALUES (1)", 1))
		for _, table := range []string{"p", "c"} {
			run(fixture.Select("SELECT k, scope, filter_id FROM "+table+" ORDER BY k",
				[]string{"k", "scope", "filter_id"}, []string{"INT4", "TEXT", "UUID"},
				[][]any{{int64(0), "event", filterID}, {int64(1), nil, nil}, {int64(1), nil, nil}}))
		}
	})
}

func TestReferencePartitionAddColumnNullableHierarchy(t *testing.T) {
	fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
		}
		run(fixture.Exec("CREATE TABLE pac_nullable_root (k int) PARTITION BY RANGE (k)", 0))
		run(fixture.Exec("ALTER TABLE pac_nullable_root ADD COLUMN scope text", 0))
		run(fixture.Exec("CREATE TABLE pac_nullable_empty PARTITION OF pac_nullable_root FOR VALUES FROM (0) TO (10)", 0))
		run(fixture.Exec("CREATE TABLE pac_nullable_branch PARTITION OF pac_nullable_root FOR VALUES FROM (10) TO (20) PARTITION BY RANGE (k)", 0))
		run(fixture.Exec("CREATE TABLE pac_nullable_leaf PARTITION OF pac_nullable_branch FOR VALUES FROM (10) TO (20)", 0))
		run(fixture.Exec("INSERT INTO pac_nullable_root (k, scope) VALUES (11, 'event')", 1))

		nodes := []string{"pac_nullable_root", "pac_nullable_empty", "pac_nullable_branch", "pac_nullable_leaf"}
		checkHierarchy := func(run func(fixture.Step), added bool) {
			t.Helper()
			columns, types := []string{"k", "scope"}, []string{"INT4", "TEXT"}
			row := []any{int64(11), "event"}
			if added {
				columns, types = append(columns, "capacity"), append(types, "INT4")
				row = append(row, nil)
			}
			for _, node := range nodes {
				var rows [][]any
				if node != "pac_nullable_empty" {
					rows = [][]any{row}
				}
				run(fixture.Select("SELECT * FROM "+node+" ORDER BY k", columns, types, rows))
			}
		}
		checkHierarchy(run, false)

		const alter = "ALTER TABLE pac_nullable_root ADD COLUMN capacity int NULL"
		tx, err := b.DB.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		inTx := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, tx, b.Recorder, step)
		}
		inTx(fixture.Prepared(fixture.Exec(alter, 0)))
		checkHierarchy(inTx, true)
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		checkHierarchy(run, false)

		run(fixture.Exec(alter, 0))
		checkHierarchy(run, true)
		run(fixture.RangePartitionError("ALTER TABLE pac_nullable_leaf ADD COLUMN leaf_only int NULL",
			"42809", "cannot add column to a partition", fixture.Diagnostic{}))
		checkHierarchy(run, true)
	})
}

func TestReferencePartitionAddColumnHatchet(t *testing.T) {
	fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
		}
		run(fixture.Exec("CREATE TABLE p (id int) PARTITION BY RANGE (id)", 0))
		run(fixture.Exec("CREATE TABLE q PARTITION OF p FOR VALUES FROM (0) TO (5)", 0))
		run(fixture.Exec("INSERT INTO p VALUES (2)", 1))
		run(fixture.Exec("ALTER TABLE p ADD COLUMN total_tasks INT NOT NULL DEFAULT 1", 0))
		run(partitionAddColumnRows("SELECT id,total_tasks FROM q", [][]any{{int64(2), int64(1)}}))
		run(partitionAddColumnRows("SELECT id,total_tasks FROM p", [][]any{{int64(2), int64(1)}}))

		run(fixture.Prepared(fixture.Exec("INSERT INTO p (id) VALUES ($1)", 1, 3)))
		run(fixture.Prepared(fixture.Exec("INSERT INTO q (id) VALUES ($1)", 1, 4)))
		run(partitionAddColumnRows("SELECT id,total_tasks FROM q ORDER BY id", [][]any{
			{int64(2), int64(1)}, {int64(3), int64(1)}, {int64(4), int64(1)},
		}))
	})
}

func TestReferencePartitionAddColumnHierarchy(t *testing.T) {
	fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
		}
		run(fixture.Exec("CREATE TABLE pac_root (id int) PARTITION BY RANGE (id)", 0))
		run(fixture.Exec("ALTER TABLE ONLY pac_root ADD COLUMN total_tasks INT NOT NULL DEFAULT 7", 0))
		run(fixture.Exec("CREATE TABLE pac_empty PARTITION OF pac_root FOR VALUES FROM (0) TO (10)", 0))
		run(fixture.Exec("CREATE TABLE pac_branch PARTITION OF pac_root FOR VALUES FROM (10) TO (20) PARTITION BY RANGE (id)", 0))
		// An attached leaf can have different physical attribute numbers from its parent.
		run(fixture.Exec("CREATE TABLE pac_leaf (id int, retired int, total_tasks int NOT NULL DEFAULT 7)", 0))
		run(fixture.Exec("ALTER TABLE pac_leaf DROP COLUMN retired", 0))
		run(fixture.Exec("ALTER TABLE pac_branch ATTACH PARTITION pac_leaf FOR VALUES FROM (10) TO (20)", 0))
		run(fixture.Exec("INSERT INTO pac_root (id) VALUES (11)", 1))

		nodes := []string{"pac_root", "pac_empty", "pac_branch", "pac_leaf"}
		oldRow := []any{int64(11), int64(7)}
		newRow := []any{int64(11), int64(7), int64(9)}
		checkHierarchy := func(run func(fixture.Step), added bool) {
			t.Helper()
			columns, types := []string{"id", "total_tasks"}, []string{"INT4", "INT4"}
			row := oldRow
			if added {
				columns, types = append(columns, "capacity"), append(types, "INT4")
				row = newRow
			}
			for _, node := range nodes {
				var rows [][]any
				if node != "pac_empty" {
					rows = [][]any{row}
				}
				run(fixture.Select("SELECT * FROM "+node+" ORDER BY id", columns, types, rows))
			}
		}

		run(fixture.RangePartitionError("ALTER TABLE ONLY pac_root ADD COLUMN capacity INT NOT NULL DEFAULT 9",
			"42P16", "column must be added to child tables too", fixture.Diagnostic{}))
		run(fixture.RangePartitionError("ALTER TABLE pac_leaf ADD COLUMN capacity INT NOT NULL DEFAULT 9",
			"42809", "cannot add column to a partition", fixture.Diagnostic{}))
		checkHierarchy(run, false)

		// The populated grandchild rejects the null fill after the other candidates are staged.
		run(fixture.RangePartitionError("ALTER TABLE pac_root ADD COLUMN capacity INT NOT NULL DEFAULT NULL",
			"23502", `column "capacity" of relation "pac_leaf" contains null values`,
			fixture.Diagnostic{Schema: "public", Table: "pac_leaf", Column: "capacity"}))
		checkHierarchy(run, false)

		const alter = "ALTER TABLE pac_root ADD COLUMN capacity INT NOT NULL DEFAULT 9"
		tx, err := b.DB.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		inTx := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, tx, b.Recorder, step)
		}
		inTx(fixture.Prepared(fixture.Exec(alter, 0)))
		checkHierarchy(inTx, true)
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		checkHierarchy(run, false)

		run(fixture.Exec(alter, 0))
		checkHierarchy(run, true)
		run(fixture.Select(`SELECT conislocal, coninhcount, conkey::text FROM pg_constraint
WHERE conrelid='pac_leaf'::regclass AND contype='n' AND conkey::text='{4}'`,
			[]string{"conislocal", "coninhcount", "conkey"}, []string{"BOOL", "INT2", "TEXT"},
			[][]any{{false, int64(1), "{4}"}}))
		run(fixture.RangePartitionError(alter, "42701", `column "capacity" of relation "pac_root" already exists`, fixture.Diagnostic{}))
		run(fixture.RangePartitionError("INSERT INTO pac_root VALUES (2, 8, NULL)", "23502",
			`null value in column "capacity" of relation "pac_empty" violates not-null constraint`,
			fixture.Diagnostic{Schema: "public", Table: "pac_empty", Column: "capacity", Detail: "Failing row contains (2, 8, null)."}))
		checkHierarchy(run, true)

		run(fixture.Exec("ALTER TABLE ONLY pac_root ADD COLUMN IF NOT EXISTS capacity INT NOT NULL DEFAULT 99", 0))
		run(fixture.Exec("INSERT INTO pac_root (id) VALUES (3)", 1))
		run(fixture.Select("SELECT * FROM pac_empty",
			[]string{"id", "total_tasks", "capacity"}, []string{"INT4", "INT4", "INT4"},
			[][]any{{int64(3), int64(7), int64(9)}}))
		run(fixture.Exec("INSERT INTO pac_root (id, capacity) VALUES (12, 13)", 1))
		run(fixture.Select("SELECT * FROM pac_leaf ORDER BY id",
			[]string{"id", "total_tasks", "capacity"}, []string{"INT4", "INT4", "INT4"},
			[][]any{newRow, {int64(12), int64(7), int64(13)}}))
	})
}

func TestReferencePartitionAddColumnMixedActions(t *testing.T) {
	fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
		}
		run(fixture.Exec("CREATE TABLE pac_mixed (id int) PARTITION BY RANGE (id)", 0))
		run(fixture.Exec("CREATE TABLE pac_mixed_leaf PARTITION OF pac_mixed FOR VALUES FROM (0) TO (5)", 0))
		run(fixture.Exec("INSERT INTO pac_mixed VALUES (2)", 1))
		const mixed = "ALTER TABLE pac_mixed SET ACCESS METHOD heap, ADD COLUMN total_tasks INT NOT NULL DEFAULT 1"
		if b.PG {
			run(fixture.Exec(mixed, 0))
		} else {
			run(fixture.RangePartitionError(mixed, "0A000", "altering partition hierarchies is unsupported", fixture.Diagnostic{}))
		}
		for _, node := range []string{"pac_mixed", "pac_mixed_leaf"} {
			if b.PG {
				run(partitionAddColumnRows("SELECT * FROM "+node, [][]any{{int64(2), int64(1)}}))
			} else {
				run(fixture.Select("SELECT * FROM "+node, []string{"id"}, []string{"INT4"}, [][]any{{int64(2)}}))
			}
		}
	})
}

func partitionAddColumnRows(query string, rows [][]any) fixture.Step {
	return fixture.Select(query, []string{"id", "total_tasks"}, []string{"INT4", "INT4"}, rows)
}
