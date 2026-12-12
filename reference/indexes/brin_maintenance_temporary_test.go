package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceBrinMaintenanceTemporary(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"brin_temp_other", "brin_temp_owner"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			owner, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			peer, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			defer peer.ExecContext(p.Ctx, "RESET SESSION AUTHORIZATION")
			defer owner.ExecContext(p.Ctx, "RESET SESSION AUTHORIZATION")
			runOwner := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, owner, b.Recorder, s) }
			runPeer := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, peer, b.Recorder, s) }
			runOwner(fixture.Exec("CREATE ROLE brin_temp_owner", 0))
			runOwner(fixture.Exec("SET SESSION AUTHORIZATION brin_temp_owner", 0))
			runOwner(fixture.Exec("CREATE TEMP TABLE temp_brin(n INT)", 0))
			runOwner(fixture.Exec("CREATE INDEX temp_bx ON temp_brin USING brin(n)", 0))
			var oid int64
			if err := owner.QueryRowContext(p.Ctx, "SELECT 'temp_bx'::regclass::oid::bigint").Scan(&oid); err != nil {
				t.Fatal(err)
			}
			for _, actor := range []string{"DEFAULT", "brin_temp_owner"} {
				if actor == "DEFAULT" {
					runPeer(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
				} else {
					runPeer(fixture.Exec("SET SESSION AUTHORIZATION "+actor, 0))
				}
				for _, query := range []string{"SELECT brin_summarize_new_values($1::oid::regclass)", "SELECT brin_summarize_range($1::oid::regclass,4294967294)", "SELECT brin_desummarize_range($1::oid::regclass,0)"} {
					want := fixture.ControlsReferenceDiagnostic("0A000", "cannot access temporary tables of other sessions")
					runPeer(fixture.ErrorDiagnostic(query, want, oid))
					runPeer(fixture.Prepared(fixture.ErrorDiagnostic(query, want, oid)))
					held, err := peer.PrepareContext(p.Ctx, query)
					if err != nil {
						t.Fatal(err)
					}
					fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: peer, Statement: held, SQL: query}, b.Recorder, fixture.ErrorDiagnostic(query, want, oid))
					held.Close()
				}
			}
			runPeer(fixture.Select("SELECT brin_summarize_range($1::oid::regclass,NULL::bigint) AS changed", []string{"changed"}, []string{"INT4"}, [][]any{{nil}}, oid))
			runPeer(fixture.ErrorDiagnostic("SELECT brin_summarize_range($1::oid::regclass,-1)", fixture.ControlsReferenceDiagnostic("22003", "block number out of range: -1"), oid))
			runPeer(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
			runPeer(fixture.Exec("CREATE ROLE brin_temp_other", 0))
			runPeer(fixture.Exec("SET SESSION AUTHORIZATION brin_temp_other", 0))
			runPeer(fixture.ErrorDiagnostic("SELECT brin_summarize_range($1::oid::regclass,0)", fixture.ControlsReferenceDiagnostic("42501", "must be owner of index temp_bx"), oid))
			runPeer(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
			runOwner(brinMaintenanceChanged("SELECT brin_summarize_new_values('temp_bx') AS changed", int64(0)))
		})
	}
}
