package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceAccessMethodCapabilities(t *testing.T) {
	amBackends(t, []string{"am_cap_hash", "am_cap_gist"}, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec(`CREATE ACCESS METHOD am_cap_hash TYPE INDEX HANDLER pg_catalog.hashhandler`, 0))
		run(fixture.Prepared(fixture.Exec(`CREATE ACCESS METHOD am_cap_gist TYPE INDEX HANDLER pg_catalog.gisthandler`, 0)))
		run(fixture.Exec(`CREATE TABLE am_cap_rows(n integer, payload integer)`, 0))
		run(fixture.Exec(`INSERT INTO am_cap_rows VALUES(7,8)`, 1))
		for _, name := range []string{"am_cap_hash", "am_cap_gist"} {
			oid := classRoundtripIdentity(t, p.Ctx, conn, `SELECT oid::bigint FROM pg_am WHERE amname=$1`, name)
			run(amCount(`SELECT count(*) FROM pg_opclass WHERE opcmethod=$1::oid`, 0, oid))
		}
		// GiST resolves a key's class before checking its order. Alias
		// diagnostics must retain the declared, not physical, method name.
		const gistMissingDefault = `data type integer has no default operator class for access method "am_cap_gist"`
		for _, tc := range []struct {
			q, code, message, hint string
		}{
			{`CREATE UNIQUE INDEX am_cap_failed ON am_cap_rows USING am_cap_hash(n)`, "0A000", `access method "am_cap_hash" does not support unique indexes`, ""},
			{`CREATE INDEX am_cap_failed ON am_cap_rows USING am_cap_hash(n) INCLUDE(payload)`, "0A000", `access method "am_cap_hash" does not support included columns`, ""},
			{`CREATE INDEX am_cap_failed ON am_cap_rows USING am_cap_hash(n,payload)`, "0A000", `access method "am_cap_hash" does not support multicolumn indexes`, ""},
			{`CREATE UNIQUE INDEX am_cap_failed ON am_cap_rows USING am_cap_gist(n)`, "0A000", `access method "am_cap_gist" does not support unique indexes`, ""},
			{`CREATE INDEX am_cap_failed ON am_cap_rows USING am_cap_gist(n DESC)`, "42704", gistMissingDefault, compoundMissingDefaultHint},
			{`CREATE INDEX am_cap_failed ON am_cap_rows USING am_cap_gist(n NULLS FIRST)`, "42704", gistMissingDefault, compoundMissingDefaultHint},
		} {
			t.Run(tc.q, func(t *testing.T) {
				run := func(s fixture.Step) {
					fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
				}
				d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
				d.Hint = tc.hint
				for _, prepared := range []bool{false, true} {
					s := fixture.ErrorDiagnostic(tc.q, d)
					s.Prepared, s.ErrorStage = prepared, "execute"
					run(s)
					run(amCount(`SELECT count(*) FROM pg_class WHERE relname='am_cap_failed'`, 0))
					run(amCount(`SELECT count(*) FROM pg_am WHERE amname IN ('am_cap_hash','am_cap_gist')`, 2))
					run(fixture.Select(`SELECT n,payload FROM am_cap_rows`, []string{"n", "payload"}, []string{"INT4", "INT4"}, [][]any{{int64(7), int64(8)}}))
				}
			})
		}
	})
}
