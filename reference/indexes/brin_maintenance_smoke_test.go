package reference_test

import (
	"bytes"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceBrinMaintenanceSmoke(t *testing.T) {
	brinIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		brinMaintenanceSeed(run)
		run(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(0)))
		brinMaintenanceQuery(run)
		run(brinMaintenanceDesum(0))
		query := "SELECT pg_catalog.brin_summarize_range($1::regclass,$2::bigint) AS changed"
		stmt, err := b.DB.PrepareContext(p.Ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		for _, count := range []int64{1, 0} {
			fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: query}, b.Recorder, brinMaintenanceChanged(query, count, "bx", int64(0)))
		}
		for range 2 {
			run(brinMaintenanceDesum(0))
		}
		brinMaintenanceQuery(run)
		for _, count := range []int64{1, 0} {
			run(brinMaintenanceChanged("SELECT brin_summarize_range('bx',4294967295) AS changed", count))
		}
		run(brinMaintenanceChanged("SELECT brin_summarize_range(NULL::regclass,-1) AS changed", nil))
		run(fixture.ErrorDiagnostic("SELECT brin_desummarize_range('bx',4294967295)", fixture.ControlsReferenceDiagnostic("22003", "block number out of range: 4294967295")))
		conn, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for _, step := range []fixture.Step{fixture.Exec("BEGIN READ ONLY", 0), brinMaintenanceDesum(0), fixture.Exec("ROLLBACK", 0)} {
			fixture.RunStep(t, p.Ctx, conn, b.Recorder, step)
		}
		run(brinMaintenanceChanged("SELECT brin_summarize_range('bx',0) AS changed", int64(1)))
		brinMaintenanceQuery(run)
		if b.PG {
			return
		}
		run(brinMaintenanceDesum(0))
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		destination := fixture.NewFixture(t, false, true)
		if err := stuntgres.Restore(destination.Ctx, destination.Native, &dump); err != nil {
			t.Fatal(err)
		}
		drun := func(s fixture.Step) {
			fixture.RunStep(t, destination.Ctx, destination.Memory, destination.MemoryRecord, s)
		}
		for _, count := range []int64{1, 0} {
			drun(brinMaintenanceChanged("SELECT brin_summarize_range('bx',0) AS changed", count))
		}
		drun(fixture.Exec("INSERT INTO t VALUES(6,13)", 1))
		drun(brinIndexIDs("n>=4", 2, 3, 5, 6))
	})
}
