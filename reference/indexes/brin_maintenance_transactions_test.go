package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceBrinMaintenanceTransactions(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			defer conn.ExecContext(p.Ctx, "ROLLBACK")
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }
			brinMaintenanceSeed(run)
			newValues := func(count int64) {
				run(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", count))
			}
			for _, begin := range []string{"BEGIN", "BEGIN READ ONLY"} {
				run(fixture.Exec(begin, 0))
				run(brinMaintenanceDesum(0))
				run(fixture.Exec("ROLLBACK", 0))
				newValues(1)
				newValues(0)
				run(brinMaintenanceDesum(0))
				run(fixture.Exec(begin, 0))
				newValues(1)
				run(fixture.Exec("ROLLBACK", 0))
				newValues(0)
			}
			// A completed earlier volatile call survives a later expression error.
			run(fixture.Error("SELECT brin_desummarize_range('bx',0), brin_summarize_range('bx',-1)", "22003"))
			newValues(1)
			// Own deletion cannot exclude retained authoritative values from shared bounds.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("DELETE FROM t WHERE id=2", 1))
			run(brinMaintenanceDesum(0))
			newValues(1)
			run(fixture.Exec("ROLLBACK", 0))
			brinMaintenanceQuery(run)
			// Metadata overlays do not replace storage and cannot undo maintenance.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("SAVEPOINT original", 0))
			run(fixture.Exec("ALTER INDEX bx RENAME TO renamed_bx", 0))
			run(fixture.Select("SELECT brin_desummarize_range('renamed_bx',0) AS result", []string{"result"}, []string{"VOID"}, [][]any{{""}}))
			run(fixture.Exec("ROLLBACK TO original", 0))
			newValues(1)
			run(fixture.Exec("COMMIT", 0))
			// Private storage created before a savepoint survives with its effects.
			run(fixture.Exec("DROP INDEX bx", 0))
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("CREATE INDEX bx ON t USING brin(n)", 0))
			run(fixture.Exec("SAVEPOINT built", 0))
			run(brinMaintenanceDesum(0))
			run(fixture.Exec("ROLLBACK TO built", 0))
			newValues(1)
			run(brinMaintenanceDesum(0))
			run(fixture.Exec("COMMIT", 0))
			newValues(1)
			// Replacement storage is discarded, leaving the original incarnation.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("SAVEPOINT old_storage", 0))
			run(fixture.Exec("REINDEX INDEX bx", 0))
			run(brinMaintenanceDesum(0))
			run(fixture.Exec("ROLLBACK TO old_storage", 0))
			newValues(0)
			run(fixture.Exec("COMMIT", 0))
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("SAVEPOINT no_index", 0))
			run(fixture.Exec("CREATE INDEX transient_bx ON t USING brin(n)", 0))
			run(fixture.Select("SELECT brin_desummarize_range('transient_bx',0) AS result", []string{"result"}, []string{"VOID"}, [][]any{{""}}))
			run(fixture.Exec("ROLLBACK TO no_index", 0))
			run(fixture.Exec("COMMIT", 0))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname='transient_bx'", []string{"relname"}, []string{"NAME"}, nil))
			run(fixture.Exec("CREATE TEMP TABLE temp_brin(n INT)", 0))
			run(fixture.Exec("INSERT INTO temp_brin VALUES(11)", 1))
			run(fixture.Exec("CREATE INDEX temp_bx ON temp_brin USING brin(n)", 0))
			run(fixture.Exec("BEGIN READ ONLY", 0))
			run(fixture.Select("SELECT brin_desummarize_range('temp_bx',0) AS result", []string{"result"}, []string{"VOID"}, [][]any{{""}}))
			run(fixture.Exec("ROLLBACK", 0))
			run(brinMaintenanceChanged("SELECT brin_summarize_new_values('temp_bx') AS changed", int64(1)))
		})
	}
}
