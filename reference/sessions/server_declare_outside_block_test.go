//go:build !noservertests

package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// Each unnamed statement is executed before the next Parse replaces it; all
// commands share one executing Sync and therefore one implicit transaction.
func declareExecutingSync(t *testing.T, w *serverWire, commands ...string) []serverFrame {
	t.Helper()
	var packets [][]byte
	for _, sql := range commands {
		packets = append(packets, serverParse("", sql), serverBind("", "", nil, nil), serverExecute("", 0))
	}
	return serverCycle(t, w, packets...)
}

func TestReferenceServerDeclareOutsideBlock(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			w := serverAuthenticated(t, f.DSNFor(b))
			frames := declareExecutingSync(t, w, "DECLARE c1 CURSOR FOR SELECT 1")
			clientEncodingDiagnostic(t, frames, 'E', map[byte]string{
				'S': "ERROR", 'V': "ERROR", 'C': "25P01", 'M': "DECLARE CURSOR can only be used in transaction blocks",
			})
			serverWantCompletions(t, frames)
			serverWantReady(t, frames, 'I')

			frames = w.query(t, "FETCH FORWARD 1 FROM c1")
			clientEncodingDiagnostic(t, frames, 'E', map[byte]string{
				'S': "ERROR", 'V': "ERROR", 'C': "34000", 'M': `cursor "c1" does not exist`,
			})
			serverWantCompletions(t, frames)
			serverWantReady(t, frames, 'I')

			frames = declareExecutingSync(t, w, "DECLARE w CURSOR WITH HOLD FOR SELECT 1")
			serverWantCode(t, frames, "")
			serverWantCompletions(t, frames, "DECLARE CURSOR")
			serverWantReady(t, frames, 'I')
			frames = clientEncodingCommand(t, w, "CLOSE w", "CLOSE CURSOR")
			serverWantReady(t, frames, 'I')

			frames = clientEncodingCommand(t, w, "BEGIN", "BEGIN")
			serverWantReady(t, frames, 'T')
			frames = declareExecutingSync(t, w, "DECLARE c1 CURSOR FOR SELECT 1")
			serverWantCode(t, frames, "")
			serverWantCompletions(t, frames, "DECLARE CURSOR")
			serverWantReady(t, frames, 'T')
			frames = clientEncodingCommand(t, w, "ROLLBACK", "ROLLBACK")
			serverWantReady(t, frames, 'I')
			frames = clientEncodingCommand(t, w, "BEGIN; DECLARE c2 CURSOR FOR SELECT 1; COMMIT", "BEGIN", "DECLARE CURSOR", "COMMIT")
			serverWantReady(t, frames, 'I')
		})
	}
}

func TestReferenceServerTransactionBlockGates(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, probe := range []struct {
				name, sql, severity, message, completion string
			}{
				{"lock", "LOCK TABLE declare_block_gate IN ACCESS SHARE MODE", "ERROR", "LOCK TABLE can only be used in transaction blocks", ""},
				{"set_local", "SET LOCAL application_name = 'declare_block_gate'", "WARNING", "SET LOCAL can only be used in transaction blocks", "SET"},
				{"set_transaction", "SET TRANSACTION ISOLATION LEVEL READ COMMITTED", "WARNING", "SET TRANSACTION can only be used in transaction blocks", "SET"},
				{"set_constraints", "SET CONSTRAINTS ALL DEFERRED", "WARNING", "SET CONSTRAINTS can only be used in transaction blocks", "SET CONSTRAINTS"},
			} {
				t.Run(probe.name, func(t *testing.T) {
					w := serverAuthenticated(t, f.DSNFor(b))
					clientEncodingCommand(t, w, "CREATE TEMP TABLE declare_block_gate (id integer)", "CREATE TABLE")
					frames := declareExecutingSync(t, w, probe.sql)
					tag := byte('N')
					if probe.severity == "ERROR" {
						tag = 'E'
					} else {
						serverWantCode(t, frames, "")
					}
					clientEncodingDiagnostic(t, frames, tag, map[byte]string{
						'S': probe.severity, 'V': probe.severity, 'C': "25P01", 'M': probe.message,
					})
					if probe.completion == "" {
						serverWantCompletions(t, frames)
					} else {
						serverWantCompletions(t, frames, probe.completion)
					}
					serverWantReady(t, frames, 'I')
				})
			}
			t.Run("nested_lock", func(t *testing.T) {
				w := serverAuthenticated(t, f.DSNFor(b))
				clientEncodingCommand(t, w, "CREATE TEMP TABLE declare_nested_lock (id integer)", "CREATE TABLE")
				frames := declareExecutingSync(t, w, "DO $$BEGIN LOCK TABLE declare_nested_lock IN ACCESS SHARE MODE; END$$")
				serverWantCode(t, frames, "")
				serverWantCompletions(t, frames, "DO")
				serverWantReady(t, frames, 'I')
			})
			t.Run("constraint_mode_lifetime", func(t *testing.T) {
				w := serverAuthenticated(t, f.DSNFor(b))
				clientEncodingCommand(t, w, "CREATE TEMP TABLE declare_parent (id integer PRIMARY KEY)", "CREATE TABLE")
				clientEncodingCommand(t, w, "CREATE TEMP TABLE declare_child (id integer REFERENCES declare_parent(id) DEFERRABLE INITIALLY IMMEDIATE)", "CREATE TABLE")
				frames := declareExecutingSync(t, w,
					"SET CONSTRAINTS ALL DEFERRED",
					"INSERT INTO declare_child VALUES (1)",
					"INSERT INTO declare_parent VALUES (1)")
				clientEncodingDiagnostic(t, frames, 'N', map[byte]string{
					'S': "WARNING", 'V': "WARNING", 'C': "25P01", 'M': "SET CONSTRAINTS can only be used in transaction blocks",
				})
				serverWantCode(t, frames, "")
				serverWantCompletions(t, frames, "SET CONSTRAINTS", "INSERT 0 1", "INSERT 0 1")
				serverWantReady(t, frames, 'I')
				frames = clientEncodingCommand(t, w, "SELECT c.id, p.id FROM declare_child c JOIN declare_parent p ON p.id = c.id", "SELECT 1")
				serverWantValues(t, frames, [][]string{{"1", "1"}})
				serverWantReady(t, frames, 'I')
			})
		})
	}
}
