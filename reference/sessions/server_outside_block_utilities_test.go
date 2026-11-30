//go:build !noservertests

package reference_test

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

type outsideBlockUtility struct {
	name, tag, blockName string
}

var outsideBlockUtilities = [...]outsideBlockUtility{
	{name: "create_database", tag: "CREATE DATABASE"},
	{name: "drop_database", tag: "DROP DATABASE"},
	{name: "alter_system", tag: "ALTER SYSTEM"},
	{name: "discard_all", tag: "DISCARD ALL"},
	{name: "cluster", tag: "CLUSTER"},
	{name: "detach_concurrently", tag: "ALTER TABLE", blockName: "ALTER TABLE ... DETACH CONCURRENTLY"},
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
					if applied {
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
					for _, boundary := range []string{"explicit", "simple_batch", "extended_later"} {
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
