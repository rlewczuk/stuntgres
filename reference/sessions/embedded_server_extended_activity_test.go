package reference_test

import (
	"context"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"stuntgres/reference/fixture"
)

func TestReferenceEmbeddedServerExtendedActivitySource(t *testing.T) {
	f := fixture.NewEmbeddedServerFixture(t, embeddedConfig(), fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			ctx := f.Ctx
			waiter := embeddedRaw(t, b.DSN)
			holder := embeddedConnect(t, ctx, b, true)
			observer := embeddedConnect(t, ctx, b, true)
			embeddedExec(t, ctx, holder, "CREATE TABLE activity_extended(v integer); INSERT INTO activity_extended VALUES (35)")
			var relation uint32
			if err := observer.QueryRow(ctx, "SELECT 'public.activity_extended'::regclass::oid").Scan(&relation); err != nil {
				t.Fatal(err)
			}
			var holderPID int32
			if err := holder.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&holderPID); err != nil {
				t.Fatal(err)
			}
			pidFrames := waiter.query(t, "SELECT pg_backend_pid()")
			serverWantTags(t, pidFrames, "TDCZ")
			pidRows := serverValues(t, pidFrames)
			if len(pidRows) != 1 || len(pidRows[0]) != 1 {
				t.Fatalf("waiter PID rows: %v", pidRows)
			}
			pidText := pidRows[0][0]
			pid, err := strconv.ParseInt(pidText, 10, 32)
			if err != nil || pid <= 0 || holderPID <= 0 || pid == int64(holderPID) {
				t.Fatalf("distinct waiter PID: %q (%v), holder %d", pidText, err, holderPID)
			}

			wait := func(t *testing.T, send []byte, bind bool, held, mode string) (query string, frames []serverFrame) {
				t.Helper()
				tx, err := holder.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				sent, joined, released := false, false, false
				defer func() {
					if !released {
						cleanup, stop := context.WithTimeout(context.Background(), fixture.Liveness)
						defer stop()
						if err := tx.Rollback(cleanup); err != nil {
							t.Errorf("release relation blocker: %v", err)
						}
					}
					if sent && !joined {
						if bind {
							waiter.send(t, serverPacket('S', nil))
						}
						waiter.ready(t)
					}
				}()
				if _, err := tx.Exec(ctx, "LOCK TABLE public.activity_extended IN "+held+" MODE"); err != nil {
					t.Fatal(err)
				}
				waiter.send(t, send)
				sent = true
				query = embeddedExtendedRelationActivity(t, ctx, observer, int32(pid), holderPID, relation, mode)
				err = tx.Commit(ctx)
				released = true // Commit closes the handle even on error.
				if err != nil {
					t.Fatal(err)
				}
				if bind {
					frames = []serverFrame{waiter.frame(t)}
					serverWantTags(t, frames, "2")
				} else {
					frames = waiter.ready(t)
				}
				joined = true
				return query, frames
			}

			t.Run("bind", func(t *testing.T) {
				const source = "/* bind source */ SELECT v + $1::integer FROM public.activity_extended"
				frames := serverCycle(t, waiter, serverParse("bind_stmt", source))
				serverWantTags(t, frames, "1Z")
				if ready := string(frames[1].body); ready != "I" {
					t.Fatalf("Parse ready %q, want I", ready)
				}
				serverScalar(t, waiter, "/* before bind */ SELECT 41", "41")
				bind := serverBind("bind_portal", "bind_stmt", nil, [][]byte{[]byte("7")})
				query, _ := wait(t, append(bind, serverPacket('H', nil)...), true, "ACCESS EXCLUSIVE", "AccessShareLock")
				frames = serverCycle(t, waiter, serverDescribe('P', "bind_portal"), serverExecute("bind_portal", 0))
				serverWantTags(t, frames, "TDCZ")
				serverWantRaw(t, frames, [][][]byte{{[]byte("42")}})
				if tag, ready := string(frames[2].body), string(frames[3].body); tag != "SELECT 1\x00" || ready != "I" {
					t.Fatalf("Bind follow-through: command tag %q, ready %q", tag, ready)
				}
				if query != source {
					t.Errorf("active Bind source = %q, want %q", query, source)
				}
			})

			t.Run("retained_execute", func(t *testing.T) {
				const source = "/* retained execute source */ LOCK TABLE public.activity_extended IN ACCESS EXCLUSIVE MODE"
				serverWantTags(t, waiter.query(t, "BEGIN"), "CZ")
				frames := serverCycle(t, waiter, serverParse("lock_stmt", source), serverBind("lock_portal", "lock_stmt", nil, nil))
				serverWantTags(t, frames, "12Z")
				if ready := string(frames[2].body); ready != "T" {
					t.Fatalf("retained portal setup ready %q, want T", ready)
				}
				serverScalar(t, waiter, "/* before execute */ SELECT 43", "43")
				execute := append(serverExecute("lock_portal", 0), serverPacket('S', nil)...)
				query, frames := wait(t, execute, false, "ACCESS SHARE", "AccessExclusiveLock")
				serverWantTags(t, frames, "CZ")
				if tag, ready := string(frames[0].body), string(frames[1].body); tag != "LOCK TABLE\x00" || ready != "T" {
					t.Fatalf("Execute: command tag %q, ready %q", tag, ready)
				}
				frames = waiter.query(t, "COMMIT")
				serverWantTags(t, frames, "CZ")
				if ready := string(frames[1].body); ready != "I" {
					t.Fatalf("waiter COMMIT ready %q, want I", ready)
				}
				serverScalar(t, waiter, "SELECT v FROM public.activity_extended", "35")
				serverScalar(t, waiter, "SELECT pg_backend_pid()", pidText)
				if query != source {
					t.Errorf("active retained Execute source = %q, want %q", query, source)
				}
			})
		})
	}
}

func embeddedExtendedRelationActivity(t *testing.T, parent context.Context, observer *pgx.Conn, waiter, holder int32, relation uint32, mode string) string {
	t.Helper()
	ctx, stop := context.WithTimeout(parent, fixture.Liveness)
	defer stop()
	for {
		var query, state string
		var started time.Time
		err := observer.QueryRow(ctx, `
			SELECT a.query, a.state, a.query_start
			FROM pg_catalog.pg_stat_activity a
			WHERE a.pid=$1 AND a.wait_event_type='Lock' AND a.wait_event='relation'
			AND EXISTS (SELECT 1 FROM pg_catalog.pg_locks
				WHERE pid=$1 AND locktype='relation' AND relation=$3 AND mode=$4 AND NOT granted)
			AND EXISTS (SELECT 1 FROM pg_catalog.pg_locks
				WHERE pid=$2 AND locktype='relation' AND relation=$3 AND granted)`, waiter, holder, relation, mode).Scan(&query, &state, &started)
		if err == nil {
			if state != "active" || started.IsZero() {
				t.Fatalf("waiting PID %d: state %q, query_start %s", waiter, state, started)
			}
			return query
		}
		if err != pgx.ErrNoRows {
			t.Fatalf("observe PID %d waiting for %s on relation %d behind PID %d: %v", waiter, mode, relation, holder, err)
		}
		runtime.Gosched()
	}
}
