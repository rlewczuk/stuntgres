package reference_test

import (
	"fmt"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

func TestReferenceBrinMaintenanceDiagnostics(t *testing.T) {
	brinIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		brinMaintenanceSeed(run)
		run(fixture.Exec("CREATE INDEX ordinary_idx ON t(n)", 0))
		for _, tc := range []struct{ query, code, message string }{
			{"SELECT brin_summarize_new_values('ordinary_idx')", "42809", `"ordinary_idx" is not a BRIN index`},
			{"SELECT brin_summarize_range('t',0)", "42809", `"t" is not an index`},
			{"SELECT brin_desummarize_range('ordinary_idx',-1)", "22003", "block number out of range: -1"},
			{"SELECT brin_summarize_range('bx',-1)", "22003", "block number out of range: -1"},
			{"SELECT brin_summarize_range('bx',4294967296)", "22003", "block number out of range: 4294967296"},
			{"SELECT brin_desummarize_range('bx',4294967295)", "22003", "block number out of range: 4294967295"},
			{"SELECT brin_summarize_new_values(4294967294::oid::regclass)", "XX000", "could not open relation with OID 4294967294"},
		} {
			want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
			run(fixture.ErrorDiagnostic(tc.query, want))
			stmt, err := b.DB.PrepareContext(p.Ctx, tc.query)
			if err != nil {
				t.Fatal("runtime guard ran during Prepare", err)
			}
			fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: tc.query}, b.Recorder, fixture.ErrorDiagnostic(tc.query, want))
			if err := stmt.Close(); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct{ query, signature string }{
			{"SELECT brin_summarize_new_values()", "brin_summarize_new_values()"},
			{"SELECT brin_summarize_range('bx')", "brin_summarize_range(unknown)"},
			{"SELECT brin_summarize_range('bx',true)", "brin_summarize_range(unknown, boolean)"},
			{"SELECT brin_summarize_range('bx','0'::text)", "brin_summarize_range(unknown, text)"},
			{"SELECT brin_summarize_new_values('bx',0)", "brin_summarize_new_values(unknown, integer)"},
			{"SELECT brin_summarize_new_value('bx')", "brin_summarize_new_value(unknown)"},
			{"SELECT brin_summarize_new_values(index => 'bx')", "brin_summarize_new_values(index => unknown)"},
		} {
			want := fixture.ControlsReferenceDiagnostic("42883", "function "+tc.signature+" does not exist")
			want.Hint = "No function matches the given name and argument types. You might need to add explicit type casts."
			want.Position = fixture.Position(8)
			run(fixture.ErrorDiagnostic(tc.query, want))
			run(fixture.Prepared(fixture.ErrorDiagnostic(tc.query, want)))
		}
		malformed := "SELECT /* é */ brin_summarize_range('bx',)"
		syntax := fixture.ControlsReferenceDiagnostic("42601", `syntax error at or near ")"`)
		syntax.Position = fixture.Position(utf8.RuneCountInString(malformed))
		run(fixture.ErrorDiagnostic(malformed, syntax))
		run(fixture.Prepared(fixture.ErrorDiagnostic(malformed, syntax)))
		for _, prepared := range []bool{false, true} {
			s := fixture.Error("SELECT brin_summarize_range('missing_brin_relation'::regclass,NULL::bigint)", "42P01")
			if prepared {
				s = fixture.Prepared(s)
			}
			run(s)
		}
		for _, block := range []int64{-1, 4294967296} {
			query := "SELECT brin_summarize_range($1::regclass,$2::bigint)"
			stmt, err := b.DB.PrepareContext(p.Ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			want := fixture.ControlsReferenceDiagnostic("22003", fmt.Sprintf("block number out of range: %d", block))
			fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: query}, b.Recorder, fixture.ErrorDiagnostic(query, want, "bx", block))
			stmt.Close()
		}
		run(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(0)))
		brinMaintenanceQuery(run)
	})
}
