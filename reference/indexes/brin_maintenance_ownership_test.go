package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func brinMaintenanceOwnership(t *testing.T, held bool) {
	fixture.RoleReferenceCleanup(t, []string{"brin_maint_owner", "brin_maint_other", "brin_maint_member"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			defer conn.ExecContext(p.Ctx, "RESET SESSION AUTHORIZATION")
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }
			brinMaintenanceSeed(run)
			for _, q := range []string{"CREATE ROLE brin_maint_owner", "CREATE ROLE brin_maint_other", "CREATE ROLE brin_maint_member INHERIT", "GRANT brin_maint_owner TO brin_maint_member", "ALTER TABLE t OWNER TO brin_maint_owner", "GRANT USAGE ON SCHEMA public TO brin_maint_owner,brin_maint_other,brin_maint_member"} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("GRANT MAINTAIN ON t TO brin_maint_other", 0))
			query := "SELECT brin_summarize_range($1::regclass,$2::bigint) AS changed"
			stmt, err := conn.PrepareContext(p.Ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			call := func(step fixture.Step) {
				if held {
					fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: query}, b.Recorder, step)
				} else {
					run(step)
					run(fixture.Prepared(step))
				}
			}
			for _, role := range []string{"brin_maint_owner", "brin_maint_other", "brin_maint_member", "brin_maint_owner"} {
				run(fixture.Exec("SET SESSION AUTHORIZATION "+role, 0))
				if role == "brin_maint_other" {
					call(fixture.ErrorDiagnostic(query, fixture.ControlsReferenceDiagnostic("42501", "must be owner of index bx"), "bx", int64(0)))
					run(fixture.ErrorDiagnostic("SELECT brin_desummarize_range('bx',0)", fixture.ControlsReferenceDiagnostic("42501", "must be owner of index bx")))
					run(fixture.ErrorDiagnostic("SELECT brin_summarize_new_values('bx')", fixture.ControlsReferenceDiagnostic("42501", "must be owner of index bx")))
					run(fixture.ErrorDiagnostic("SELECT brin_summarize_range('bx',-1)", fixture.ControlsReferenceDiagnostic("22003", "block number out of range: -1")))
				} else {
					call(brinMaintenanceChanged(query, int64(0), "bx", int64(0)))
				}
				run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
			}
			run(brinMaintenanceDesum(0))
			run(brinMaintenanceChanged(query, int64(1), "bx", int64(0)))
		})
	}
}
func TestReferenceBrinMaintenanceOwnership(t *testing.T)     { brinMaintenanceOwnership(t, false) }
func TestReferenceBrinMaintenanceHeldExecution(t *testing.T) { brinMaintenanceOwnership(t, true) }
