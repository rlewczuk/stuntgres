package core

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"testing"
	"testing/synctest"
	"time"
	"weak"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

const autoprewarmStartSQL = "SELECT autoprewarm_start_worker()"
const autoprewarmDumpSQL = "SELECT autoprewarm_dump_now()"

// Detach the generation before stopping its schedule. A callback already
// queued or waiting for Mu will find itself retired; no join needs this lock.
func (c *DatabaseCluster) stopAutoprewarm() {
	c.Mu.Lock()
	s := c.autoprewarm
	if s == nil || s.worker == 0 {
		c.Mu.Unlock()
		return
	}
	timer, cleanup := s.timer, s.cleanup
	s.worker, s.timer, s.cleanup = 0, nil, runtime.Cleanup{}
	c.Mu.Unlock()
	if timer != nil {
		cleanup.Stop()
		stopAutoprewarmTimer(timer)
	}
	runtime.KeepAlive(c)
}

func autoprewarmSession(t *testing.T, e *Engine, id ids.SessionID) (*session.Session, func()) {
	t.Helper()
	principal, err := e.ResolveLogin("postgres")
	if err != nil {
		t.Fatal(err)
	}
	admission, err := e.AdmitDatabase(t.Context(), principal, id, DatabaseSelector{Name: e.DatabaseName, Explicit: true})
	if err != nil {
		t.Fatal(err)
	}
	defer admission.Release()
	actor, err := e.StartSession(t.Context(), admission, session.SessionStart{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	return actor, func() {
		actor.RequestEnd(session.CleanClose)
		if err := actor.WaitEnd(context.Background()); err != nil {
			t.Error(err)
		}
	}
}

func autoprewarmSQL(ctx context.Context, actor *session.Session, sql string) (value sqltype.Value, err error) {
	statements, err := parser.Parse(sql)
	if err != nil {
		return value, err
	}
	if len(statements) != 1 {
		return value, fmt.Errorf("expected one statement: %s", sql)
	}
	op, err := actor.Acquire(ctx)
	if err != nil {
		return value, err
	}
	defer op.Done()
	result, err := EngineOf(actor).Execute(op, statements[0], 0, nil)
	if err != nil || result.Rows == nil {
		return value, err
	}
	defer func() { err = errors.Join(err, result.Rows.Close()) }()
	var row [1]sqltype.Value
	if present, err := result.Rows.Next(ctx, row[:]); err != nil || !present {
		return value, fmt.Errorf("expected one row for %s: present=%t, %w", sql, present, err)
	}
	value = row[0]
	if present, err := result.Rows.Next(ctx, row[:]); err != nil || present {
		return value, fmt.Errorf("expected EOF for %s: present=%t, %w", sql, present, err)
	}
	return value, nil
}

func autoprewarmRun(t *testing.T, actor *session.Session, sql string) sqltype.Value {
	t.Helper()
	value, err := autoprewarmSQL(t.Context(), actor, sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return value
}

func autoprewarmAssertCount(t *testing.T, actor *session.Session, sql string, want int64) {
	t.Helper()
	value := autoprewarmRun(t, actor, sql)
	n, err := value.Integer()
	if err != nil || value.Type().ID() != sqltype.Int8 || n != want {
		t.Fatalf("%s got %v (%v), want bigint %d", sql, value, err, want)
	}
}

func autoprewarmAssertVoid(t *testing.T, value sqltype.Value) {
	t.Helper()
	if value.Type() == nil || value.IsNull() || value.Type().ID() != sqltype.Void {
		t.Fatalf("worker start did not return non-null void: %v", value)
	}
}

func autoprewarmKey(t *testing.T, e *Engine, name string, fork int16, block int64) logicalBufferKey {
	t.Helper()
	view := e.CatalogRead()
	address, ok := view.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, Name: name})
	if !ok {
		t.Fatalf("missing genuine relation %s", name)
	}
	relation, _ := view.Relation(address)
	identity, ok := logicalBufferIdentity(view, relation)
	if !ok {
		t.Fatalf("relation %s is not eligible for a shared buffer", name)
	}
	return logicalBufferKey{logicalBufferIncarnation: identity, fork: fork, block: block}
}

func autoprewarmSnapshot(e *Engine) autoprewarmState {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if s := e.Cluster.autoprewarm; s != nil {
		return *s
	}
	return autoprewarmState{}
}

func autoprewarmAssertImage(t *testing.T, got []logicalBufferKey, want ...logicalBufferKey) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("capture %v, want %v", got, want)
	}
	for _, key := range want {
		if !slices.Contains(got, key) {
			t.Fatalf("capture %v missing %v", got, key)
		}
	}
}

func autoprewarmHeat(t *testing.T, s *session.Session, table, fork string, block int64) {
	t.Helper()
	query := fmt.Sprintf("SELECT pg_prewarm('%s'::regclass, 'buffer', '%s', %d, %d)", table, fork, block, block)
	autoprewarmAssertCount(t, s, query, 1)
}

func autoprewarmPin(t *testing.T, e *Engine, actor *session.Session, key logicalBufferKey) *logicalBufferRead {
	t.Helper()
	op, err := actor.Acquire(context.WithoutCancel(t.Context())) // Finished by cleanup after the test context ends.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(op.Done)
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := scope.Finish(nil); err != nil {
			t.Error(err)
		}
	})
	statements, err := parser.Parse("SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if err = scope.Gate(statements[0]); err != nil {
		t.Fatal(err)
	}
	e.Mu.Lock()
	source, err := e.CaptureQuerySourcesRelock(scope, nil, true)
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(source.Close)
	pin := &logicalBufferRead{engine: e, key: key, owner: actor.SessionToken, authority: source.Authority}
	pin.Open()
	t.Cleanup(pin.Close)
	if pin.entry == nil {
		t.Fatal("ordinary admission did not retain a shared pin")
	}
	return pin
}

// The external wrappers supply the real engine composition without introducing
// an engine -> core -> engine import cycle into these package-owner tests.
func RunAutoprewarmCapture(t *testing.T, newEngine func() *Engine) {
	for _, capacity := range []int64{2, 1 << 40} {
		t.Run(fmt.Sprint(capacity), func(t *testing.T) {
			e := newEngine()
			actor, end := autoprewarmSession(t, e, 1)
			defer end()
			pinner, endPinner := autoprewarmSession(t, e, 2)
			t.Cleanup(endPinner)
			autoprewarmRun(t, actor, "CREATE EXTENSION pg_prewarm")
			autoprewarmRun(t, actor, "CREATE TABLE capture_heap(k integer)")
			autoprewarmRun(t, actor, "INSERT INTO capture_heap SELECT generate_series(1,500)")
			autoprewarmAssertCount(t, actor, autoprewarmDumpSQL, 0)
			if e.Cluster.buffercache != nil || autoprewarmSnapshot(e).worker != 0 {
				t.Fatal("cold dump allocated a cache or started a worker")
			}
			cache := &logicalBufferCache{capacity: capacity}
			e.Mu.Lock()
			e.Cluster.buffercache = cache
			e.Mu.Unlock()
			keys := [3]logicalBufferKey{}
			for i := range keys {
				keys[i] = autoprewarmKey(t, e, "capture_heap", 0, int64(i))
			}
			autoprewarmHeat(t, actor, "capture_heap", "main", 0)
			autoprewarmHeat(t, actor, "capture_heap", "main", 1)
			pin := autoprewarmPin(t, e, pinner, keys[0])
			_, before := cache.snapshot()
			if len(before) != 2 || before[1].pins != 1 || before[1].usage != 2 || before[2].pins != 0 || before[2].usage != 1 {
				t.Fatal("fixture lost genuine heat or pin", before)
			}
			autoprewarmAssertCount(t, actor, autoprewarmDumpSQL, 2)
			detached := autoprewarmSnapshot(e).image
			autoprewarmAssertImage(t, detached, keys[0], keys[1])
			if _, after := cache.snapshot(); after[1] != before[1] || after[2] != before[2] {
				t.Fatal("capture changed usage or pins", before, after)
			}
			autoprewarmHeat(t, actor, "capture_heap", "main", 2)
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, keys[0], keys[1])
			want := keys[:]
			if capacity == 2 {
				want = []logicalBufferKey{keys[0], keys[2]}
			}
			autoprewarmAssertCount(t, actor, autoprewarmDumpSQL, int64(len(want)))
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, want...)
			autoprewarmAssertImage(t, detached, keys[0], keys[1])
			pin.Close()
			if pins := cache.aggregate().Pinned; pins != 0 {
				t.Fatal("capture retained a lease", pins)
			}
		})
	}
}

func RunAutoprewarmInterval(t *testing.T, newEngine func() *Engine) {
	t.Run("dynamic", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEngine()
			defer func() { e.Cluster.stopAutoprewarm(); synctest.Wait() }()
			starter, endStarter := autoprewarmSession(t, e, 1)
			defer endStarter()
			peer, endPeer := autoprewarmSession(t, e, 2)
			defer endPeer()
			autoprewarmRun(t, peer, "CREATE EXTENSION pg_prewarm")
			autoprewarmRun(t, peer, "CREATE TABLE timed_logged(k integer)")
			autoprewarmRun(t, peer, "INSERT INTO timed_logged SELECT generate_series(1,186)")
			autoprewarmRun(t, peer, "CREATE UNLOGGED TABLE timed_unlogged(k integer)")
			autoprewarmRun(t, peer, "INSERT INTO timed_unlogged VALUES (4)")
			autoprewarmRun(t, peer, "CREATE INDEX timed_unlogged_index ON timed_unlogged(k)")
			// The unlogged heap's init fork is empty in the model; its index
			// has a real init block. The index main fork inherits its parent.
			autoprewarmRun(t, peer, "SELECT k FROM timed_unlogged")
			autoprewarmHeat(t, peer, "timed_unlogged_index", "init", 0)
			autoprewarmHeat(t, peer, "timed_unlogged_index", "main", 0)
			autoprewarmHeat(t, peer, "timed_logged", "main", 0)
			main := autoprewarmKey(t, e, "timed_logged", 0, 0)
			newMain := autoprewarmKey(t, e, "timed_logged", 0, 1)
			unlogged := autoprewarmKey(t, e, "timed_unlogged", 0, 0)
			init := autoprewarmKey(t, e, "timed_unlogged_index", logicalInitFork, 0)
			indexMain := autoprewarmKey(t, e, "timed_unlogged_index", 0, 0)
			autoprewarmRun(t, starter, "BEGIN")
			autoprewarmAssertVoid(t, autoprewarmRun(t, starter, autoprewarmStartSQL))
			autoprewarmRun(t, starter, "ROLLBACK")
			endStarter()
			synctest.Wait()
			started := autoprewarmSnapshot(e)
			if started.worker == 0 || started.timer == nil || started.interval != 300*time.Second {
				t.Fatal("default dynamic schedule missing", started)
			}
			autoprewarmAssertImage(t, started.image, main, init)
			autoprewarmHeat(t, peer, "timed_logged", "main", 1)
			time.Sleep(300*time.Second - time.Nanosecond)
			synctest.Wait()
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, main, init)
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			next := autoprewarmSnapshot(e)
			autoprewarmAssertImage(t, next.image, main, newMain, init)
			if next.timer != started.timer || next.worker != started.worker {
				t.Fatal("periodic pass replaced the timer or generation")
			}
			autoprewarmAssertCount(t, peer, autoprewarmDumpSQL, 5)
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, main, newMain, unlogged, init, indexMain)
			e.Cluster.stopAutoprewarm()
			time.Sleep(300 * time.Second)
			synctest.Wait()
			stopped := autoprewarmSnapshot(e)
			if stopped.worker != 0 || stopped.timer != nil {
				t.Fatal("detached schedule still has a live generation", stopped)
			}
			autoprewarmAssertImage(t, stopped.image, main, newMain, unlogged, init, indexMain)
		})
	})
	t.Run("persistence_changes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEngine()
			defer func() { e.Cluster.stopAutoprewarm(); synctest.Wait() }()
			actor, end := autoprewarmSession(t, e, 1)
			defer end()
			pinner, endPinner := autoprewarmSession(t, e, 2)
			t.Cleanup(endPinner)
			autoprewarmRun(t, actor, "CREATE EXTENSION pg_prewarm")
			autoprewarmRun(t, actor, "CREATE TABLE timed_flip(k serial)")
			autoprewarmRun(t, actor, "INSERT INTO timed_flip VALUES (7)")
			autoprewarmRun(t, actor, "CREATE INDEX timed_flip_index ON timed_flip(k)")
			autoprewarmRun(t, actor, "CREATE TABLE timed_peer(k integer)")
			autoprewarmRun(t, actor, "INSERT INTO timed_peer VALUES (8)")
			autoprewarmHeat(t, actor, "timed_peer", "main", 0)
			peer := autoprewarmKey(t, e, "timed_peer", 0, 0)
			warmMain := func() []logicalBufferKey {
				keys := []logicalBufferKey{peer}
				for _, relation := range []string{"timed_flip", "timed_flip_index", "timed_flip_k_seq"} {
					autoprewarmHeat(t, actor, relation, "main", 0)
					keys = append(keys, autoprewarmKey(t, e, relation, 0, 0))
				}
				return keys
			}
			logged := warmMain()
			pin := autoprewarmPin(t, e, pinner, autoprewarmKey(t, e, "timed_flip", 0, 0))
			peerPin := &logicalBufferRead{engine: e, key: peer, owner: pin.owner, authority: pin.authority}
			peerPin.Open()
			defer peerPin.Close()
			peerEntry := peerPin.entry
			if peerEntry == nil {
				t.Fatal("unaffected relation did not retain its pin")
			}
			assertRepin := func(permanent bool) {
				t.Helper()
				old := pin.entry
				pin.Open()
				if pin.entry == nil || pin.entry == old || pin.entry.permanent != permanent {
					t.Fatalf("retained read did not reopen on replacement with permanence %t: %v", permanent, pin.entry)
				}
				peerPin.Open()
				if peerPin.entry != peerEntry || pin.cache.aggregate().Pinned != 2 {
					t.Fatal("publication lost an unaffected pin or reopen leaked a pin")
				}
			}
			e.InitAutoprewarm(true, false, time.Second)
			tick := func(want ...logicalBufferKey) {
				t.Helper()
				time.Sleep(time.Second)
				synctest.Wait()
				autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, want...)
			}
			tick(logged...)
			autoprewarmRun(t, actor, "BEGIN")
			autoprewarmRun(t, actor, "ALTER TABLE timed_flip SET UNLOGGED")
			autoprewarmHeat(t, actor, "timed_flip_index", "init", 0)
			tick(logged...) // The private init fork cannot enter the committed cache.
			autoprewarmRun(t, actor, "COMMIT")
			autoprewarmAssertCount(t, actor, autoprewarmDumpSQL, 1)
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, peer)
			unlogged := warmMain()
			assertRepin(false)
			autoprewarmHeat(t, actor, "timed_flip_index", "init", 0)
			autoprewarmHeat(t, actor, "timed_flip_k_seq", "init", 0)
			indexInit := autoprewarmKey(t, e, "timed_flip_index", logicalInitFork, 0)
			sequenceInit := autoprewarmKey(t, e, "timed_flip_k_seq", logicalInitFork, 0)
			tick(peer, indexInit, sequenceInit)
			autoprewarmAssertCount(t, actor, autoprewarmDumpSQL, 6)
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, append(unlogged, indexInit, sequenceInit)...)

			autoprewarmRun(t, actor, "ALTER TABLE timed_flip SET LOGGED")
			autoprewarmAssertCount(t, actor, autoprewarmDumpSQL, 1)
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, peer)
			logged = warmMain()
			assertRepin(true)
			tick(logged...)
		})
	})
	t.Run("preloaded_maximum", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEngine()
			defer func() { e.Cluster.stopAutoprewarm(); synctest.Wait() }()
			const interval = 2147483 * time.Second
			e.InitAutoprewarm(true, false, interval)
			started := autoprewarmSnapshot(e)
			if started.worker == 0 || started.timer == nil || started.interval != interval || e.Cluster.buffercache != nil {
				t.Fatal("enabled preload did not start on a cold cluster", started)
			}
			actor, end := autoprewarmSession(t, e, 1)
			defer end()
			autoprewarmRun(t, actor, "CREATE TABLE timed_auto(k integer)")
			autoprewarmRun(t, actor, "INSERT INTO timed_auto VALUES (7)")
			autoprewarmRun(t, actor, "SELECT k FROM timed_auto")
			key := autoprewarmKey(t, e, "timed_auto", 0, 0)
			time.Sleep(interval - time.Nanosecond)
			synctest.Wait()
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image)
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			next := autoprewarmSnapshot(e)
			autoprewarmAssertImage(t, next.image, key)
			if next.worker != started.worker || next.timer != started.timer {
				t.Fatal("automatic worker did not reuse its schedule")
			}
		})
	})
	t.Run("manual_zero", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEngine()
			defer func() { e.Cluster.stopAutoprewarm(); synctest.Wait() }()
			e.InitAutoprewarm(false, false, 0)
			actor, end := autoprewarmSession(t, e, 1)
			defer end()
			autoprewarmRun(t, actor, "CREATE EXTENSION pg_prewarm")
			autoprewarmAssertVoid(t, autoprewarmRun(t, actor, autoprewarmStartSQL))
			started := autoprewarmSnapshot(e)
			if started.worker == 0 || started.timer != nil {
				t.Fatal("zero interval did not start without a timer", started)
			}
			autoprewarmRun(t, actor, "CREATE TABLE timed_zero(k integer)")
			autoprewarmRun(t, actor, "INSERT INTO timed_zero VALUES (7)")
			autoprewarmRun(t, actor, "SELECT k FROM timed_zero")
			time.Sleep(time.Hour)
			synctest.Wait()
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image)
			autoprewarmAssertCount(t, actor, autoprewarmDumpSQL, 1)
			autoprewarmAssertImage(t, autoprewarmSnapshot(e).image, autoprewarmKey(t, e, "timed_zero", 0, 0))
		})
	})
}

func RunAutoprewarmCollection(t *testing.T, newEngine func() *Engine) {
	const delay = 30 * time.Minute
	abandon := func() (weak.Pointer[DatabaseCluster], *time.Timer) {
		e := newEngine()
		e.InitAutoprewarm(true, false, delay)
		_, end := autoprewarmSession(t, e, 1)
		end()
		s := autoprewarmSnapshot(e)
		if s.worker == 0 || s.timer == nil || !s.timer.Reset(delay) {
			t.Fatal("preloaded worker did not leave a real armed timer after session close")
		}
		return weak.Make(e.Cluster), s.timer
	}
	target, timer := abandon()
	defer timer.Stop()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		// Extend the same long deadline while it is armed. The first false
		// proves cleanup stopped it; it could not otherwise have fired yet.
		if target.Value() == nil && !timer.Reset(delay) {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("abandoned cluster/real timer not collected (cluster remains reachable: %t)", target.Value() != nil)
}
