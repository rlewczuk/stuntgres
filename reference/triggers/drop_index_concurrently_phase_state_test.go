package reference_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	eventPhaseStart = "et_cdi_phase_start"
	eventPhaseDrop  = "et_cdi_phase_drop"
	eventPhaseEnd   = "et_cdi_phase_end"
)

const eventPhaseDropSQL = "DROP INDEX CONCURRENTLY public.et_cdi_phase_index"

func TestReferenceDropIndexConcurrentlyEventPhaseStateAdvisory(t *testing.T) {
	eventTriggerScenario(t, []string{eventPhaseStart}, func(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn) {
		index := seedEventPhaseIndex(t, p, b, observer)
		createEventPhaseTrigger(t, p, b, observer, eventPhaseStart, "ddl_command_start", `BEGIN
			PERFORM pg_advisory_xact_lock(61001::bigint);
			PERFORM pg_advisory_lock(61002::bigint);
		END`)
		work := parkEventPhaseDrop(t, p, b, observer, index, "SELECT n FROM public.et_cdi_phase_heap", false)

		// A blocking acquire on the draining transaction would deadlock if the
		// old DROP phase still owned the XACT grant. Try from that same holder.
		var xact, session bool
		err := work.holder.QueryRowContext(p.Ctx, `SELECT pg_try_advisory_xact_lock(61001::bigint), pg_try_advisory_xact_lock(61002::bigint)`).Scan(&xact, &session)
		if err != nil || !xact || session {
			t.Fatalf("first drain: holder advisory tries = (%t, %t), %v; want (true, false)", xact, session, err)
		}
		if err := work.holder.Commit(); err != nil {
			t.Fatal(err)
		}
		work.complete(t)
		index.checkDropped(t, p, b, observer)
		index.checkHeap(t, p, b, observer, 1)

		assertEventPhaseBool(t, p, work.reader, "SELECT pg_try_advisory_xact_lock(61002::bigint)", false)
		assertEventPhaseBool(t, p, work.dropper, "SELECT pg_advisory_unlock(61002::bigint)", true)
		assertEventPhaseBool(t, p, work.reader, "SELECT pg_try_advisory_xact_lock(61002::bigint)", true)
	})
}

func TestReferenceDropIndexConcurrentlyEventPhaseStateSnapshot(t *testing.T) {
	eventTriggerScenario(t, []string{eventPhaseStart, eventPhaseDrop}, func(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn) {
		index := seedEventPhaseIndex(t, p, b, observer)
		fixture.LockExec(t, p.Ctx, observer, "CREATE TABLE public.et_cdi_phase_audit(isolation text, n integer)", 0)
		createEventPhaseTrigger(t, p, b, observer, eventPhaseStart, "ddl_command_start", `DECLARE nrows integer; BEGIN
			SELECT count(*) INTO nrows FROM public.et_cdi_phase_heap;
			IF nrows <> 1 THEN RAISE EXCEPTION 'unexpected number of start rows: %', nrows; END IF;
		END`)
		createEventPhaseTrigger(t, p, b, observer, eventPhaseDrop, "sql_drop", `BEGIN
			INSERT INTO public.et_cdi_phase_audit
			SELECT current_setting('transaction_isolation'), n FROM public.et_cdi_phase_heap;
		END`)

		work := parkEventPhaseDrop(t, p, b, observer, index, "INSERT INTO public.et_cdi_phase_heap VALUES (2)", true)
		if err := work.holder.Commit(); err != nil {
			t.Fatal(err)
		}
		work.complete(t)
		index.checkDropped(t, p, b, observer)
		index.checkHeap(t, p, b, observer, 1, 2)

		// The stable snapshot used at start could not see 2. The final callback
		// still runs at repeatable read, but in a new transaction that can see it.
		fixture.RunStep(t, p.Ctx, observer, b.Recorder, fixture.Select(
			"SELECT isolation, n FROM public.et_cdi_phase_audit ORDER BY n",
			[]string{"isolation", "n"}, []string{"TEXT", "INT4"},
			[][]any{{"repeatable read", int64(1)}, {"repeatable read", int64(2)}}))
	})
}

func TestReferenceDropIndexConcurrentlyEventPhaseStateNotifications(t *testing.T) {
	for _, ending := range []string{"commit", "cancel"} {
		t.Run(ending, func(t *testing.T) {
			eventTriggerScenario(t, []string{eventPhaseStart, eventPhaseDrop, eventPhaseEnd}, func(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn) {
				index := seedEventPhaseIndex(t, p, b, observer)
				for _, callback := range []struct{ name, event string }{
					{eventPhaseStart, "ddl_command_start"}, {eventPhaseDrop, "sql_drop"}, {eventPhaseEnd, "ddl_command_end"},
				} {
					createEventPhaseTrigger(t, p, b, observer, callback.name, callback.event, `BEGIN
						PERFORM pg_notify('et_cdi_phase_listener', TG_EVENT || ':' || TG_TAG);
					END`)
				}
				listenerDB := p.Native
				if b.PG {
					listenerDB = p.CopyPostgres
				}
				listener, err := listenerDB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
					defer cancel()
					_, _ = listener.ExecContext(ctx, "UNLISTEN *")
					_ = listener.Close()
				})
				fixture.LockExec(t, p.Ctx, listener, "LISTEN et_cdi_phase_listener", 0)
				observerPID := fixture.LockPID(t, p.Ctx, observer)
				work := parkEventPhaseDrop(t, p, b, observer, index, "SELECT n FROM public.et_cdi_phase_heap", false)

				// The independent sentinel makes missing delivery fail promptly.
				// It also proves there are no final events ahead of it while parked.
				fixture.LockExec(t, p.Ctx, observer, "NOTIFY et_cdi_phase_listener, 'parked'", 0)
				assertEventPhaseNotification(t, p, b, listener, work.pid, "ddl_command_start:DROP INDEX")
				assertEventPhaseNotification(t, p, b, listener, observerPID, "parked")
				select {
				case <-work.finished:
					t.Fatal("DROP finished before its first drain settled")
				default:
				}

				if ending == "cancel" {
					if b.PG {
						assertEventPhaseBool(t, p, observer, "SELECT pg_cancel_backend($1)", true, work.pid)
					} else {
						work.cancel()
					}
					out := work.join()
					if out.Result != nil {
						t.Fatal("canceled DROP returned a result", out.Result)
					}
					if b.PG {
						want := fixture.ControlsReferenceDiagnostic("57014", "canceling statement due to user request")
						fixture.AssertDiagnostic(t, out.Err, &want)
					} else if !errors.Is(out.Err, context.Canceled) {
						t.Fatal("canceling DROP", out.Err)
					}
					index.checkReady(t, p, b, observer, false)
					index.checkHeap(t, p, b, observer, 1)
					if err := work.holder.Rollback(); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := work.holder.Commit(); err != nil {
						t.Fatal(err)
					}
					work.complete(t)
					index.checkDropped(t, p, b, observer)
					index.checkHeap(t, p, b, observer, 1)
				}
				fixture.LockExec(t, p.Ctx, observer, "NOTIFY et_cdi_phase_listener, 'settled'", 0)
				if ending == "commit" {
					assertEventPhaseNotification(t, p, b, listener, work.pid, "sql_drop:DROP INDEX")
					assertEventPhaseNotification(t, p, b, listener, work.pid, "ddl_command_end:DROP INDEX")
				}
				assertEventPhaseNotification(t, p, b, listener, observerPID, "settled")

				if ending == "cancel" {
					// Keep the retry quiet so the explicit D notification must be
					// next. The commit case already checks the final callbacks.
					for _, name := range []string{eventPhaseStart, eventPhaseDrop, eventPhaseEnd} {
						fixture.LockExec(t, p.Ctx, observer, "ALTER EVENT TRIGGER "+name+" DISABLE", 0)
					}
					ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
					defer cancel()
					fixture.LockExec(t, ctx, work.dropper, eventPhaseDropSQL, 0)
					index.checkDropped(t, p, b, observer)
					index.checkHeap(t, p, b, observer, 1)
					fixture.LockExec(t, ctx, work.dropper, "NOTIFY et_cdi_phase_listener, 'retried'", 0)
					fixture.LockExec(t, p.Ctx, observer, "NOTIFY et_cdi_phase_listener, 'verified'", 0)
					assertEventPhaseNotification(t, p, b, listener, work.pid, "retried")
					assertEventPhaseNotification(t, p, b, listener, observerPID, "verified")
				}
			})
		})
	}
}

type eventPhaseIndex struct {
	oid, heapOID int64
	deps         []map[string]any
}

func seedEventPhaseIndex(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) eventPhaseIndex {
	t.Helper()
	fixture.LockExec(t, p.Ctx, conn, "CREATE TABLE public.et_cdi_phase_heap(n integer)", 0)
	fixture.LockExec(t, p.Ctx, conn, "INSERT INTO public.et_cdi_phase_heap VALUES (1)", 1)
	fixture.LockExec(t, p.Ctx, conn, "CREATE INDEX et_cdi_phase_index ON public.et_cdi_phase_heap(n)", 0)
	var index eventPhaseIndex
	if err := conn.QueryRowContext(p.Ctx, `SELECT 'public.et_cdi_phase_index'::regclass::oid::bigint,
		'public.et_cdi_phase_heap'::regclass::oid::bigint`).Scan(&index.oid, &index.heapOID); err != nil ||
		index.oid <= 0 || index.heapOID <= 0 || index.oid == index.heapOID {
		t.Fatal("original index and heap OIDs", index.oid, index.heapOID, err)
	}
	index.deps = index.dependencies(t, p, conn)
	if len(index.deps) == 0 {
		t.Fatalf("index %d has no outgoing dependencies", index.oid)
	}
	index.checkReady(t, p, b, conn, true)
	index.checkHeap(t, p, b, conn, 1)
	return index
}

func createEventPhaseTrigger(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, name, event, body string) {
	t.Helper()
	fixture.LockExec(t, p.Ctx, conn, "CREATE FUNCTION public."+name+"() RETURNS event_trigger LANGUAGE plpgsql AS $$"+body+"$$", 0)
	eventTriggerCreate(t, p, b, conn, name, event, "'DROP INDEX'", "public."+name)
}

func (index eventPhaseIndex) dependencies(t *testing.T, p *fixture.Pair, observer *sql.Conn) []map[string]any {
	t.Helper()
	return fixture.DefinitionIdentityRows(t, p.Ctx, observer, `SELECT classid,objid,objsubid,refclassid,refobjid,refobjsubid,deptype
		FROM pg_depend WHERE classid='pg_class'::regclass AND objid=$1::oid
		ORDER BY objsubid,refclassid,refobjid,refobjsubid,deptype`, index.oid)
}

func (index eventPhaseIndex) checkReady(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn, valid bool) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, observer, b.Recorder, fixture.Select(`SELECT i.indisvalid,i.indisready,i.indislive
		FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
		WHERE i.indexrelid=$1::oid AND i.indrelid=$2::oid
			AND c.relname='et_cdi_phase_index' AND c.relnamespace='public'::regnamespace`,
		[]string{"indisvalid", "indisready", "indislive"}, []string{"BOOL", "BOOL", "BOOL"},
		[][]any{{valid, true, true}}, index.oid, index.heapOID))
	fixture.DefinitionIdentityEqual(t, index.dependencies(t, p, observer), index.deps)
}

func (index eventPhaseIndex) checkDropped(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn) {
	t.Helper()
	for _, query := range []string{
		`SELECT count(*) FROM pg_class WHERE oid=$1::oid OR (relname='et_cdi_phase_index' AND relnamespace='public'::regnamespace)`,
		`SELECT count(*) FROM pg_index WHERE indexrelid=$1::oid`,
		`SELECT count(*) FROM pg_attribute WHERE attrelid=$1::oid`,
	} {
		fixture.RunStep(t, p.Ctx, observer, b.Recorder, fixture.Select(query, []string{"count"},
			[]string{"INT8"}, [][]any{{int64(0)}}, index.oid))
	}
	fixture.DefinitionIdentityEqual(t, index.dependencies(t, p, observer), []map[string]any{})
}

func (index eventPhaseIndex) checkHeap(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn, values ...int64) {
	t.Helper()
	rows := make([][]any, 0, len(values))
	for _, n := range values {
		rows = append(rows, []any{index.heapOID, n})
	}
	fixture.RunStep(t, p.Ctx, observer, b.Recorder, fixture.Select(
		`SELECT 'public.et_cdi_phase_heap'::regclass::oid::bigint AS heap_oid, n FROM public.et_cdi_phase_heap ORDER BY n`,
		[]string{"heap_oid", "n"}, []string{"INT8", "INT4"}, rows))
}

type eventPhaseOperation struct {
	reader   *sql.Conn
	holder   *sql.Tx
	dropper  *sql.Conn
	pid      int
	finished <-chan struct{}
	cancel   context.CancelFunc
	join     func() fixture.RelationOutcome
}

func parkEventPhaseDrop(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn, index eventPhaseIndex, holderSQL string, repeatableRead bool) eventPhaseOperation {
	t.Helper()
	reader, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	dropper, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	var finished <-chan struct{}
	t.Cleanup(func() {
		if finished != nil {
			select {
			case <-finished:
			default:
				// A failed bounded join must not block on the busy connection.
				return
			}
		}
		// Retire the physical session, including any remaining advisory
		// locks or altered defaults, instead of returning it to the pool.
		_ = dropper.Raw(func(any) error { return driver.ErrBadConn })
		_ = dropper.Close()
	})
	if repeatableRead {
		fixture.LockExec(t, p.Ctx, dropper, "SET default_transaction_isolation TO 'repeatable read'", 0)
	}
	pid, holderPID := fixture.LockPID(t, p.Ctx, dropper), fixture.LockPID(t, p.Ctx, reader)
	holder, err := reader.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Rollback() })
	fixture.LockExec(t, p.Ctx, holder, holderSQL, 1)

	ctx, cancel := context.WithCancel(p.Ctx)
	done := make(chan struct{})
	finished = done
	join := fixture.LockOperation(t, ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(done)
		result, err := dropper.ExecContext(ctx, eventPhaseDropSQL)
		return fixture.RelationOutcome{Result: result, Err: err}
	})
	t.Cleanup(func() {
		cancel()
		// This cleanup runs before LockOperation's join.
		_ = holder.Rollback()
	})
	fixture.VirtualCompletionPending(t, p, b, pid, holderPID, done)
	index.checkReady(t, p, b, observer, false)
	return eventPhaseOperation{reader: reader, holder: holder, dropper: dropper, pid: pid, finished: done, cancel: cancel, join: join}
}

func (op eventPhaseOperation) complete(t *testing.T) {
	t.Helper()
	out := op.join()
	if out.Err != nil {
		t.Fatal("completing concurrent DROP", out.Err)
	}
	fixture.LockAffected(t, out.Result, 0)
}

func assertEventPhaseBool(t *testing.T, p *fixture.Pair, conn *sql.Conn, query string, want bool, args ...any) {
	t.Helper()
	var got bool
	if err := conn.QueryRowContext(p.Ctx, query, args...).Scan(&got); err != nil || got != want {
		t.Fatalf("%s = %t, %v; want %t", query, got, err, want)
	}
}

func assertEventPhaseNotification(t *testing.T, p *fixture.Pair, b fixture.Backend, listener *sql.Conn, pid int, payload string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
	defer cancel()
	var got stuntgres.Notification
	var err error
	if !b.PG {
		got, err = stuntgres.WaitForNotification(ctx, listener)
	} else {
		err = listener.Raw(func(raw any) error {
			pg, ok := raw.(*stdlib.Conn)
			if !ok {
				return errors.New("expected pgx notification oracle")
			}
			event, err := pg.Conn().WaitForNotification(ctx)
			if err == nil {
				got = stuntgres.Notification{PID: uint64(event.PID), Channel: event.Channel, Payload: event.Payload}
			}
			return err
		})
	}
	want := stuntgres.Notification{PID: uint64(pid), Channel: "et_cdi_phase_listener", Payload: payload}
	if err != nil || got != want {
		t.Fatalf("notification = %+v, %v; want %+v", got, err, want)
	}
}
