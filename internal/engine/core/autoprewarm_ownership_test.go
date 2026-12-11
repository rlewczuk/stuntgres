package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core/contrib"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func autoprewarmWithHost(t *testing.T, ctx context.Context, actor *session.Session, check func(*StatementScope, contribRuntime)) {
	t.Helper()
	op, err := actor.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	scope, err := EngineOf(actor).StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Finish(nil)
	statements, err := parser.Parse("SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if err = scope.Gate(statements[0]); err != nil {
		t.Fatal(err)
	}
	check(scope, contribRuntime{contrib.RuntimeOf((*statementHost)(scope))})
}

func autoprewarmDiagnostic(t *testing.T, err error, code, message string) {
	t.Helper()
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != code || diagnostic.Message != message {
		t.Fatalf("got %v, want %s %s", err, code, message)
	}
}

func autoprewarmRejectBeforePublish(t *testing.T, e *Engine, admin *session.Session, image []logicalBufferKey) {
	t.Helper()
	actor, end := autoprewarmSession(t, e, 9)
	defer end()
	var start, dump plan.InstalledAutoprewarmExpr
	func() {
		op, err := admin.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer op.Done()
		binder := NewExpressionBinder(op.Context(), e, sqltype.InputEnvironment{}, op, nil)
		binder.Clause.AggregateClause = "FROM"
		binder.Query.Namespace = &analyze.QueryNamespace{}
		bind := func(name string) plan.InstalledAutoprewarmExpr {
			raw := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: name}}}, Pos: parser.Position{Character: 8}}
			node, err := binder.BindFunctionSource(raw)
			if err != nil {
				t.Fatal(err)
			}
			call, ok := node.(plan.InstalledAutoprewarmExpr)
			if !ok {
				t.Fatalf("%s bound as %T", name, node)
			}
			return call
		}
		start, dump = bind("autoprewarm_start_worker"), bind("autoprewarm_dump_now")
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	autoprewarmWithHost(t, ctx, actor, func(scope *StatementScope, rt contribRuntime) {
		stale := start
		stale.Ref.Epoch++
		if _, err := rt.Autoprewarm(stale); !errors.Is(err, ids.ErrCatalogReplaced) {
			t.Fatalf("final owner accepted a different catalog epoch: %v", err)
		}
		// Cancel an admitted operation after it takes the owner mutex and
		// before it can acquire cluster authority. TryLock is an observation;
		// neither test path joins while holding cluster metadata.
		result := make(chan error, 1)
		e.Mu.Lock()
		go func() { _, err := rt.Autoprewarm(dump); result <- err }()
		admitted := false
		for range 100_000 {
			if !scope.Owner.Mu.TryLock() {
				admitted = true
				break
			}
			scope.Owner.Mu.Unlock()
			runtime.Gosched()
		}
		cancel()
		e.Mu.Unlock()
		if err := <-result; !admitted || !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled final acquisition: owner locked=%t, err=%v", admitted, err)
		}
	})
	autoprewarmRun(t, admin, "CREATE ROLE apw_private_actor")
	autoprewarmRun(t, admin, "REVOKE EXECUTE ON FUNCTION autoprewarm_start_worker(), autoprewarm_dump_now() FROM PUBLIC")
	autoprewarmRun(t, actor, "SET ROLE apw_private_actor")
	autoprewarmWithHost(t, t.Context(), actor, func(_ *StatementScope, rt contribRuntime) {
		_, err := rt.Autoprewarm(start)
		autoprewarmDiagnostic(t, err, "42501", "permission denied for function autoprewarm_start_worker")
		_, err = rt.Autoprewarm(dump)
		autoprewarmDiagnostic(t, err, "42501", "permission denied for function autoprewarm_dump_now")
	})
	state := autoprewarmSnapshot(e)
	if state.worker != 0 || state.timer != nil || len(state.image) == 0 || &state.image[0] != &image[0] {
		t.Fatal("canceled, stale or denied admission changed owner state", state)
	}
}

func autoprewarmPeer(t *testing.T, root *Engine, admin *session.Session) (*Engine, logicalBufferKey) {
	t.Helper()
	autoprewarmRun(t, admin, "CREATE DATABASE apw_peer")
	peer, err := root.SelectDatabase(t.Context(), "apw_peer")
	if err != nil {
		t.Fatal(err)
	}
	actor, end := autoprewarmSession(t, peer, 11)
	defer end()
	return peer, autoprewarmCreateHot(t, peer, actor, "peer_heap")
}

func autoprewarmCreateHot(t *testing.T, e *Engine, actor *session.Session, name string) logicalBufferKey {
	t.Helper()
	autoprewarmRun(t, actor, "CREATE TABLE "+name+"(k integer)")
	autoprewarmRun(t, actor, "INSERT INTO "+name+" VALUES (1)")
	autoprewarmRun(t, actor, "SELECT k FROM "+name)
	return autoprewarmKey(t, e, name, 0, 0)
}

const autoprewarmRestoreImage = `
CREATE EXTENSION pg_prewarm;
CREATE TABLE stage_heap(k integer);
INSERT INTO stage_heap VALUES (1);
CREATE TABLE restored_heap(k integer CHECK (CASE
  WHEN pg_prewarm('stage_heap'::regclass) = 1 THEN autoprewarm_dump_now() = 1
  ELSE false END));
INSERT INTO restored_heap VALUES (2);`

func RunAutoprewarmOwnership(t *testing.T, newEngine func() *Engine, reset func(context.Context, *Engine) error, restore func(context.Context, *Engine, io.Reader) error) {
	for _, boundary := range []string{"reset", "restore", "drop"} {
		t.Run("race_"+boundary, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEngine()
				defer func() { e.Cluster.stopAutoprewarm(); synctest.Wait() }()
				admin, endAdmin := autoprewarmSession(t, e, 1)
				defer endAdmin()
				autoprewarmRun(t, admin, "CREATE EXTENSION pg_prewarm")
				rootKey := autoprewarmCreateHot(t, e, admin, "root_heap")
				peer, peerKey := autoprewarmPeer(t, e, admin)
				autoprewarmAssertCount(t, admin, autoprewarmDumpSQL, 2)
				detached := autoprewarmSnapshot(e).image
				autoprewarmAssertImage(t, detached, rootKey, peerKey)
				if boundary == "reset" {
					autoprewarmRejectBeforePublish(t, e, admin, detached)
				}

				const starters = 4
				var starts [starters]struct {
					value sqltype.Value
					err   error
				}
				var candidates [starters]*session.Session
				for i := range candidates {
					actor, end := autoprewarmSession(t, e, ids.SessionID(i+2))
					defer end()
					candidates[i] = actor
				}
				capturer, endCapture := autoprewarmSession(t, e, 7)
				defer endCapture()
				gate := make(chan struct{})
				var group sync.WaitGroup
				for i, actor := range candidates {
					group.Go(func() {
						<-gate
						starts[i].value, starts[i].err = autoprewarmSQL(t.Context(), actor, autoprewarmStartSQL)
					})
				}
				var captured sqltype.Value
				var captureErr, controlErr error
				group.Go(func() {
					<-gate
					captured, captureErr = autoprewarmSQL(t.Context(), capturer, autoprewarmDumpSQL)
				})
				group.Go(func() {
					<-gate
					switch boundary {
					case "reset":
						controlErr = reset(t.Context(), peer)
					case "restore":
						controlErr = restore(t.Context(), peer, strings.NewReader(autoprewarmRestoreImage))
					case "drop":
						_, controlErr = autoprewarmSQL(t.Context(), admin, "DROP DATABASE apw_peer")
					}
				})
				close(gate)
				group.Wait()
				synctest.Wait()
				if captureErr != nil || controlErr != nil {
					t.Fatal("capture/control race", captureErr, controlErr)
				}
				if n, err := captured.Integer(); err != nil || (n != 1 && n != 2) {
					t.Fatal("capture did not see an entire cut", n, err)
				}
				state := autoprewarmSnapshot(e)
				if state.worker == 0 || state.timer == nil {
					t.Fatal("no live schedule after election", state)
				}
				message := fmt.Sprintf("autoprewarm worker is already running under PID %d", state.worker)
				success := 0
				for _, outcome := range starts {
					if outcome.err == nil {
						autoprewarmAssertVoid(t, outcome.value)
						success++
					} else {
						autoprewarmDiagnostic(t, outcome.err, "55000", message)
					}
				}
				if success != 1 {
					t.Fatal("parallel start winners", success)
				}
				_, err := autoprewarmSQL(t.Context(), admin, autoprewarmStartSQL)
				autoprewarmDiagnostic(t, err, "55000", message)
				autoprewarmAssertImage(t, state.image, rootKey)
				autoprewarmAssertImage(t, detached, rootKey, peerKey)
				autoprewarmAssertCount(t, admin, autoprewarmDumpSQL, 1)
				if after := autoprewarmSnapshot(e); after.timer != state.timer || after.worker != state.worker {
					t.Fatal("manual capture disturbed the running generation")
				}
			})
		})
	}
	t.Run("live_boundaries", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEngine()
			defer func() { e.Cluster.stopAutoprewarm(); synctest.Wait() }()
			admin, end := autoprewarmSession(t, e, 1)
			defer end()
			autoprewarmRun(t, admin, "CREATE EXTENSION pg_prewarm")
			rootKey := autoprewarmCreateHot(t, e, admin, "root_heap")
			peer, peerKey := autoprewarmPeer(t, e, admin)
			autoprewarmAssertVoid(t, autoprewarmRun(t, admin, autoprewarmStartSQL))
			synctest.Wait() // The immediate tick cannot mask a missing retirement filter.
			prior := autoprewarmSnapshot(e)
			autoprewarmAssertImage(t, prior.image, rootKey, peerKey)
			check := func(want ...logicalBufferKey) {
				t.Helper()
				after := autoprewarmSnapshot(e)
				if after.worker != prior.worker || after.timer != prior.timer {
					t.Fatal("catalog publication changed leader ownership", prior, after)
				}
				autoprewarmAssertImage(t, after.image, want...)
			}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			if err := reset(canceled, peer); !errors.Is(err, context.Canceled) {
				t.Fatal("canceled Reset", err)
			}
			if err := restore(t.Context(), peer, strings.NewReader(autoprewarmRestoreImage+`
CREATE TABLE cannot_start(k integer CHECK (autoprewarm_start_worker() IS NOT NULL));
INSERT INTO cannot_start VALUES (3);`)); err == nil || !strings.Contains(err.Error(), "restore cannot stage non-retractable effects") {
				t.Fatal("failed Restore did not execute the stage-only worker guard", err)
			}
			check(rootKey, peerKey)
			if after := autoprewarmSnapshot(e); &after.image[0] != &prior.image[0] {
				t.Fatal("failed controls replaced the captured image")
			}
			if err := reset(t.Context(), peer); err != nil {
				t.Fatal(err)
			}
			check(rootKey)
			actor, endPeer := autoprewarmSession(t, peer, 11)
			defer endPeer()
			resetKey := autoprewarmCreateHot(t, peer, actor, "reset_heap")
			autoprewarmAssertCount(t, admin, autoprewarmDumpSQL, 2)
			check(rootKey, resetKey)
			if err := restore(t.Context(), peer, strings.NewReader(autoprewarmRestoreImage)); err != nil {
				t.Fatal("stage-local dump and cache admission did not replay", err)
			}
			check(rootKey)
			autoprewarmAssertCount(t, admin, autoprewarmDumpSQL, 1)
			autoprewarmRun(t, actor, "SELECT k FROM stage_heap")
			restoredKey := autoprewarmKey(t, peer, "stage_heap", 0, 0)
			autoprewarmAssertCount(t, admin, autoprewarmDumpSQL, 2)
			check(rootKey, restoredKey)
			endPeer()
			autoprewarmRun(t, admin, "DROP DATABASE apw_peer")
			check(rootKey)
			autoprewarmAssertImage(t, prior.image, rootKey, peerKey)
		})
	})
}
