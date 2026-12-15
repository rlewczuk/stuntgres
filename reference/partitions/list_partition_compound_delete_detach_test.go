package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionCompoundDeletePendingSource(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := listCompoundDeleteRun(t, p, b, b.DB)
			run(fixture.Exec("CREATE TABLE dc_source(id int,payload text) PARTITION BY LIST(id)", 0))
			run(fixture.Exec("CREATE TABLE dc_source_keep PARTITION OF dc_source FOR VALUES IN (1)", 0))
			run(fixture.Exec("CREATE TABLE dc_source_pending PARTITION OF dc_source FOR VALUES IN (2)", 0))
			run(fixture.Exec("INSERT INTO dc_source VALUES (1,'kept'),(2,'detached')", 2))
			run(fixture.Exec("CREATE TABLE dc_target(id int) PARTITION BY LIST(id)", 0))
			run(fixture.Exec("CREATE TABLE dc_target_keep PARTITION OF dc_target FOR VALUES IN (1)", 0))
			run(fixture.Exec("CREATE TABLE dc_target_default PARTITION OF dc_target DEFAULT", 0))
			run(fixture.Exec("INSERT INTO dc_target VALUES (1),(2)", 2))

			keep, pending := []any{int64(1), "kept"}, []any{int64(2), "detached"}
			sourceRows := func(table string, rows ...[]any) fixture.Step {
				return fixture.Select("SELECT id,payload FROM "+table+" ORDER BY id",
					[]string{"id", "payload"}, []string{"INT4", "TEXT"}, rows)
			}
			targetRows := func(rows ...[]any) fixture.Step {
				return fixture.Select("SELECT id FROM dc_target ORDER BY id", []string{"id"}, []string{"INT4"}, rows)
			}
			targetOne, targetTwo := []any{int64(1)}, []any{int64(2)}

			reader := fixture.PartitionDetachConn(t, p, b)
			pid := fixture.PartitionDetachPID(t, p, b, reader)
			blocker, err := reader.BeginTx(p.Ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if err != nil {
				t.Fatal(err)
			}
			defer blocker.Rollback()
			listCompoundDeleteRun(t, p, b, blocker)(sourceRows("dc_source", keep, pending))
			w := fixture.StartPartitionDetachWorker(t, p, b, "ALTER TABLE dc_source DETACH PARTITION dc_source_pending CONCURRENTLY", false)
			fixture.PartitionDetachPending(t, p, b, "dc_source", "dc_source_pending", w.PID, pid, w.Finished)

			for _, trial := range []struct{ name, query string }{
				{"using", "DELETE FROM dc_target d USING dc_source s WHERE s.id=d.id"},
				{"exists", "DELETE FROM dc_target d WHERE EXISTS(SELECT 1 FROM dc_source s WHERE s.id=d.id)"},
			} {
				t.Run(trial.name, func(t *testing.T) {
					tx, err := b.DB.BeginTx(p.Ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					check := listCompoundDeleteRun(t, p, b, tx)
					check(fixture.Exec(trial.query, 1))
					check(targetRows(targetTwo))
					check(sourceRows("dc_source", keep))
					if err := tx.Rollback(); err != nil {
						t.Fatal(err)
					}
					listCompoundDeleteRun(t, p, b, b.DB)(targetRows(targetOne, targetTwo))
				})
			}

			if err := blocker.Commit(); err != nil {
				t.Fatal(err)
			}
			fixture.AssertPartitionDetachSuccess(t, w.Join())
			run(fixture.PartitionDetachGraph("dc_source", "dc_source_pending", false, false))
			run(sourceRows("dc_source", keep))
			run(sourceRows("dc_source_pending", pending))
		})
	}
}
