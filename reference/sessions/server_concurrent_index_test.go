//go:build !noservertests

package reference_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceServerConcurrentIndexOrdinaryCycle(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			const table, index = "wire_ci_ordinary", "wire_ci_ordinary_idx"
			actor, peer := openConcurrentIndexWire(t, f.DSNFor(b), table)
			outsideBlockQuery(t, peer, "INSERT INTO "+table+" VALUES (1,'a'),(2,'b'),(3,'c')", 'I', "INSERT 0 3")

			sql := "CREATE INDEX CONCURRENTLY " + index + " ON " + table + " USING hash (k)"
			outsideBlockWantCompletion(t, serverCycle(t, actor, outsideBlockPackets(sql)...), "CREATE INDEX")
			concurrentIndexWireState(t, peer, table, index, [][]string{{"t", "t", "t"}})
			concurrentIndexWirePayload(t, b, peer, table, index, "2", "b")
			outsideBlockWantReuse(t, actor)
		})
	}
}

func TestReferenceServerConcurrentIndexIfNotExistsCompletesBeforeSync(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			const table, index = "wire_ci_skip", "wire_ci_skip_idx"
			actor, peer := openConcurrentIndexWire(t, f.DSNFor(b), table)
			outsideBlockQuery(t, peer, "CREATE INDEX "+index+" ON "+table+" (k)", 'I', "CREATE INDEX")
			identitySQL := "SELECT 'public." + index + "'::regclass::oid"
			frames := outsideBlockQuery(t, peer, identitySQL, 'I', "SELECT 1")
			serverWantTags(t, frames, "TDCZ")
			identity := serverValues(t, frames)

			packets := outsideBlockPackets("CREATE INDEX CONCURRENTLY IF NOT EXISTS " + index + " ON " + table + " (k)")
			flush := serverPacket('H', nil)
			actor.send(t, bytes.Join(append(packets[:3:3], flush), nil))
			serverWantTags(t, []serverFrame{actor.frame(t), actor.frame(t), actor.frame(t)}, "12n")
			actor.send(t, append(packets[3], flush...))
			frames = []serverFrame{actor.frame(t), actor.frame(t)}
			serverWantTags(t, frames, "NC")
			clientEncodingDiagnostic(t, frames, 'N', map[byte]string{
				'S': "NOTICE", 'V': "NOTICE", 'C': "42P07",
				'M': `relation "` + index + `" already exists, skipping`,
			})
			serverWantCompletions(t, frames, "CREATE INDEX")

			// The skip releases the builder lock at Execute, not at Sync.
			serverWantTags(t, outsideBlockQuery(t, peer, "BEGIN", 'T', "BEGIN"), "CZ")
			serverWantTags(t, outsideBlockQuery(t, peer, "LOCK TABLE "+table+" IN SHARE UPDATE EXCLUSIVE MODE NOWAIT", 'T', "LOCK TABLE"), "CZ")
			serverWantTags(t, outsideBlockQuery(t, peer, "ROLLBACK", 'I', "ROLLBACK"), "CZ")
			deadline := time.Now().Add(fixture.Liveness)
			concurrentIndexWireWantQuiet(t, actor, deadline, "before Sync")
			if err := actor.SetReadDeadline(deadline); err != nil {
				t.Fatal(err)
			}

			frames = serverCycle(t, actor)
			serverWantTags(t, frames, "Z")
			serverWantReady(t, frames, 'I')
			serverWantValues(t, outsideBlockQuery(t, peer, identitySQL, 'I', "SELECT 1"), identity)
			concurrentIndexWireState(t, peer, table, index, [][]string{{"t", "t", "t"}})
			outsideBlockWantReuse(t, actor)
		})
	}
}

func TestReferenceServerConcurrentIndexBlockBoundaries(t *testing.T) {
	const primary = "CREATE INDEX CONCURRENTLY cannot run inside a transaction block"
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, boundary := range []string{"explicit", "extended_later", "simple_batch", "extended_parse"} {
				t.Run(boundary, func(t *testing.T) {
					table := "wire_ci_" + boundary
					index := table + "_idx"
					actor, peer := openConcurrentIndexWire(t, f.DSNFor(b), table)
					sql := "CREATE INDEX CONCURRENTLY " + index + " ON " + table + " (k)"
					switch boundary {
					case "explicit":
						serverWantTags(t, outsideBlockQuery(t, actor, "BEGIN", 'T', "BEGIN"), "CZ")
						frames := serverCycle(t, actor, outsideBlockPackets(sql)...)
						outsideBlockWantRefusal(t, frames, 'E', "12nEZ", "25001", primary)
					case "extended_later":
						packets := append(outsideBlockPackets("SELECT 1"), outsideBlockPackets(sql)...)
						frames := serverCycle(t, actor, packets...)
						outsideBlockWantRefusal(t, frames, 'I', "12TDC12nEZ", "25001", primary, "SELECT 1")
						outsideBlockWantOne(t, frames[:5])
					case "simple_batch":
						frames := clientEncodingQuery(t, actor, "SELECT 1; "+sql)
						outsideBlockWantRefusal(t, frames, 'I', "TDCEZ", "25001", primary, "SELECT 1")
						outsideBlockWantOne(t, frames[:3])
					case "extended_parse":
						frames := serverCycle(t, actor, serverParse("", "SELECT 1; "+sql))
						outsideBlockWantRefusal(t, frames, 'I', "EZ", "42601", "cannot insert multiple commands into a prepared statement")
					}
					concurrentIndexWireState(t, peer, table, index, nil)
					if boundary == "explicit" {
						serverWantTags(t, outsideBlockQuery(t, actor, "ROLLBACK", 'I', "ROLLBACK"), "CZ")
					}
					outsideBlockWantReuse(t, actor)
				})
			}
		})
	}
}

func TestReferenceServerConcurrentIndexPublication(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			const table, index = "wire_ci_publication", "wire_ci_publication_idx"
			dsn := f.DSNFor(b)
			actor, peer := openConcurrentIndexWire(t, dsn, table)
			// Wire cleanups are LIFO: on failure the old reader must close first.
			reader := serverAuthenticated(t, dsn)
			outsideBlockQuery(t, peer, "INSERT INTO "+table+" VALUES (2,'before')", 'I', "INSERT 0 1")
			outsideBlockQuery(t, peer, "CREATE TABLE wire_ci_snapshot (k integer)", 'I', "CREATE TABLE")
			outsideBlockQuery(t, peer, "INSERT INTO wire_ci_snapshot VALUES (1)", 'I', "INSERT 0 1")
			serverWantTags(t, outsideBlockQuery(t, reader, "BEGIN ISOLATION LEVEL REPEATABLE READ", 'T', "BEGIN"), "CZ")
			outsideBlockRows(t, reader, "SELECT k FROM wire_ci_snapshot", 'T', [][]string{{"1"}})

			deadline := time.Now().Add(fixture.Liveness)
			if err := peer.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			packets := outsideBlockPackets("CREATE INDEX CONCURRENTLY " + index + " ON " + table + " USING hash (k)")
			flush := serverPacket('H', nil)
			actor.send(t, bytes.Join(append(packets[:3:3], flush), nil))
			serverWantTags(t, []serverFrame{actor.frame(t), actor.frame(t), actor.frame(t)}, "12n")
			actor.send(t, append(packets[3], flush...))

			progress := fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_stat_progress_create_index WHERE pid = %d AND phase = 'waiting for old snapshots' AND current_locker_pid = %d)", actor.pid, reader.pid)
			for {
				if !time.Now().Before(deadline) {
					t.Fatal("concurrent index did not reach the old-snapshot wait")
				}
				concurrentIndexWireWantQuiet(t, actor, deadline, "before old-snapshot release")
				frames := outsideBlockQuery(t, peer, progress, 'I', "SELECT 1")
				if values := serverValues(t, frames); len(values) == 1 && len(values[0]) == 1 && values[0][0] == "t" {
					break
				}
				serverWantValues(t, frames, [][]string{{"f"}})
			}
			concurrentIndexWireState(t, peer, table, index, [][]string{{"t", "f", "t"}})
			concurrentIndexWireWantQuiet(t, actor, deadline, "before old-snapshot release")
			serverWantTags(t, outsideBlockQuery(t, reader, "ROLLBACK", 'I', "ROLLBACK"), "CZ")
			if err := actor.SetReadDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			frames := []serverFrame{actor.frame(t)}
			serverWantTags(t, frames, "C")
			serverWantCompletions(t, frames, "CREATE INDEX")

			// Flush delivered CommandComplete, not the final catalog commit.
			concurrentIndexWireState(t, peer, table, index, [][]string{{"t", "f", "t"}})
			outsideBlockQuery(t, peer, "INSERT INTO "+table+" VALUES (4,'after')", 'I', "INSERT 0 1")
			frames = serverCycle(t, actor)
			serverWantTags(t, frames, "Z")
			serverWantReady(t, frames, 'I')
			concurrentIndexWireState(t, peer, table, index, [][]string{{"t", "t", "t"}})
			frames = outsideBlockQuery(t, peer, "SELECT k + 0 AS k FROM "+table+" ORDER BY k", 'I', "SELECT 2")
			serverWantTags(t, frames, "TDDCZ")
			wantColumns := []serverColumn{{name: "k", oid: 23, length: 4, typmod: -1}}
			if got := serverColumns(t, frames); !slices.Equal(got, wantColumns) {
				t.Fatalf("publication key metadata %+v want %+v", got, wantColumns)
			}
			serverWantValues(t, frames, [][]string{{"2"}, {"4"}})
			concurrentIndexWirePayload(t, b, peer, table, index, "4", "after")
			outsideBlockWantReuse(t, actor)
		})
	}
}

func TestReferenceServerConcurrentIndexRetiresSiblingPortal(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			const table, index = "wire_ci_sibling", "wire_ci_sibling_idx"
			const statement, portal = "ci_sibling_statement", "ci_sibling_portal"
			cleanupConcurrentIndexWireTable(t, b, table)
			actor, peer := openConcurrentIndexWire(t, f.DSNFor(b), table)
			outsideBlockQuery(t, peer, "INSERT INTO "+table+" (k) VALUES (1)", 'I', "INSERT 0 1")

			packets := [][]byte{serverParse(statement, "SELECT 1"), serverBind(portal, statement, nil, nil)}
			packets = append(packets, outsideBlockPackets("CREATE INDEX CONCURRENTLY "+index+" ON "+table+" (k)")...)
			actor.send(t, bytes.Join(append(packets, serverPacket('H', nil)), nil))
			var completed [6]serverFrame
			for i := range completed {
				completed[i] = actor.frame(t)
			}
			serverWantTags(t, completed[:], "1212nC")
			serverWantCompletions(t, completed[:], "CREATE INDEX")
			concurrentIndexWireState(t, peer, table, index, [][]string{{"t", "f", "t"}})

			// The descriptor commit retired the unexecuted sibling, so this
			// error aborts the pending validity update but not the build.
			frames := serverCycle(t, actor, serverDescribe('P', portal))
			outsideBlockWantRefusal(t, frames, 'I', "EZ", "34000", `portal "`+portal+`" does not exist`)
			concurrentIndexWireState(t, peer, table, index, [][]string{{"t", "f", "t"}})

			// The portal is gone, but its prepared definition survives.
			frames = serverCycle(t, actor, serverBind(portal, statement, nil, nil), serverDescribe('P', portal), serverExecute(portal, 0))
			serverWantTags(t, frames, "2TDCZ")
			serverWantCompletions(t, frames, "SELECT 1")
			serverWantReady(t, frames, 'I')
			outsideBlockWantOne(t, frames)
		})
	}
}

func TestReferenceServerConcurrentIndexUniqueFailure(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			const table = "wire_ci_duplicate"
			cleanupConcurrentIndexWireTable(t, b, table)
			actor, peer := openConcurrentIndexWire(t, f.DSNFor(b), table)
			outsideBlockQuery(t, peer, "INSERT INTO "+table+" (k) VALUES (1),(1)", 'I', "INSERT 0 2")
			modes := []string{"simple", "extended"}
			for _, mode := range modes {
				if !t.Run(mode, func(t *testing.T) {
					index := table + "_" + mode + "_idx"
					sql := "CREATE UNIQUE INDEX CONCURRENTLY " + index + " ON " + table + " (k)"
					var frames []serverFrame
					if mode == "extended" {
						frames = serverCycle(t, actor, outsideBlockPackets(sql)...)
						serverWantTags(t, frames, "12nEZ")
					} else {
						frames = clientEncodingQuery(t, actor, sql)
						serverWantTags(t, frames, "EZ")
					}
					clientEncodingDiagnostic(t, frames, 'E', map[byte]string{
						'S': "ERROR", 'V': "ERROR", 'C': "23505",
						'M': `could not create unique index "` + index + `"`,
						'D': "Key (k)=(1) is duplicated.",
						's': "public", 't': table, 'n': index,
					})
					serverWantReady(t, frames, 'I')
					concurrentIndexWireState(t, peer, table, index, [][]string{{"f", "f", "t"}})
					outsideBlockWantReuse(t, actor)
				}) {
					return
				}
			}
			outsideBlockQuery(t, peer, "INSERT INTO "+table+" (k) VALUES (1)", 'I', "INSERT 0 1")
			outsideBlockRows(t, peer, "SELECT k FROM "+table+" ORDER BY k", 'I', [][]string{{"1"}, {"1"}, {"1"}})
			for _, mode := range modes {
				index := table + "_" + mode + "_idx"
				outsideBlockQuery(t, peer, "DROP INDEX "+index, 'I', "DROP INDEX")
				concurrentIndexWireState(t, peer, table, index, nil)
			}
		})
	}
}

func cleanupConcurrentIndexWireTable(t *testing.T, b fixture.Backend, table string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
		defer cancel()
		if _, err := b.DB.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			t.Errorf("remove concurrent index failure fixture: %v", err)
		}
	})
}

func openConcurrentIndexWire(t *testing.T, dsn, table string) (actor, peer *serverWire) {
	t.Helper()
	actor = serverAuthenticated(t, dsn)
	peer = serverAuthenticated(t, dsn)
	outsideBlockQuery(t, peer, "CREATE TABLE "+table+" (k integer, payload text)", 'I', "CREATE TABLE")
	return actor, peer
}

func concurrentIndexWireState(t *testing.T, peer *serverWire, table, index string, want [][]string) {
	t.Helper()
	outsideBlockRows(t, peer, `SELECT i.indisready, i.indisvalid, i.indislive
		FROM pg_catalog.pg_index i
		JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_catalog.pg_class parent ON parent.oid = i.indrelid AND parent.relnamespace = n.oid
		WHERE n.nspname = 'public' AND c.relname = '`+index+`' AND parent.relname = '`+table+`'`, 'I', want)
}

func concurrentIndexWirePayload(t *testing.T, b fixture.Backend, peer *serverWire, table, index, key, payload string) {
	t.Helper()
	for _, setting := range []string{"enable_seqscan", "enable_bitmapscan", "enable_indexonlyscan"} {
		outsideBlockQuery(t, peer, "SET "+setting+"=off", 'I', "SET")
	}
	sql := "SELECT payload || '' AS payload FROM " + table + " WHERE k = " + key
	plan := serverValues(t, outsideBlockQuery(t, peer, "EXPLAIN (COSTS OFF) "+sql, 'I', "EXPLAIN"))
	lines := make([]string, 0, len(plan))
	for _, row := range plan {
		if len(row) != 1 {
			t.Fatalf("expected one EXPLAIN column: %v", plan)
		}
		lines = append(lines, strings.TrimSpace(row[0]))
	}
	if b.PG {
		if !slices.Contains(lines, "Index Scan using "+index+" on "+table) || !slices.Contains(lines, "Index Cond: (k = "+key+")") {
			t.Fatalf("expected PostgreSQL hash index scan on %s: %v", index, plan)
		}
	} else if !slices.Contains(lines, "Access Method: Hash Candidates") || !slices.Contains(lines, "Index: "+index) || slices.Contains(lines, "Access Method: Full Scan") {
		t.Fatalf("expected native hash candidates from %s: %v", index, plan)
	}
	frames := outsideBlockQuery(t, peer, sql, 'I', "SELECT 1")
	serverWantTags(t, frames, "TDCZ")
	clientEncodingRow(t, frames, []string{"payload"}, []uint32{25}, []int16{0}, []byte(payload))
}

func concurrentIndexWireWantQuiet(t *testing.T, actor *serverWire, deadline time.Time, when string) {
	t.Helper()
	// Peek so that short observation deadlines never consume partial frames.
	pollDeadline := time.Now().Add(time.Millisecond)
	if deadline.Before(pollDeadline) {
		pollDeadline = deadline
	}
	if err := actor.SetReadDeadline(pollDeadline); err != nil {
		t.Fatal(err)
	}
	if _, err := actor.in.Peek(1); err != nil {
		if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
			return
		}
		t.Fatalf("index actor %s: %v", when, err)
	}
	if err := actor.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	t.Fatalf("index actor responded %s: %s", when, clientEncodingTranscript([]serverFrame{actor.frame(t)}))
}
