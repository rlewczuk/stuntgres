//go:build !noservertests

package reference_test

import (
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func TestServerDescribeSQLCursor(t *testing.T) {
	query := func(t *testing.T, w *serverWire, sql string, ready byte) []serverFrame {
		t.Helper()
		frames := w.query(t, sql)
		serverWantCode(t, frames, "")
		serverWantReady(t, frames, ready)
		return frames
	}

	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			t.Run("in transaction", func(t *testing.T) {
				w := serverAuthenticated(t, f.DSNFor(b))
				query(t, w, "BEGIN", 'T')
				query(t, w, "DECLARE cur1 CURSOR FOR SELECT 1 AS one, 'x'::text AS two", 'T')

				frames := serverCycle(t, w, serverDescribe('P', "cur1"))
				serverWantTags(t, frames, "TZ")
				serverWantCode(t, frames, "")
				serverWantReady(t, frames, 'T')
				want := []serverColumn{
					{"one", 0, 0, 23, 4, -1, 0},
					{"two", 0, 0, 25, -1, -1, 0},
				}
				if got := serverColumns(t, frames); !reflect.DeepEqual(got, want) {
					t.Fatalf("cursor metadata %+v want %+v", got, want)
				}

				frames = query(t, w, "FETCH ALL FROM cur1", 'T')
				serverWantValues(t, frames, [][]string{{"1", "x"}})
				query(t, w, "ROLLBACK", 'I')
			})

			t.Run("with hold after commit", func(t *testing.T) {
				w := serverAuthenticated(t, f.DSNFor(b))
				query(t, w, "BEGIN", 'T')
				query(t, w, "DECLARE cur2 CURSOR WITH HOLD FOR SELECT 2 AS h", 'T')
				query(t, w, "COMMIT", 'I')

				frames := serverCycle(t, w, serverDescribe('P', "cur2"))
				serverWantTags(t, frames, "TZ")
				serverWantCode(t, frames, "")
				serverWantReady(t, frames, 'I')
				want := []serverColumn{{"h", 0, 0, 23, 4, -1, 0}}
				if got := serverColumns(t, frames); !reflect.DeepEqual(got, want) {
					t.Fatalf("held cursor metadata %+v want %+v", got, want)
				}
				query(t, w, "CLOSE cur2", 'I')
			})

			t.Run("unknown portal", func(t *testing.T) {
				w := serverAuthenticated(t, f.DSNFor(b))
				query(t, w, "BEGIN", 'T')

				frames := serverCycle(t, w, serverDescribe('P', "nosuch"))
				serverWantTags(t, frames, "EZ")
				serverWantCode(t, frames, "34000")
				if got := serverFields(frames[0].body)['M']; got != `portal "nosuch" does not exist` {
					t.Fatalf("primary diagnostic %q want %q", got, `portal "nosuch" does not exist`)
				}
				serverWantReady(t, frames, 'E')
				query(t, w, "ROLLBACK", 'I')
			})

			t.Run("closed cursor", func(t *testing.T) {
				w := serverAuthenticated(t, f.DSNFor(b))
				query(t, w, "BEGIN", 'T')
				query(t, w, "DECLARE cur1 CURSOR FOR SELECT 1 AS one, 'x'::text AS two", 'T')
				query(t, w, "CLOSE cur1", 'T')

				frames := serverCycle(t, w, serverDescribe('P', "cur1"))
				serverWantTags(t, frames, "EZ")
				serverWantCode(t, frames, "34000")
				if got := serverFields(frames[0].body)['M']; got != `portal "cur1" does not exist` {
					t.Fatalf("primary diagnostic %q want %q", got, `portal "cur1" does not exist`)
				}
				serverWantReady(t, frames, 'E')
				query(t, w, "ROLLBACK", 'I')
			})

			t.Run("aborted transaction", func(t *testing.T) {
				w := serverAuthenticated(t, f.DSNFor(b))
				query(t, w, "BEGIN", 'T')
				query(t, w, "DECLARE cur1 CURSOR FOR SELECT 1 AS one, 'x'::text AS two", 'T')
				frames := w.query(t, "SELECT missing_column")
				serverWantCode(t, frames, "42703")
				serverWantReady(t, frames, 'E')

				frames = serverCycle(t, w, serverDescribe('P', "cur1"))
				serverWantTags(t, frames, "EZ")
				serverWantCode(t, frames, "25P02")
				const message = "current transaction is aborted, commands ignored until end of transaction block"
				if got := serverFields(frames[0].body)['M']; got != message {
					t.Fatalf("primary diagnostic %q want %q", got, message)
				}
				serverWantReady(t, frames, 'E')
				query(t, w, "ROLLBACK", 'I')
			})
		})
	}
}
