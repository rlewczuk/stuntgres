//go:build !noservertests

package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceServerVacuumOutsideBlock(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			w := serverAuthenticated(t, f.DSNFor(b))
			const vacuum = "VACUUM server_vacuum_outside_block"
			const rows = "SELECT v FROM server_vacuum_outside_block ORDER BY v"
			query := func(q string, ready byte, tags ...string) []serverFrame {
				t.Helper()
				frames := clientEncodingCommand(t, w, q, tags...)
				serverWantReady(t, frames, ready)
				return frames
			}
			extended := func(q string) []serverFrame {
				t.Helper()
				return serverCycle(t, w, serverParse("", q), serverBind("", "", nil, nil), serverDescribe('P', ""), serverExecute("", 0))
			}
			vacuumOutsideBlock := func() {
				t.Helper()
				frames := extended(vacuum)
				serverWantCode(t, frames, "")
				serverWantTags(t, frames, "12nCZ")
				serverWantCompletions(t, frames, "VACUUM")
				serverWantReady(t, frames, 'I')
			}
			blockError := func(frames []serverFrame, ready byte, tags string, completions ...string) {
				t.Helper()
				clientEncodingDiagnostic(t, frames, 'E', map[byte]string{
					'S': "ERROR", 'V': "ERROR", 'C': "25001", 'M': "VACUUM cannot run inside a transaction block",
				})
				serverWantTags(t, frames, tags)
				serverWantCompletions(t, frames, completions...)
				serverWantReady(t, frames, ready)
			}

			query("CREATE TABLE server_vacuum_outside_block(v integer)", 'I', "CREATE TABLE")
			query("INSERT INTO server_vacuum_outside_block VALUES (1), (2)", 'I', "INSERT 0 2")
			query("SET application_name = 'vacuum outside block'", 'I', "SET")
			wantRows := [][]string{{"1"}, {"2"}}
			wantSetting := [][]string{{"vacuum outside block"}}
			serverWantValues(t, query(rows, 'I', "SELECT 2"), wantRows)
			serverWantValues(t, query("SHOW application_name", 'I', "SHOW"), wantSetting)
			vacuumOutsideBlock()

			query("BEGIN", 'T', "BEGIN")
			blockError(extended(vacuum), 'E', "12nEZ")
			query("ROLLBACK", 'I', "ROLLBACK")
			blockError(w.query(t, "INSERT INTO server_vacuum_outside_block VALUES (3); "+vacuum), 'I', "CEZ", "INSERT 0 1")

			vacuumOutsideBlock()
			frames := extended(rows)
			serverWantCode(t, frames, "")
			serverWantCompletions(t, frames, "SELECT 2")
			serverWantValues(t, frames, wantRows)
			serverWantReady(t, frames, 'I')
			serverWantValues(t, query("SHOW application_name", 'I', "SHOW"), wantSetting)
		})
	}
}
