//go:build !noservertests

package reference_test

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

type outsideBlockUtility struct {
	name, tag, blockName string
	// notice: the applied command reports one notice before its completion.
	notice bool
}

var outsideBlockUtilities = [...]outsideBlockUtility{
	{name: "create_database", tag: "CREATE DATABASE"},
	{name: "drop_database", tag: "DROP DATABASE"},
	{name: "alter_system", tag: "ALTER SYSTEM"},
	{name: "discard_all", tag: "DISCARD ALL"},
	{name: "cluster", tag: "CLUSTER"},
	{name: "detach_concurrently", tag: "ALTER TABLE", blockName: "ALTER TABLE ... DETACH CONCURRENTLY"},
	{name: "vacuum", tag: "VACUUM"},
	{name: "create_index_concurrently", tag: "CREATE INDEX", blockName: "CREATE INDEX CONCURRENTLY"},
	{name: "drop_index_concurrently", tag: "DROP INDEX", blockName: "DROP INDEX CONCURRENTLY"},
	{name: "reindex_concurrently", tag: "REINDEX", blockName: "REINDEX CONCURRENTLY"},
	{name: "drop_tablespace", tag: "DROP TABLESPACE", notice: true},
	{name: "database_tablespace", tag: "ALTER DATABASE", blockName: "ALTER DATABASE SET TABLESPACE"},
}

func TestReferenceServerOutsideBlockUtilitiesOrdinaryCycle(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, utility := range outsideBlockUtilities {
				t.Run(utility.name, func(t *testing.T) {
					actor, sql, verify := openOutsideBlockUtility(t, f, b, utility, "ordinary")
					frames := serverCycle(t, actor, outsideBlockPackets(sql)...)
					applied := b.PG || utility.tag != "ALTER SYSTEM"
					if utility.notice {
						serverWantCode(t, frames, "")
						serverWantTags(t, frames, "12nNCZ")
						serverWantCompletions(t, frames, utility.tag)
					} else if applied {
						outsideBlockWantCompletion(t, frames, utility.tag)
					} else {
						outsideBlockWantRefusal(t, frames, 'I', "12nEZ", "0A000", "ALTER SYSTEM is not allowed in this environment")
					}
					outsideBlockWantReuse(t, actor)
					verify(t, applied)
				})
			}
		})
	}
}

func TestReferenceServerOutsideBlockUtilitiesBlockBoundaries(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, utility := range outsideBlockUtilities {
				t.Run(utility.name, func(t *testing.T) {
					blockName := utility.blockName
					if blockName == "" {
						blockName = utility.tag
					}
					primary := blockName + " cannot run inside a transaction block"
					nested := blockName + " cannot be executed from a function"
					for _, boundary := range []string{"explicit", "simple_batch", "extended_later", "sql_execute", "sql_execute_extended", "extended_do"} {
						t.Run(boundary, func(t *testing.T) {
							actor, sql, verify := openOutsideBlockUtility(t, f, b, utility, boundary)
							switch boundary {
							case "explicit":
								serverWantTags(t, outsideBlockQuery(t, actor, "BEGIN", 'T', "BEGIN"), "CZ")
								frames := serverCycle(t, actor, outsideBlockPackets(sql)...)
								outsideBlockWantRefusal(t, frames, 'E', "12nEZ", "25001", primary)
								serverWantTags(t, outsideBlockQuery(t, actor, "ROLLBACK", 'I', "ROLLBACK"), "CZ")
							case "simple_batch":
								frames := actor.query(t, "SELECT 1; "+sql)
								outsideBlockWantRefusal(t, frames, 'I', "TDCEZ", "25001", primary, "SELECT 1")
								outsideBlockWantOne(t, frames[:3])
							case "extended_later":
								packets := append(outsideBlockPackets("SELECT 1"), outsideBlockPackets(sql)...)
								frames := serverCycle(t, actor, packets...)
								outsideBlockWantRefusal(t, frames, 'I', "12TDC12nEZ", "25001", primary, "SELECT 1")
								outsideBlockWantOne(t, frames[:5])
							case "sql_execute", "sql_execute_extended":
								// SQL EXECUTE runs a wire-prepared utility as a function would.
								serverWantTags(t, serverCycle(t, actor, serverParse("outside_held", sql)), "1Z")
								if boundary == "sql_execute" {
									frames := actor.query(t, "EXECUTE outside_held")
									outsideBlockWantRefusal(t, frames, 'I', "EZ", "25001", nested)
								} else {
									frames := serverCycle(t, actor, outsideBlockPackets("EXECUTE outside_held")...)
									outsideBlockWantRefusal(t, frames, 'I', "12nEZ", "25001", nested)
								}
							case "extended_do":
								frames := serverCycle(t, actor, outsideBlockPackets("DO $do$BEGIN EXECUTE $q$"+sql+"$q$; END$do$")...)
								serverWantTags(t, frames, "12nEZ")
								serverWantReady(t, frames, 'I')
								clientEncodingError(t, frames, "25001", nested,
									"SQL statement \""+sql+"\"\nPL/pgSQL function inline_code_block line 1 at EXECUTE")
							}
							outsideBlockWantReuse(t, actor)
							verify(t, false)
						})
					}
				})
			}
		})
	}
}

// A block-only command that keeps its transaction commits it at once, so another
// one can follow in the cycle. One that restarts its transaction leaves the last
// one open until Sync, so the next command is refused.
func TestReferenceServerOutsideBlockUtilitiesPipeline(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
			defer cancel()
			drop := func() {
				for _, name := range []string{"wire_pipe_a", "wire_pipe_b"} {
					if _, err := b.DB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+name); err != nil {
						t.Errorf("drop %s: %v", name, err)
					}
				}
			}
			defer drop()
			for _, first := range []struct {
				name, sql, tag string
				commits        bool
				setup          []string
			}{
				{name: "create_database", sql: "CREATE DATABASE wire_pipe_a", tag: "CREATE DATABASE", commits: true},
				{name: "drop_database", sql: "DROP DATABASE wire_pipe_a", tag: "DROP DATABASE", commits: true, setup: []string{"CREATE DATABASE wire_pipe_a"}},
				{name: "drop_database_missing", sql: "DROP DATABASE IF EXISTS wire_pipe_a", tag: "DROP DATABASE", commits: true},
				{name: "database_tablespace", sql: "ALTER DATABASE wire_pipe_a SET TABLESPACE pg_default", tag: "ALTER DATABASE", commits: true, setup: []string{"CREATE DATABASE wire_pipe_a"}},
				{name: "drop_tablespace", sql: "DROP TABLESPACE IF EXISTS wire_pipe_none", tag: "DROP TABLESPACE", commits: true},
				{name: "discard_all", sql: "DISCARD ALL", tag: "DISCARD ALL", commits: true},
				{name: "commit_prepared", sql: "COMMIT PREPARED 'wire_pipe'", tag: "COMMIT PREPARED", commits: true, setup: []string{"BEGIN", "INSERT INTO wire_pipe VALUES (1)", "PREPARE TRANSACTION 'wire_pipe'"}},
				{name: "rollback_prepared", sql: "ROLLBACK PREPARED 'wire_pipe'", tag: "ROLLBACK PREPARED", commits: true, setup: []string{"BEGIN", "INSERT INTO wire_pipe VALUES (1)", "PREPARE TRANSACTION 'wire_pipe'"}},
				{name: "create_index_existing", sql: "CREATE INDEX CONCURRENTLY IF NOT EXISTS wire_pipe_idx ON wire_pipe (v)", tag: "CREATE INDEX", commits: true},
				{name: "create_index_temporary", sql: "CREATE INDEX CONCURRENTLY ON wire_pipe_temp (v)", tag: "CREATE INDEX", commits: true},
				{name: "drop_index_missing", sql: "DROP INDEX CONCURRENTLY IF EXISTS wire_pipe_none", tag: "DROP INDEX", commits: true},
				{name: "reindex_temporary", sql: "REINDEX TABLE CONCURRENTLY wire_pipe_temp", tag: "REINDEX", commits: true},
				{name: "reindex_no_index", sql: "REINDEX TABLE CONCURRENTLY wire_pipe_bare", tag: "REINDEX", commits: true},
				{name: "vacuum", sql: "VACUUM wire_pipe", tag: "VACUUM"},
				{name: "cluster", sql: "CLUSTER", tag: "CLUSTER"},
				{name: "reindex_schema", sql: "REINDEX SCHEMA wire_pipe_empty", tag: "REINDEX"},
				{name: "create_index", sql: "CREATE INDEX CONCURRENTLY ON wire_pipe (v)", tag: "CREATE INDEX"},
				{name: "drop_index", sql: "DROP INDEX CONCURRENTLY wire_pipe_idx", tag: "DROP INDEX"},
				{name: "reindex", sql: "REINDEX TABLE CONCURRENTLY wire_pipe", tag: "REINDEX"},
				{name: "detach", sql: "ALTER TABLE wire_pipe_parent DETACH PARTITION wire_pipe_child CONCURRENTLY", tag: "ALTER TABLE"},
			} {
				for _, second := range []struct{ sql, tag string }{
					{"VACUUM wire_pipe", "VACUUM"}, {"CREATE DATABASE wire_pipe_b", "CREATE DATABASE"},
					{"DISCARD ALL", "DISCARD ALL"}, {"CLUSTER", "CLUSTER"},
				} {
					t.Run(first.name+"/"+strings.ReplaceAll(second.tag, " ", "_"), func(t *testing.T) {
						drop()
						actor := serverAuthenticated(t, f.DSNFor(b))
						for _, sql := range append([]string{
							"DROP TABLE IF EXISTS wire_pipe, wire_pipe_bare, wire_pipe_parent, wire_pipe_child", "DROP SCHEMA IF EXISTS wire_pipe_empty",
							"CREATE SCHEMA wire_pipe_empty", "CREATE TABLE wire_pipe (v int)", "CREATE INDEX wire_pipe_idx ON wire_pipe (v)",
							"CREATE TABLE wire_pipe_bare (v int)", "CREATE TEMP TABLE wire_pipe_temp (v int)", "CREATE INDEX ON wire_pipe_temp (v)",
							"CREATE TABLE wire_pipe_parent (v int) PARTITION BY RANGE (v)",
							"CREATE TABLE wire_pipe_child PARTITION OF wire_pipe_parent FOR VALUES FROM (0) TO (10)",
						}, first.setup...) {
							serverWantCode(t, actor.query(t, sql), "")
						}
						packets := append(outsideBlockPackets(first.sql), outsideBlockPackets(second.sql)...)
						// After an ordinary command the cycle has a transaction again.
						packets = append(append(packets, outsideBlockPackets("SELECT 1")...), outsideBlockPackets("VACUUM wire_pipe")...)
						frames := serverCycle(t, actor, packets...)
						want, refused := []string{first.tag}, second.tag
						if first.commits {
							want, refused = append(want, second.tag, "SELECT 1"), "VACUUM"
						}
						clientEncodingDiagnostic(t, frames, 'E', map[byte]string{'S': "ERROR", 'V': "ERROR", 'C': "25001",
							'M': refused + " cannot run inside a transaction block"})
						serverWantCompletions(t, frames, want...)
						serverWantReady(t, frames, 'I')
						outsideBlockWantReuse(t, actor)
					})
				}
			}
		})
	}
}

// Two-phase completion is refused before the transaction identifier is read.
func TestReferenceServerOutsideBlockUtilitiesPreparedCompletion(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			actor := serverAuthenticated(t, f.DSNFor(b))
			for _, kind := range []string{"COMMIT", "ROLLBACK"} {
				name := "outside_" + strings.ToLower(kind)
				serverWantTags(t, serverCycle(t, actor, serverParse(name, kind+" PREPARED 'wire_outside_none'")), "1Z")
				frames := actor.query(t, "EXECUTE "+name)
				outsideBlockWantRefusal(t, frames, 'I', "EZ", "25001", kind+" PREPARED cannot be executed from a function")
				outsideBlockWantReuse(t, actor)
			}
		})
	}
}

func TestReferenceServerOutsideBlockUtilitiesDetachPublication(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			dsn := f.DSNFor(b)
			peer := serverAuthenticated(t, dsn)
			actor := serverAuthenticated(t, dsn)
			// LIFO wire cleanup closes the reader first, releasing its lock even on failure.
			reader := serverAuthenticated(t, dsn)
			partition := seedOutsideBlockDetach(t, peer, "publication")
			serverWantTags(t, outsideBlockQuery(t, reader, "BEGIN", 'T', "BEGIN"), "CZ")
			outsideBlockRows(t, reader, partition.parentRows(), 'T', [][]string{{"1"}})

			deadline := time.Now().Add(fixture.Liveness)
			if err := actor.SetReadDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			if err := peer.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			packets := outsideBlockPackets(partition.detachSQL())
			flush := serverPacket('H', nil)
			// Drain the setup replies so Flush after Execute can reveal an early terminal response.
			// Neither Flush ends the extended cycle; the actor will not receive Sync yet.
			actor.send(t, bytes.Join(append(packets[:3:3], flush), nil))
			var frames []serverFrame
			for _, want := range []byte("12n") {
				frame := actor.frame(t)
				frames = append(frames, frame)
				if frame.tag != want {
					t.Fatalf("detach setup expected %c: %s", want, clientEncodingTranscript(frames))
				}
			}
			actor.send(t, append(packets[3], flush...))
			for {
				if !time.Now().Before(deadline) {
					t.Fatal("concurrent detach did not publish its pending edge while the old reader was held")
				}
				outsideBlockWantDetachWaiting(t, actor, deadline)
				state := outsideBlockQuery(t, peer, partition.edgeSQL(), 'I', "SELECT 1")
				if values := serverValues(t, state); len(values) == 1 && len(values[0]) == 1 && values[0][0] == "t" {
					break
				}
				serverWantValues(t, state, [][]string{{"f"}})
			}
			outsideBlockRows(t, peer, partition.parentRows(), 'I', nil)
			outsideBlockRows(t, peer, partition.edgeSQL(), 'I', [][]string{{"t"}})
			outsideBlockWantDetachWaiting(t, actor, deadline)

			serverWantTags(t, outsideBlockQuery(t, reader, "ROLLBACK", 'I', "ROLLBACK"), "CZ")
			if err := actor.SetReadDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			frames = append(frames, actor.frame(t))
			serverWantTags(t, frames, "12nC")
			serverWantCompletions(t, frames, "ALTER TABLE")

			// Execute has completed, but only Sync should publish the final phase.
			outsideBlockRows(t, peer, partition.edgeSQL(), 'I', [][]string{{"t"}})
			frames = serverCycle(t, actor)
			serverWantTags(t, frames, "Z")
			serverWantReady(t, frames, 'I')
			partition.verify(t, peer, true)
			outsideBlockWantReuse(t, actor)
		})
	}
}

func TestReferenceServerOutsideBlockUtilitiesDetachNestedBlock(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, tc := range []struct {
				name          string
				missingParent bool
				firstExtended bool
			}{
				{name: "valid_parent"},
				{name: "missing_parent", missingParent: true},
				{name: "first_extended_do", firstExtended: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					dsn := f.DSNFor(b)
					peer := serverAuthenticated(t, dsn)
					actor := serverAuthenticated(t, dsn)
					partition := seedOutsideBlockDetach(t, peer, "nested_"+tc.name)
					target := partition
					if tc.missingParent {
						target.parent += "_missing"
					}
					sql := target.detachSQL()

					doSQL := "DO $$\nBEGIN\n  " + sql + ";\nEND\n$$"
					primary := "ALTER TABLE ... DETACH CONCURRENTLY cannot run inside a transaction block"
					tags, ready := "EZ", byte('E')
					var frames []serverFrame
					if tc.firstExtended {
						frames = serverCycle(t, actor, outsideBlockPackets(doSQL)...)
						primary = "ALTER TABLE ... DETACH CONCURRENTLY cannot be executed from a function"
						tags, ready = "12nEZ", 'I'
					} else {
						serverWantTags(t, outsideBlockQuery(t, actor, "BEGIN", 'T', "BEGIN"), "CZ")
						frames = actor.query(t, doSQL)
					}
					clientEncodingError(t, frames, "25001", primary,
						"SQL statement \""+sql+"\"\nPL/pgSQL function inline_code_block line 3 at SQL statement")
					serverWantTags(t, frames, tags)
					serverWantReady(t, frames, ready)

					if !tc.firstExtended {
						serverWantTags(t, outsideBlockQuery(t, actor, "ROLLBACK", 'I', "ROLLBACK"), "CZ")
					}
					partition.verify(t, peer, false)
					outsideBlockWantReuse(t, actor)
				})
			}
		})
	}
}

func outsideBlockWantDetachWaiting(t *testing.T, actor *serverWire, deadline time.Time) {
	t.Helper()
	// Peek, not a partial frame read: a timeout cannot consume response bytes.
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
		t.Fatalf("detach actor before old reader release: %v", err)
	}
	if err := actor.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	t.Fatalf("detach actor responded before old reader release: %s", clientEncodingTranscript([]serverFrame{actor.frame(t)}))
}

func outsideBlockPackets(sql string) [][]byte {
	return [][]byte{serverParse("", sql), serverBind("", "", nil, nil), serverDescribe('P', ""), serverExecute("", 0)}
}

func outsideBlockWantCompletion(t *testing.T, frames []serverFrame, tag string) {
	t.Helper()
	serverWantCode(t, frames, "")
	serverWantTags(t, frames, "12nCZ")
	serverWantCompletions(t, frames, tag)
	serverWantReady(t, frames, 'I')
}

func outsideBlockWantRefusal(t *testing.T, frames []serverFrame, ready byte, tags, code, primary string, completions ...string) {
	t.Helper()
	clientEncodingDiagnostic(t, frames, 'E', map[byte]string{'S': "ERROR", 'V': "ERROR", 'C': code, 'M': primary})
	serverWantTags(t, frames, tags)
	serverWantCompletions(t, frames, completions...)
	serverWantReady(t, frames, ready)
}

func outsideBlockWantOne(t *testing.T, frames []serverFrame) {
	t.Helper()
	clientEncodingRow(t, frames, []string{"?column?"}, []uint32{23}, []int16{0}, []byte("1"))
}

func outsideBlockWantReuse(t *testing.T, actor *serverWire) {
	t.Helper()
	frames := serverCycle(t, actor, outsideBlockPackets("SELECT 1")...)
	serverWantTags(t, frames, "12TDCZ")
	outsideBlockWantOne(t, frames)
	serverWantCompletions(t, frames, "SELECT 1")
	serverWantReady(t, frames, 'I')
}

func outsideBlockQuery(t *testing.T, w *serverWire, sql string, ready byte, tag string) []serverFrame {
	t.Helper()
	frames := clientEncodingCommand(t, w, sql, tag)
	serverWantReady(t, frames, ready)
	return frames
}

func outsideBlockRows(t *testing.T, w *serverWire, sql string, ready byte, rows [][]string) {
	t.Helper()
	serverWantValues(t, outsideBlockQuery(t, w, sql, ready, "SELECT "+strconv.Itoa(len(rows))), rows)
}

func openOutsideBlockUtility(t *testing.T, f *fixture.ServerFixture, b fixture.Backend, utility outsideBlockUtility, suffix string) (*serverWire, string, func(*testing.T, bool)) {
	t.Helper()
	dsn := f.DSNFor(b)
	actor := serverAuthenticated(t, dsn)
	peer := serverAuthenticated(t, dsn)
	sql, verify := utility.seed(t, b, actor, peer, suffix)
	verify(t, false)
	return actor, sql, verify
}

func (u outsideBlockUtility) seed(t *testing.T, b fixture.Backend, actor, peer *serverWire, suffix string) (string, func(*testing.T, bool)) {
	t.Helper()
	switch u.tag {
	case "CREATE DATABASE", "DROP DATABASE":
		name := "wire_outside_" + u.name + "_" + suffix
		t.Cleanup(func() {
			// The pool connects to the fixture database, never to the target or the actor.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := b.DB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+name); err != nil {
				t.Errorf("database cleanup %s: %v", name, err)
			}
		})
		dropping := u.tag == "DROP DATABASE"
		if dropping {
			outsideBlockQuery(t, peer, "CREATE DATABASE "+name, 'I', "CREATE DATABASE")
		}
		return u.tag + " " + name, func(t *testing.T, applied bool) {
			t.Helper()
			count := "0"
			if dropping != applied {
				count = "1"
			}
			outsideBlockRows(t, peer, "SELECT count(*) FROM pg_database WHERE datname = '"+name+"'", 'I', [][]string{{count}})
		}
	case "ALTER SYSTEM":
		const key = "stuntgres_wire_utility.probe"
		return "ALTER SYSTEM RESET " + key, func(t *testing.T, _ bool) {
			t.Helper()
			outsideBlockRows(t, peer, "SELECT current_setting('"+key+"', true) IS NULL", 'I', [][]string{{"t"}})
		}
	case "DISCARD ALL":
		const table = "wire_outside_temp"
		outsideBlockQuery(t, actor, "CREATE TEMP TABLE "+table+"(v integer)", 'I', "CREATE TABLE")
		outsideBlockQuery(t, actor, "INSERT INTO "+table+" VALUES (1)", 'I', "INSERT 0 1")
		return u.tag, func(t *testing.T, applied bool) {
			t.Helper()
			absent := "f"
			if applied {
				absent = "t"
			}
			outsideBlockRows(t, actor, "SELECT to_regclass('pg_temp."+table+"') IS NULL", 'I', [][]string{{absent}})
			if !applied {
				outsideBlockRows(t, actor, "SELECT v FROM pg_temp."+table, 'I', [][]string{{"1"}})
			}
		}
	case "CLUSTER":
		table := "wire_outside_cluster_" + suffix
		index := table + "_idx"
		outsideBlockQuery(t, peer, "CREATE TABLE "+table+"(v integer)", 'I', "CREATE TABLE")
		outsideBlockQuery(t, peer, "INSERT INTO "+table+" VALUES (2), (1)", 'I', "INSERT 0 2")
		outsideBlockQuery(t, peer, "CREATE INDEX "+index+" ON "+table+"(v)", 'I', "CREATE INDEX")
		outsideBlockQuery(t, peer, "ALTER TABLE "+table+" CLUSTER ON "+index, 'I', "ALTER TABLE")
		return u.tag, func(t *testing.T, _ bool) {
			t.Helper()
			outsideBlockRows(t, peer, "SELECT v FROM "+table+" ORDER BY v", 'I', [][]string{{"1"}, {"2"}})
			outsideBlockRows(t, peer, "SELECT indisclustered FROM pg_index WHERE indexrelid = '"+index+"'::regclass AND indrelid = '"+table+"'::regclass", 'I', [][]string{{"t"}})
		}
	case "VACUUM", "REINDEX", "CREATE INDEX", "DROP INDEX":
		table := "wire_outside_" + u.name + "_" + suffix
		index := table + "_idx"
		outsideBlockQuery(t, peer, "CREATE TABLE "+table+"(v integer)", 'I', "CREATE TABLE")
		if u.tag != "CREATE INDEX" {
			outsideBlockQuery(t, peer, "CREATE INDEX "+index+" ON "+table+"(v)", 'I', "CREATE INDEX")
		}
		sql := map[string]string{
			"VACUUM":       "VACUUM " + table,
			"REINDEX":      "REINDEX TABLE CONCURRENTLY " + table,
			"CREATE INDEX": "CREATE INDEX CONCURRENTLY " + index + " ON " + table + "(v)",
			"DROP INDEX":   "DROP INDEX CONCURRENTLY " + index,
		}[u.tag]
		return sql, func(t *testing.T, applied bool) {
			t.Helper()
			present := u.tag != "CREATE INDEX"
			if applied && (u.tag == "CREATE INDEX" || u.tag == "DROP INDEX") {
				present = !present
			}
			count := "0"
			if present {
				count = "1"
			}
			outsideBlockRows(t, peer, "SELECT count(*) FROM pg_class WHERE relname = '"+index+"'", 'I', [][]string{{count}})
		}
	case "DROP TABLESPACE":
		return "DROP TABLESPACE IF EXISTS wire_outside_none", func(*testing.T, bool) {}
	case "ALTER DATABASE":
		name := "wire_outside_move_" + suffix
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := b.DB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+name); err != nil {
				t.Errorf("database cleanup %s: %v", name, err)
			}
		})
		outsideBlockQuery(t, peer, "CREATE DATABASE "+name, 'I', "CREATE DATABASE")
		return "ALTER DATABASE " + name + " SET TABLESPACE pg_default", func(*testing.T, bool) {}
	case "ALTER TABLE":
		partition := seedOutsideBlockDetach(t, peer, suffix)
		return partition.detachSQL(), func(t *testing.T, applied bool) {
			t.Helper()
			partition.verify(t, peer, applied)
		}
	default:
		panic("unhandled outside-block utility: " + u.tag)
	}
}

type outsideBlockPartition struct{ parent, child string }

func seedOutsideBlockDetach(t *testing.T, peer *serverWire, suffix string) outsideBlockPartition {
	t.Helper()
	p := outsideBlockPartition{parent: "wire_outside_parent_" + suffix, child: "wire_outside_child_" + suffix}
	outsideBlockQuery(t, peer, "CREATE TABLE "+p.parent+"(v integer) PARTITION BY RANGE (v)", 'I', "CREATE TABLE")
	outsideBlockQuery(t, peer, "CREATE TABLE "+p.child+" PARTITION OF "+p.parent+" FOR VALUES FROM (0) TO (10)", 'I', "CREATE TABLE")
	outsideBlockQuery(t, peer, "INSERT INTO "+p.parent+" VALUES (1)", 'I', "INSERT 0 1")
	return p
}

func (p outsideBlockPartition) detachSQL() string {
	return "ALTER TABLE " + p.parent + " DETACH PARTITION " + p.child + " CONCURRENTLY"
}

func (p outsideBlockPartition) parentRows() string {
	return "SELECT v FROM " + p.parent + " ORDER BY v"
}

func (p outsideBlockPartition) edgeSQL() string {
	return "SELECT inhdetachpending FROM pg_inherits WHERE inhparent = '" + p.parent + "'::regclass AND inhrelid = '" + p.child + "'::regclass"
}

func (p outsideBlockPartition) verify(t *testing.T, peer *serverWire, applied bool) {
	t.Helper()
	var edge, parent [][]string
	if !applied {
		edge, parent = [][]string{{"f"}}, [][]string{{"1"}}
	}
	outsideBlockRows(t, peer, p.edgeSQL(), 'I', edge)
	outsideBlockRows(t, peer, p.parentRows(), 'I', parent)
	outsideBlockRows(t, peer, "SELECT v FROM "+p.child+" ORDER BY v", 'I', [][]string{{"1"}})
}
