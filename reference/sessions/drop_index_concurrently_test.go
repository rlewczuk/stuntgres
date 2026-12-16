//go:build !noservertests

package reference_test

import (
	"bytes"
	"fmt"
	"net"
	"strconv"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

const (
	dropConcurrentBlock    = "DROP INDEX CONCURRENTLY cannot run inside a transaction block"
	dropConcurrentMultiple = "DROP INDEX CONCURRENTLY does not support dropping multiple objects"
	dropConcurrentCascade  = "DROP INDEX CONCURRENTLY does not support CASCADE"
)

func TestReferenceDropIndexConcurrentlyWire(t *testing.T) {
	f := fixture.NewEmbeddedServerFixture(t, embeddedConfig(), fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, route := range []struct {
				name     string
				extended bool
			}{
				{"simple", false},
				{"extended", true},
			} {
				t.Run(route.name, func(t *testing.T) {
					actor, peer := embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN)
					heap := "cdi_wire_" + route.name
					target := seedDropConcurrentWire(t, peer, heap, false)
					keep := heap + "_keep"
					outsideBlockQuery(t, peer, "CREATE INDEX "+keep+" ON "+heap+"(label)", 'I', "CREATE INDEX")
					companion := captureDropConcurrentWireIndex(t, peer, heap, keep)
					companion.want(t, peer, "t", "t", "t")
					q := "DROP INDEX CONCURRENTLY " + target.name
					missing := "DROP INDEX CONCURRENTLY IF EXISTS " + target.name
					if route.extended {
						outsideBlockWantCompletion(t, serverCycle(t, actor, outsideBlockPackets(q)...), "DROP INDEX")
					} else {
						serverWantTags(t, outsideBlockQuery(t, actor, q, 'I', "DROP INDEX"), "CZ")
					}
					target.want(t, peer)
					companion.want(t, peer, "t", "t", "t")
					wantDropConcurrentWireData(t, peer, heap, 'I')

					var frames []serverFrame
					if route.extended {
						packets := outsideBlockPackets(missing)
						dropConcurrentWirePrepare(t, actor, packets[:3], "12n")
						frames = serverCycle(t, actor, packets[3])
					} else {
						frames = actor.query(t, missing)
					}
					wantDropConcurrentNotice(t, frames, "NCZ", `index "`+target.name+`" does not exist, skipping`)
					serverWantReady(t, frames, 'I')
					outsideBlockWantReuse(t, actor)
				})
			}

			for _, boundary := range []string{"explicit", "simple_batch", "extended_later"} {
				t.Run(boundary, func(t *testing.T) {
					actor, peer := embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN)
					heap := "cdi_wire_" + boundary
					target := seedDropConcurrentWire(t, peer, heap, false)
					q := "DROP INDEX CONCURRENTLY " + target.name
					switch boundary {
					case "explicit":
						serverWantTags(t, outsideBlockQuery(t, actor, "BEGIN", 'T', "BEGIN"), "CZ")
						// Transaction admission must win over both option errors.
						frames := serverCycle(t, actor, outsideBlockPackets(q+", "+target.name+" CASCADE")...)
						outsideBlockWantRefusal(t, frames, 'E', "12nEZ", "25001", dropConcurrentBlock)
						serverWantTags(t, outsideBlockQuery(t, actor, "ROLLBACK", 'I', "ROLLBACK"), "CZ")
					case "simple_batch":
						frames := actor.query(t, "SELECT 1; "+q)
						outsideBlockWantRefusal(t, frames, 'I', "TDCEZ", "25001", dropConcurrentBlock, "SELECT 1")
						outsideBlockWantOne(t, frames[:3])
					case "extended_later":
						packets := append(outsideBlockPackets("SELECT 1"), outsideBlockPackets(q)...)
						frames := serverCycle(t, actor, packets...)
						outsideBlockWantRefusal(t, frames, 'I', "12TDC12nEZ", "25001", dropConcurrentBlock, "SELECT 1")
						outsideBlockWantOne(t, frames[:5])
					}
					target.want(t, peer, "t", "t", "t")
					wantDropConcurrentWireData(t, peer, heap, 'I')
					outsideBlockWantReuse(t, actor)
				})
			}
		})
	}
}

func TestReferenceDropIndexConcurrentlyDiagnostics(t *testing.T) {
	f := fixture.NewEmbeddedServerFixture(t, embeddedConfig(), fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			actor, peer := embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN)
			ix := seedDropConcurrentWire(t, peer, "cdi_diag", false)
			for _, setup := range []struct{ sql, tag string }{
				{"CREATE TABLE cdi_diag_u(n integer, CONSTRAINT cdi_diag_uq UNIQUE (n))", "CREATE TABLE"},
				{"CREATE TABLE cdi_diag_p(n integer, CONSTRAINT cdi_diag_puq UNIQUE (n)) PARTITION BY RANGE (n)", "CREATE TABLE"},
				{"CREATE TABLE cdi_diag_c PARTITION OF cdi_diag_p FOR VALUES FROM (0) TO (10)", "CREATE TABLE"},
				{"CREATE UNIQUE INDEX cdi_diag_parent_ix ON ONLY cdi_diag_p(n)", "CREATE INDEX"},
				{"CREATE UNIQUE INDEX cdi_diag_child_ix ON cdi_diag_c(n)", "CREATE INDEX"},
				{"ALTER INDEX cdi_diag_parent_ix ATTACH PARTITION cdi_diag_child_ix", "ALTER INDEX"},
			} {
				outsideBlockQuery(t, peer, setup.sql, 'I', setup.tag)
			}
			uq := captureDropConcurrentWireIndex(t, peer, "cdi_diag_u", "cdi_diag_uq")
			puq := captureDropConcurrentWireIndex(t, peer, "cdi_diag_p", "cdi_diag_puq")
			parent := captureDropConcurrentWireIndex(t, peer, "cdi_diag_p", "cdi_diag_parent_ix")
			child := captureDropConcurrentWireIndex(t, peer, "cdi_diag_c", "cdi_diag_child_ix")
			for _, tc := range []struct {
				name, args, code, primary, hint string
				unchanged                       dropConcurrentWireIndex
			}{
				{"multiple_missing", "cdi_diag_ix, cdi_diag_gone", "0A000", dropConcurrentMultiple, "", ix},
				{"multiple_before_cascade", "cdi_diag_ix, cdi_diag_ix CASCADE", "0A000", dropConcurrentMultiple, "", ix},
				{"cascade", "cdi_diag_ix CASCADE", "0A000", dropConcurrentCascade, "", ix},
				{"cascade_before_if_exists", "IF EXISTS cdi_diag_gone CASCADE", "0A000", dropConcurrentCascade, "", ix},
				{"missing", "cdi_diag_gone", "42704", `index "cdi_diag_gone" does not exist`, "", ix},
				{"missing_schema", "cdi_diag_absent.ix", "3F000", `schema "cdi_diag_absent" does not exist`, "", ix},
				{"wrong_kind", "IF EXISTS cdi_diag", "42809", `"cdi_diag" is not an index`, "Use DROP TABLE to remove a table.", ix},
				{"constraint", "IF EXISTS cdi_diag_uq RESTRICT", "2BP01", "cannot drop index cdi_diag_uq because constraint cdi_diag_uq on table cdi_diag_u requires it", "You can drop constraint cdi_diag_uq on table cdi_diag_u instead.", uq},
				{"partitioned", "cdi_diag_parent_ix", "0A000", `cannot drop partitioned index "cdi_diag_parent_ix" concurrently`, "", parent},
				{"partitioned_before_constraint", "cdi_diag_puq", "0A000", `cannot drop partitioned index "cdi_diag_puq" concurrently`, "", puq},
				{"attached_child", "cdi_diag_child_ix", "2BP01", "cannot drop index cdi_diag_child_ix because index cdi_diag_parent_ix requires it", "You can drop index cdi_diag_parent_ix instead.", child},
			} {
				t.Run(tc.name, func(t *testing.T) {
					dropConcurrentWireRenew(t, actor, peer)
					packets := outsideBlockPackets("DROP INDEX CONCURRENTLY " + tc.args)
					dropConcurrentWirePrepare(t, actor, packets[:3], "12n")
					frames := serverCycle(t, actor, packets[3])
					clientEncodingDiagnostic(t, frames, 'E', map[byte]string{'S': "ERROR", 'V': "ERROR", 'C': tc.code, 'M': tc.primary, 'H': tc.hint})
					serverWantTags(t, frames, "EZ")
					serverWantReady(t, frames, 'I')
					tc.unchanged.want(t, peer, "t", "t", "t")
				})
			}

			t.Run("missing_schema_notice", func(t *testing.T) {
				dropConcurrentWireRenew(t, actor, peer)
				packets := outsideBlockPackets("DROP INDEX CONCURRENTLY IF EXISTS cdi_diag_absent.ix")
				dropConcurrentWirePrepare(t, actor, packets[:3], "12n")
				frames := serverCycle(t, actor, packets[3])
				wantDropConcurrentNotice(t, frames, "NCZ", `schema "cdi_diag_absent" does not exist, skipping`)
				serverWantReady(t, frames, 'I')
				ix.want(t, peer, "t", "t", "t")
			})

			for _, tc := range []struct {
				name, primary string
				block         bool
			}{
				{"nested", "DROP INDEX CONCURRENTLY cannot be executed from a function", false},
				{"block_before_nested", dropConcurrentBlock, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					dropConcurrentWireRenew(t, actor, peer)
					if tc.block {
						outsideBlockQuery(t, actor, "BEGIN", 'T', "BEGIN")
					}
					const inner = "DROP INDEX CONCURRENTLY cdi_diag_ix"
					packets := outsideBlockPackets("DO $$\nBEGIN\n  " + inner + ";\nEND\n$$")
					dropConcurrentWirePrepare(t, actor, packets[:3], "12n")
					frames := serverCycle(t, actor, packets[3])
					clientEncodingError(t, frames, "25001", tc.primary, "SQL statement \""+inner+"\"\nPL/pgSQL function inline_code_block line 3 at SQL statement")
					serverWantTags(t, frames, "EZ")
					if tc.block {
						serverWantReady(t, frames, 'E')
						outsideBlockQuery(t, actor, "ROLLBACK", 'I', "ROLLBACK")
					} else {
						serverWantReady(t, frames, 'I')
					}
					ix.want(t, peer, "t", "t", "t")
				})
			}

			t.Run("restrict_existing", func(t *testing.T) {
				dropConcurrentWireRenew(t, actor, peer)
				frames := serverCycle(t, actor, outsideBlockPackets("DROP INDEX CONCURRENTLY IF EXISTS cdi_diag_ix RESTRICT")...)
				outsideBlockWantCompletion(t, frames, "DROP INDEX")
				ix.want(t, peer)
				wantDropConcurrentWireData(t, peer, "cdi_diag", 'I')
				outsideBlockWantReuse(t, actor)
			})
		})
	}
}

func TestReferenceDropIndexConcurrentlyAdmissionDisappearingTarget(t *testing.T) {
	const shadowSchema = "cdi_admission_other"
	fixture.SchemaReferenceCleanup(t, shadowSchema)
	f := fixture.NewEmbeddedServerFixture(t, embeddedConfig(), fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			peer := embeddedRaw(t, b.DSN)
			outsideBlockQuery(t, peer, "CREATE SCHEMA "+shadowSchema, 'I', "CREATE SCHEMA")
			for _, spelling := range []struct {
				name     string
				ifExists bool
			}{
				{"if_exists", true},
				{"required", false},
			} {
				t.Run(spelling.name, func(t *testing.T) {
					actor, holder := embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN)
					dropConcurrentWireRenew(t, actor, holder, peer)
					heap := "cdi_disappear_" + spelling.name
					ix := seedDropConcurrentWire(t, peer, heap, false)
					shadowHeap := shadowSchema + "." + heap
					outsideBlockQuery(t, peer, "CREATE TABLE "+shadowHeap+"(n integer)", 'I', "CREATE TABLE")
					outsideBlockQuery(t, peer, "CREATE INDEX "+ix.name+" ON "+shadowHeap+"(n)", 'I', "CREATE INDEX")
					shadow := captureDropConcurrentWireIndex(t, peer, shadowHeap, shadowSchema+"."+ix.name)
					shadow.name = ix.name
					outsideBlockQuery(t, actor, "SET search_path=public,"+shadowSchema, 'I', "SET")
					actorPID := dropConcurrentWireID(t, actor, "SELECT pg_backend_pid()")
					holderPID := dropConcurrentWireID(t, holder, "SELECT pg_backend_pid()")

					target := "public." + ix.name
					outsideBlockQuery(t, holder, "BEGIN", 'T', "BEGIN")
					outsideBlockQuery(t, holder, "DROP INDEX "+target, 'T', "DROP INDEX")
					q := "DROP INDEX CONCURRENTLY "
					if spelling.ifExists {
						q += "IF EXISTS "
					}
					startDropConcurrentWire(t, actor, q+target)
					waitDropConcurrentWireSUE(t, actor, peer, actorPID, holderPID, ix.heapOID)
					ix.want(t, peer, "t", "t", "t")
					outsideBlockQuery(t, holder, "COMMIT", 'I', "COMMIT")

					frames := serverCycle(t, actor)
					missing := `index "` + ix.name + `" does not exist`
					if spelling.ifExists {
						wantDropConcurrentNotice(t, frames, "NCZ", missing+", skipping")
						serverWantReady(t, frames, 'I')
					} else {
						outsideBlockWantRefusal(t, frames, 'I', "EZ", "42704", missing)
					}
					ix.want(t, peer)
					shadow.want(t, peer, "t", "t", "t")
					outsideBlockRows(t, peer, ix.lockSQL(actorPID), 'I', nil)
					wantDropConcurrentWireData(t, peer, heap, 'I')
					outsideBlockWantReuse(t, actor)
				})
			}
		})
	}
}

func TestReferenceDropIndexConcurrentlyAdmissionRenamedTarget(t *testing.T) {
	f := fixture.NewEmbeddedServerFixture(t, embeddedConfig(), fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			actor, holder, peer := embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN)
			const heap, moved = "cdi_renamed", "cdi_renamed_moved"
			ix := seedDropConcurrentWire(t, peer, heap, false)
			actorPID := dropConcurrentWireID(t, actor, "SELECT pg_backend_pid()")
			holderPID := dropConcurrentWireID(t, holder, "SELECT pg_backend_pid()")

			oldName := ix.name
			outsideBlockQuery(t, holder, "BEGIN", 'T', "BEGIN")
			outsideBlockQuery(t, holder, "ALTER INDEX "+oldName+" RENAME TO "+moved, 'T', "ALTER INDEX")
			outsideBlockRows(t, peer, ix.lockSQL(holderPID), 'I', [][]string{{ix.oid, "ShareUpdateExclusiveLock", "t"}})
			startDropConcurrentWire(t, actor, "DROP INDEX CONCURRENTLY public."+oldName)
			waitDropConcurrentWireSUE(t, actor, peer, actorPID, holderPID, ix.oid)
			ix.want(t, peer, "t", "t", "t")
			outsideBlockQuery(t, holder, "COMMIT", 'I', "COMMIT")

			outsideBlockWantRefusal(t, serverCycle(t, actor), 'I', "EZ", "42704", `index "`+oldName+`" does not exist`)
			outsideBlockRows(t, peer, "SELECT oid FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='"+oldName+"'", 'I', nil)
			ix.name = moved
			ix.want(t, peer, "t", "t", "t")
			outsideBlockRows(t, peer, ix.lockSQL(actorPID), 'I', nil)
			wantDropConcurrentWireData(t, peer, heap, 'I')
			outsideBlockWantReuse(t, actor)
		})
	}
}

func TestReferenceDropIndexConcurrentlySync(t *testing.T) {
	f := fixture.NewEmbeddedServerFixture(t, embeddedConfig(), fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			t.Run("commit_after_reader", func(t *testing.T) {
				actor, peer, reader := embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN)
				const heap = "cdi_sync_commit"
				ix := seedDropConcurrentWire(t, peer, heap, false)
				actorPID := dropConcurrentWireID(t, actor, "SELECT pg_backend_pid()")
				readerPID := dropConcurrentWireID(t, reader, "SELECT pg_backend_pid()")
				outsideBlockQuery(t, reader, "BEGIN", 'T', "BEGIN")
				wantDropConcurrentWireData(t, reader, heap, 'T')
				startDropConcurrentWire(t, actor, "DROP INDEX CONCURRENTLY "+ix.name)
				waitDropConcurrentWireBlocked(t, actor, peer, actorPID, readerPID, "locktype='virtualxid'")
				// The old reader still owns its transaction; a real virtual wait
				// and the first committed state are externally observable.
				ix.want(t, peer, "f", "t", "t")
				outsideBlockQuery(t, reader, "ROLLBACK", 'I', "ROLLBACK")
				frames := readDropConcurrentWireFrames(t, actor, "C")
				serverWantCompletions(t, frames, "DROP INDEX")
				ix.want(t, peer, "f", "f", "f")
				// Before Sync only the final index AX and retained heap SUE
				// protect these relations; the phase's index SUE is gone.
				outsideBlockRows(t, peer, ix.lockSQL(actorPID), 'I', [][]string{
					{ix.oid, "AccessExclusiveLock", "t"},
					{ix.heapOID, "ShareUpdateExclusiveLock", "t"},
				})
				syncDropConcurrentWire(t, actor)
				outsideBlockRows(t, peer, ix.lockSQL(actorPID), 'I', nil)
				ix.want(t, peer)
				wantDropConcurrentWireData(t, peer, heap, 'I')
				outsideBlockWantReuse(t, actor)
			})

			t.Run("rollback_on_later_execute", func(t *testing.T) {
				actor, peer := embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN)
				const heap = "cdi_sync_rollback"
				ix := seedDropConcurrentWire(t, peer, heap, false)
				q := "DROP INDEX CONCURRENTLY " + ix.name
				startDropConcurrentWire(t, actor, q)
				serverWantCompletions(t, readDropConcurrentWireFrames(t, actor, "C"), "DROP INDEX")
				ix.want(t, peer, "f", "f", "f")

				// The divisor is read from the stored row; it cannot fail in Bind
				// by folding a division-by-zero constant.
				fail := outsideBlockPackets("SELECT 1 / (n - 1) FROM " + heap + " WHERE label = 'one'")
				dropConcurrentWirePrepare(t, actor, fail[:3], "12T")
				frames := serverCycle(t, actor, fail[3])
				clientEncodingError(t, frames, "22012", "division by zero", "")
				serverWantTags(t, frames, "EZ")
				serverWantReady(t, frames, 'I')
				ix.want(t, peer, "f", "f", "f")
				outsideBlockWantReuse(t, actor)
				serverWantTags(t, outsideBlockQuery(t, actor, q, 'I', "DROP INDEX"), "CZ")
				ix.want(t, peer)
				wantDropConcurrentWireData(t, peer, heap, 'I')
			})

			t.Run("temporary_no_restart", func(t *testing.T) {
				actor, peer := embeddedRaw(t, b.DSN), embeddedRaw(t, b.DSN)
				const heap = "cdi_sync_temp"
				ix := seedDropConcurrentWire(t, actor, heap, true)
				ix.want(t, peer, "t", "t", "t")
				serverScalar(t, peer, "SELECT relpersistence FROM pg_class WHERE oid = "+ix.oid+"::oid", "t")
				startDropConcurrentWire(t, actor, "DROP INDEX CONCURRENTLY "+ix.name)
				serverWantCompletions(t, readDropConcurrentWireFrames(t, actor, "C"), "DROP INDEX")
				ix.want(t, peer)
				syncDropConcurrentWire(t, actor)
				wantDropConcurrentWireData(t, actor, heap, 'I')
				outsideBlockWantReuse(t, actor)
			})

			t.Run("missing_start_write_no_restart", func(t *testing.T) {
				peer := embeddedRaw(t, b.DSN)
				const trigger = "cdi_sync_missing_start"
				t.Cleanup(func() {
					outsideBlockQuery(t, peer, "DROP EVENT TRIGGER IF EXISTS "+trigger, 'I', "DROP EVENT TRIGGER")
				})
				actor := embeddedRaw(t, b.DSN)
				outsideBlockQuery(t, peer, "CREATE TABLE cdi_sync_audit(tag text)", 'I', "CREATE TABLE")
				outsideBlockQuery(t, peer, `CREATE FUNCTION cdi_sync_record() RETURNS event_trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO public.cdi_sync_audit VALUES (TG_TAG);
  RETURN;
END
$$`, 'I', "CREATE FUNCTION")
				outsideBlockQuery(t, peer, "CREATE EVENT TRIGGER "+trigger+" ON ddl_command_start WHEN TAG IN ('DROP INDEX') EXECUTE FUNCTION cdi_sync_record()", 'I', "CREATE EVENT TRIGGER")
				const audit = "SELECT tag FROM cdi_sync_audit ORDER BY tag"
				packets := outsideBlockPackets("DROP INDEX CONCURRENTLY IF EXISTS cdi_sync_missing")
				dropConcurrentWirePrepare(t, actor, packets[:3], "12n")
				outsideBlockRows(t, peer, audit, 'I', nil)
				actor.send(t, append(packets[3], serverPacket('H', nil)...))
				frames := readDropConcurrentWireFrames(t, actor, "NC")
				wantDropConcurrentNotice(t, frames, "NC", `index "cdi_sync_missing" does not exist, skipping`)
				outsideBlockRows(t, peer, audit, 'I', [][]string{{"DROP INDEX"}})
				syncDropConcurrentWire(t, actor)
				outsideBlockRows(t, peer, audit, 'I', [][]string{{"DROP INDEX"}})
				outsideBlockWantReuse(t, actor)
			})
		})
	}
}

// dropConcurrentWireRenew bounds one scenario phase of a reused raw
// connection, not the connection's total age, so earlier subtests sharing it
// cannot consume the next phase's hang guard on a loaded machine.
func dropConcurrentWireRenew(t *testing.T, wires ...*serverWire) {
	t.Helper()
	deadline := time.Now().Add(serverWireBudget)
	for _, w := range wires {
		if err := w.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
}

type dropConcurrentWireIndex struct {
	name, oid, heapOID string
	dependencies       [][]string
}

func seedDropConcurrentWire(t *testing.T, w *serverWire, heap string, temporary bool) dropConcurrentWireIndex {
	t.Helper()
	create := "CREATE TABLE "
	if temporary {
		create = "CREATE TEMP TABLE "
	}
	// Separate simple cycles also keep the temporary control out of a
	// retained multi-statement transaction.
	outsideBlockQuery(t, w, create+heap+"(n integer, label text)", 'I', "CREATE TABLE")
	outsideBlockQuery(t, w, "INSERT INTO "+heap+" VALUES (2, 'two'), (1, 'one')", 'I', "INSERT 0 2")
	name := heap + "_ix"
	outsideBlockQuery(t, w, "CREATE UNIQUE INDEX "+name+" ON "+heap+"(n)", 'I', "CREATE INDEX")
	ix := captureDropConcurrentWireIndex(t, w, heap, name)
	ix.want(t, w, "t", "t", "t")
	return ix
}

func captureDropConcurrentWireIndex(t *testing.T, w *serverWire, heap, name string) dropConcurrentWireIndex {
	t.Helper()
	ix := dropConcurrentWireIndex{
		name:    name,
		oid:     dropConcurrentWireID(t, w, "SELECT '"+name+"'::regclass::oid"),
		heapOID: dropConcurrentWireID(t, w, "SELECT '"+heap+"'::regclass::oid"),
	}
	if ix.oid == ix.heapOID {
		t.Fatalf("heap and index share OID %s", ix.oid)
	}
	frames := w.query(t, ix.dependencySQL())
	serverWantReady(t, frames, 'I')
	serverWantCode(t, frames, "")
	ix.dependencies = serverValues(t, frames)
	if len(ix.dependencies) == 0 {
		t.Fatalf("index %s (OID %s) has no outgoing dependencies", ix.name, ix.oid)
	}
	return ix
}

func (ix dropConcurrentWireIndex) dependencySQL() string {
	return "SELECT refclassid, refobjid, refobjsubid, objsubid, deptype FROM pg_depend WHERE classid = 'pg_class'::regclass AND objid = " + ix.oid + "::oid ORDER BY refclassid, refobjid, refobjsubid, objsubid, deptype"
}

func (ix dropConcurrentWireIndex) lockSQL(pid string) string {
	return fmt.Sprintf(`SELECT relation, mode, granted FROM pg_locks
		WHERE pid=%s AND locktype='relation' AND relation IN (%s::oid,%s::oid)
		ORDER BY mode, relation, granted`, pid, ix.oid, ix.heapOID)
}

func (ix dropConcurrentWireIndex) want(t *testing.T, w *serverWire, flags ...string) {
	t.Helper()
	var class, index, attr, deps [][]string
	if len(flags) != 0 {
		class = [][]string{{ix.name}}
		index = [][]string{{ix.heapOID, flags[0], flags[1], flags[2]}}
		attr = [][]string{{"1"}}
		deps = ix.dependencies
	}
	oid := ix.oid + "::oid"
	outsideBlockRows(t, w, "SELECT relname FROM pg_class WHERE oid = "+oid, 'I', class)
	outsideBlockRows(t, w, "SELECT indrelid, indisvalid, indisready, indislive FROM pg_index WHERE indexrelid = "+oid, 'I', index)
	outsideBlockRows(t, w, "SELECT attnum FROM pg_attribute WHERE attrelid = "+oid+" ORDER BY attnum", 'I', attr)
	outsideBlockRows(t, w, ix.dependencySQL(), 'I', deps)
	serverScalar(t, w, "SELECT count(*) FROM pg_class WHERE oid = "+ix.heapOID+"::oid", "1")
}

func wantDropConcurrentWireData(t *testing.T, w *serverWire, heap string, ready byte) {
	t.Helper()
	frames := outsideBlockQuery(t, w, "SELECT n, label FROM "+heap+" ORDER BY n", ready, "SELECT 2")
	serverWantTags(t, frames, "TDDCZ")
	serverWantValues(t, frames, [][]string{{"1", "one"}, {"2", "two"}})
	cols := serverColumns(t, frames)
	if len(cols) != 2 || cols[0].name != "n" || cols[0].oid != 23 || cols[1].name != "label" || cols[1].oid != 25 {
		t.Fatalf("heap data columns %+v; want n int4, label text", cols)
	}
}

func dropConcurrentWireID(t *testing.T, w *serverWire, q string) string {
	t.Helper()
	frames := outsideBlockQuery(t, w, q, 'I', "SELECT 1")
	serverWantTags(t, frames, "TDCZ")
	rows := serverValues(t, frames)
	if len(rows) != 1 || len(rows[0]) != 1 {
		t.Fatalf("%s: want one identifier, got %v", q, rows)
	}
	if v, err := strconv.ParseUint(rows[0][0], 10, 32); err != nil || v == 0 {
		t.Fatalf("%s: invalid identifier %q", q, rows[0][0])
	}
	return rows[0][0]
}

func wantDropConcurrentNotice(t *testing.T, frames []serverFrame, tags, message string) {
	t.Helper()
	clientEncodingDiagnostic(t, frames, 'N', map[byte]string{'S': "NOTICE", 'V': "NOTICE", 'C': "00000", 'M': message})
	serverWantTags(t, frames, tags)
	serverWantCompletions(t, frames, "DROP INDEX")
}

func dropConcurrentWirePrepare(t *testing.T, w *serverWire, packets [][]byte, tags string) {
	t.Helper()
	w.send(t, append(bytes.Join(packets, nil), serverPacket('H', nil)...))
	readDropConcurrentWireFrames(t, w, tags)
}

func startDropConcurrentWire(t *testing.T, w *serverWire, sql string) {
	t.Helper()
	packets := outsideBlockPackets(sql)
	dropConcurrentWirePrepare(t, w, packets[:3], "12n")
	w.send(t, append(packets[3], serverPacket('H', nil)...))
}

func readDropConcurrentWireFrames(t *testing.T, w *serverWire, tags string) []serverFrame {
	t.Helper()
	frames := make([]serverFrame, 0, len(tags))
	for _, want := range []byte(tags) {
		frame := w.frame(t)
		frames = append(frames, frame)
		if frame.tag != want {
			t.Fatalf("expected %s, got %s", tags, clientEncodingTranscript(frames))
		}
	}
	return frames
}

func syncDropConcurrentWire(t *testing.T, w *serverWire) {
	t.Helper()
	frames := serverCycle(t, w)
	serverWantTags(t, frames, "Z")
	serverWantReady(t, frames, 'I')
}

func waitDropConcurrentWireSUE(t *testing.T, actor, peer *serverWire, waiter, holder, relation string) {
	t.Helper()
	pending := fmt.Sprintf("locktype='relation' AND relation=%s::oid AND mode='ShareUpdateExclusiveLock'", relation)
	waitDropConcurrentWireBlocked(t, actor, peer, waiter, holder, pending)
}

func waitDropConcurrentWireBlocked(t *testing.T, actor, peer *serverWire, waiter, holder, pending string) {
	t.Helper()
	deadline := time.Now().Add(fixture.Liveness)
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	q := fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM pg_locks WHERE pid=%s AND NOT granted AND %s)
		AND %s=ANY(pg_blocking_pids(%s))`, waiter, pending, holder, waiter)
	for time.Now().Before(deadline) {
		// Peek without consuming bytes: an early Execute error/completion must
		// fail immediately instead of timing out while polling for a wait.
		if err := actor.SetReadDeadline(time.Now().Add(time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		_, err := actor.in.Peek(1)
		if err == nil {
			if err := actor.SetReadDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			t.Fatalf("Execute replied before PID %s released: %s", holder, clientEncodingTranscript([]serverFrame{actor.frame(t)}))
		}
		if timeout, ok := err.(net.Error); !ok || !timeout.Timeout() {
			t.Fatalf("peek while holding PID %s: %v", holder, err)
		}
		frames := outsideBlockQuery(t, peer, q, 'I', "SELECT 1")
		if rows := serverValues(t, frames); len(rows) == 1 && len(rows[0]) == 1 && rows[0][0] == "t" {
			dropConcurrentWireRenew(t, actor, peer)
			return
		}
		serverWantValues(t, frames, [][]string{{"f"}})
	}
	t.Fatalf("Execute PID %s did not wait behind PID %s (%s)", waiter, holder, pending)
}
