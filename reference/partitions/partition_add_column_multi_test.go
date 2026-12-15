package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePartitionAddColumnMultiAtomicity(t *testing.T) {
	fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
		}
		run(fixture.Exec("CREATE TABLE ma_root (k int) PARTITION BY RANGE(k)", 0))
		run(fixture.Exec("CREATE TABLE ma_branch PARTITION OF ma_root FOR VALUES FROM (0) TO (5) PARTITION BY RANGE(k)", 0))
		run(fixture.Exec("CREATE TABLE ma_leaf PARTITION OF ma_branch FOR VALUES FROM (0) TO (5)", 0))
		run(fixture.Exec("INSERT INTO ma_root VALUES (1)", 1))
		nodes := []string{"ma_root", "ma_branch", "ma_leaf"}
		rows := func(run func(fixture.Step), cols, types []string, row []any) {
			t.Helper()
			for _, node := range nodes {
				run(fixture.Select("SELECT * FROM "+node, cols, types, [][]any{row}))
			}
		}
		base := func(run func(fixture.Step)) {
			t.Helper()
			rows(run, []string{"k"}, []string{"INT4"}, []any{int64(1)})
		}
		base(run)
		for _, prepared := range []bool{false, true} {
			for _, c := range []struct {
				query, code, msg string
				fields           fixture.Diagnostic
			}{
				{"ALTER TABLE ma_root ADD COLUMN first int, ADD COLUMN bad int NOT NULL DEFAULT NULL", "23502", `column "bad" of relation "ma_leaf" contains null values`, fixture.Diagnostic{Schema: "public", Table: "ma_leaf", Column: "bad"}},
				{"ALTER TABLE ma_root ADD COLUMN first int, ADD COLUMN dup int, ADD COLUMN dup int", "42701", `column "dup" of relation "ma_root" already exists`, fixture.Diagnostic{}},
			} {
				step := fixture.RangePartitionError(c.query, c.code, c.msg, c.fields)
				if prepared {
					step = fixture.Prepared(step)
				}
				run(step)
				base(run)
			}
		}
		success := "ALTER TABLE ma_root ADD COLUMN first int, ADD COLUMN second int NOT NULL DEFAULT 4"
		tx, err := b.DB.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		inTx := func(step fixture.Step) { fixture.RunStep(t, p.Ctx, tx, b.Recorder, step) }
		inTx(fixture.Prepared(fixture.Exec(success, 0)))
		extCols, extTypes := []string{"k", "first", "second"}, []string{"INT4", "INT4", "INT4"}
		extRow := []any{int64(1), nil, int64(4)}
		rows(inTx, extCols, extTypes, extRow)
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		base(run)
		run(fixture.Exec(success, 0))
		rows(run, extCols, extTypes, extRow)
		for _, node := range nodes {
			fixture.TableDDLMetadata(t, p.Ctx, b.DB, b.PG, false, "SELECT * FROM "+node, extCols, extTypes, []bool{true, true, false}, 1)
		}
		run(fixture.Select(`SELECT conislocal, coninhcount, conkey::text FROM pg_constraint WHERE conrelid='ma_leaf'::regclass AND contype='n'`,
			[]string{"conislocal", "coninhcount", "conkey"}, []string{"BOOL", "INT2", "TEXT"},
			[][]any{{false, int64(1), "{3}"}}))
	})
}

func TestReferencePartitionAddColumnMultiBoundaries(t *testing.T) {
	fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(step fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
		}
		run(fixture.Exec("CREATE TABLE mb_root (k int) PARTITION BY RANGE(k)", 0))
		run(fixture.Exec("CREATE TABLE mb_leaf PARTITION OF mb_root FOR VALUES FROM (0) TO (5)", 0))
		run(fixture.Exec("INSERT INTO mb_root VALUES (1)", 1))
		for _, c := range []struct{ query, code, msg string }{
			{"ALTER TABLE ONLY mb_root ADD COLUMN a int, ADD COLUMN b int", "42P16", "column must be added to child tables too"},
			{"ALTER TABLE mb_leaf ADD COLUMN a int, ADD COLUMN b int", "42809", "cannot add column to a partition"},
		} {
			run(fixture.RangePartitionError(c.query, c.code, c.msg, fixture.Diagnostic{}))
			for _, node := range []string{"mb_root", "mb_leaf"} {
				run(fixture.Select("SELECT * FROM "+node, []string{"k"}, []string{"INT4"}, [][]any{{int64(1)}}))
			}
		}
		for i, inner := range []string{"ADD CHECK (a > 0)", "ALTER COLUMN k SET DEFAULT 2"} {
			name := "mb_m" + string(rune('0'+i))
			run(fixture.Exec("CREATE TABLE "+name+" (k int) PARTITION BY RANGE(k)", 0))
			run(fixture.Exec("CREATE TABLE "+name+"_leaf PARTITION OF "+name+" FOR VALUES FROM (0) TO (5)", 0))
			query := "ALTER TABLE " + name + " ADD COLUMN a int, " + inner
			cols, types := []string{"k"}, []string{"INT4"}
			if b.PG {
				run(fixture.Exec(query, 0))
				cols, types = append(cols, "a"), append(types, "INT4")
			} else {
				run(fixture.RangePartitionError(query, "0A000", "altering partition hierarchies is unsupported", fixture.Diagnostic{}))
			}
			for _, node := range []string{name, name + "_leaf"} {
				run(fixture.Select("SELECT * FROM "+node, cols, types, [][]any{}))
			}
		}
	})
}
