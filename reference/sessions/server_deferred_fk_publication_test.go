//go:build !noservertests

package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceServerDeferredForeignKeyPublication(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			w := serverAuthenticated(t, f.DSNFor(b))
			clientEncodingCommand(t, w, "CREATE TEMP TABLE deferred_publish_parent (id integer PRIMARY KEY)", "CREATE TABLE")
			clientEncodingCommand(t, w, "CREATE TEMP TABLE deferred_publish_child (id integer CONSTRAINT deferred_publish_fk REFERENCES deferred_publish_parent(id) DEFERRABLE INITIALLY DEFERRED)", "CREATE TABLE")
			namespace := clientEncodingCommand(t, w, "SELECT n.nspname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.oid = 'deferred_publish_child'::regclass", "SELECT 1")
			names := serverValues(t, namespace)
			if len(names) != 1 || len(names[0]) != 1 {
				t.Fatalf("child namespace: %v", names)
			}
			execute := func(commands ...string) []serverFrame {
				var packets [][]byte
				for _, sql := range commands {
					packets = append(packets, serverParse("", sql), serverBind("", "", nil, nil), serverExecute("", 0))
				}
				return serverCycle(t, w, packets...)
			}
			rows := func(want ...[]string) {
				frames := clientEncodingCommand(t, w, "SELECT c.id, p.id FROM deferred_publish_child c FULL JOIN deferred_publish_parent p ON p.id = c.id ORDER BY c.id NULLS LAST, p.id", "SELECT 1")
				serverWantValues(t, frames, want)
				serverWantReady(t, frames, 'I')
			}

			// Both executions finish before Sync validates and publishes the one
			// implicit transaction. The child must see its later private parent.
			frames := execute("INSERT INTO deferred_publish_child VALUES (1)", "INSERT INTO deferred_publish_parent VALUES (1)")
			serverWantCode(t, frames, "")
			serverWantCompletions(t, frames, "INSERT 0 1", "INSERT 0 1")
			serverWantReady(t, frames, 'I')
			rows([]string{"1", "1"})

			// A failed terminal check rolls back every earlier completion in the
			// cycle and leaves the physical session ready for a fresh transaction.
			frames = execute("INSERT INTO deferred_publish_parent VALUES (2)", "INSERT INTO deferred_publish_child VALUES (3)")
			clientEncodingDiagnostic(t, frames, 'E', map[byte]string{
				'S': "ERROR", 'V': "ERROR", 'C': "23503",
				'M': `insert or update on table "deferred_publish_child" violates foreign key constraint "deferred_publish_fk"`,
				'D': "Key (id)=(3) is not present in table \"deferred_publish_parent\".",
				's': names[0][0], 't': "deferred_publish_child", 'n': "deferred_publish_fk",
			})
			serverWantCompletions(t, frames, "INSERT 0 1", "INSERT 0 1")
			serverWantReady(t, frames, 'I')
			rows([]string{"1", "1"})

			frames = execute("INSERT INTO deferred_publish_child VALUES (2)", "INSERT INTO deferred_publish_parent VALUES (2)")
			serverWantCode(t, frames, "")
			serverWantCompletions(t, frames, "INSERT 0 1", "INSERT 0 1")
			serverWantReady(t, frames, 'I')
			frames = clientEncodingCommand(t, w, "SELECT c.id, p.id FROM deferred_publish_child c JOIN deferred_publish_parent p ON p.id = c.id ORDER BY c.id", "SELECT 2")
			serverWantValues(t, frames, [][]string{{"1", "1"}, {"2", "2"}})
			serverWantReady(t, frames, 'I')

			// The simple-query message uses the same terminal validation owner.
			frames = clientEncodingCommand(t, w, "INSERT INTO deferred_publish_child VALUES (4); INSERT INTO deferred_publish_parent VALUES (4)", "INSERT 0 1", "INSERT 0 1")
			serverWantReady(t, frames, 'I')
			frames = clientEncodingCommand(t, w, "SELECT c.id, p.id FROM deferred_publish_child c FULL JOIN deferred_publish_parent p ON p.id = c.id ORDER BY c.id NULLS LAST, p.id", "SELECT 3")
			serverWantValues(t, frames, [][]string{{"1", "1"}, {"2", "2"}, {"4", "4"}})
			serverWantReady(t, frames, 'I')
		})
	}
}
