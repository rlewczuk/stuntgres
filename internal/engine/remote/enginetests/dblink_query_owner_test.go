package remote_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

// These probes return boundary values or block for teardown; no test claims
// successful endpoint SQL execution from them. The reference cases use real PIDs.
type dblinkQueryWireProbe struct {
	execute func(context.Context) ([]catalog.ExternalSQLResult, error)
	cancel  func(context.Context) error
	close   func() error
}

func (p *dblinkQueryWireProbe) Execute(ctx context.Context, _ string) ([]catalog.ExternalSQLResult, error) {
	return p.execute(ctx)
}
func (p *dblinkQueryWireProbe) Cancel(ctx context.Context) error { return p.cancel(ctx) }
func (p *dblinkQueryWireProbe) Close(context.Context) error      { return p.close() }
func (*dblinkQueryWireProbe) Info() catalog.ExternalSQLConnectionInfo {
	return catalog.ExternalSQLConnectionInfo{}
}
func (*dblinkQueryWireProbe) DrainNotifications(context.Context) ([]catalog.ExternalSQLNotification, error) {
	return nil, nil
}
func (p *dblinkQueryWireProbe) Open(context.Context, catalog.ExternalSQLConnectRequest) (catalog.ExternalSQLConnection, error) {
	wire := *p
	return &wire, nil
}

func awaitDblinkQueryProbe[T any](t *testing.T, ctx context.Context, ch <-chan T, event string) T {
	t.Helper()
	select {
	case outcome := <-ch:
		return outcome
	case <-ctx.Done():
		t.Fatal(event, ctx.Err())
		var zero T
		return zero
	}
}

func TestDblinkQueryOwner(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	owner := remote.NewHolder(op.Session)
	if _, err := op.Attach(session.ExternalSQL, owner); err != nil {
		t.Fatal(err)
	}
	request := catalog.ExternalSQLConnectRequest{ConninfoPresent: true, Conninfo: "dbname=negative_only"}
	begin := func(ctx context.Context, wire *dblinkQueryWireProbe, mode string) *remote.DblinkOpen {
		t.Helper()
		provider := &catalog.ExternalSQLProviderDefinition{Name: "dblink-query-boundary", Version: "1", Provider: wire}
		var opening *remote.DblinkOpen
		var err error
		if mode == "transient" {
			opening, err = owner.BeginDblinkQuery(ctx, op, provider, request)
		} else {
			opening, err = owner.BeginDblink(ctx, op, provider, request, "", mode == "named")
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := opening.Open(); err != nil {
			_ = opening.Finish()
			t.Fatal(err)
		}
		return opening
	}
	ok := func() error { return nil }
	ctx := op.Context()

	t.Run("managed-outcome", func(t *testing.T) {
		sqlFailure := sqlstate.New("22012", "division by zero")
		prefix := []catalog.ExternalSQLResult{{Tuple: true, Columns: []catalog.ExternalSQLColumn{{TypeOID: 23}}, RowCount: 1, Cells: []catalog.ExternalSQLCell{{Text: "7"}}}}
		var replyErr error = sqlFailure
		wire := &dblinkQueryWireProbe{
			execute: func(context.Context) ([]catalog.ExternalSQLResult, error) { return prefix, replyErr },
			cancel:  func(context.Context) error { return nil },
			close:   ok,
		}
		pending := begin(ctx, wire, "transient")
		defer pending.Finish()
		if _, err := pending.Publish(); err == nil {
			t.Fatal("transient published")
		}
		if _, ok := owner.LookupDblink("", false); ok || len(owner.DblinkNames()) != 0 {
			t.Fatal("transient appeared in named or default handles")
		}
		queryCtx, link := pending.QueryLink()
		rows, terminal, err := link.Execute(queryCtx, "remote", ok)
		if len(rows) != 1 || terminal != sqlFailure || err != nil {
			t.Fatalf("SQL result prefix was not transferred: %v %v %v", rows, terminal, err)
		}
		replyErr = driver.ErrBadConn
		rows, terminal, err = link.Execute(queryCtx, "remote", ok)
		if rows != nil || terminal != nil || err == nil || errors.Is(err, driver.ErrBadConn) {
			t.Fatalf("host sentinel became replayable or usable: %v %v %v", rows, terminal, err)
		}
		replyErr = sqlFailure
		prefix[0].Columns[0].Format = 1
		rows, terminal, err = link.Execute(queryCtx, "remote", ok)
		if rows != nil || terminal != nil || err == nil || errors.Is(err, sqlFailure) {
			t.Fatalf("malformed SQL prefix escaped validation: %v %v %v", rows, terminal, err)
		}

		// Replacing a published default lends the same managed implementation
		// with the generic interface, which must never return a prefix on error.
		first := begin(ctx, wire, "default")
		defer first.Finish()
		if _, err := first.Publish(); err != nil {
			t.Fatal(err)
		}
		second := begin(ctx, wire, "default")
		defer second.Finish()
		oldDefault, err := second.Publish()
		if oldDefault == nil || err != nil {
			t.Fatalf("replace default: %v %v", oldDefault, err)
		}
		defer oldDefault.Close(ctx)
		defer owner.DisconnectDblink(ctx, "", false)
		prefix[0].Columns[0].Format = 0
		if got, err := oldDefault.Execute(ctx, "remote"); got != nil || err != sqlFailure {
			t.Fatalf("generic Execute transferred SQL prefix: %v %v", got, err)
		}

		persistent := begin(ctx, wire, "named")
		defer persistent.Finish()
		if _, err := persistent.Publish(); err != nil {
			t.Fatal(err)
		}
		defer owner.DisconnectDblink(ctx, "", true)
		old := begin(ctx, wire, "transient")
		defer old.Finish()
		if _, ok := owner.LookupDblink("", true); !ok || len(owner.DblinkNames()) != 1 {
			t.Fatal("transient shadowed or reserved the named handle")
		}
	})

	t.Run("persistent-cancel-drains", func(t *testing.T) {
		guard, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		caller, interrupt := context.WithCancel(guard)
		defer interrupt()
		entered := make(chan context.Context, 1)
		dispatched := make(chan context.Context, 1)
		drain, drained, releaseCancel := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var executions, cancels, closes atomic.Int32
		wire := &dblinkQueryWireProbe{
			execute: func(wireCtx context.Context) ([]catalog.ExternalSQLResult, error) {
				if executions.Add(1) != 1 {
					return []catalog.ExternalSQLResult{{CommandTag: "SET"}}, nil
				}
				entered <- wireCtx
				defer close(drained)
				select {
				case <-drain:
					return nil, sqlstate.New("57014", "canceling statement due to user request")
				case <-wireCtx.Done():
					return nil, wireCtx.Err()
				case <-guard.Done():
					return nil, guard.Err()
				}
			},
			cancel: func(request context.Context) error {
				if cancels.Add(1) == 1 {
					dispatched <- request
				}
				select {
				case <-releaseCancel:
					// The command already drained, so its wire stays usable.
					return errors.New("cancel dispatch failed")
				case <-request.Done():
					return request.Err()
				}
			},
			close: func() error { closes.Add(1); return nil },
		}
		pending := begin(guard, wire, "named")
		if _, err := pending.Publish(); err != nil {
			t.Fatal(err)
		}
		if err := pending.Finish(); err != nil {
			t.Fatal(err)
		}
		link, found := owner.LookupDblink("", true)
		if !found {
			t.Fatal("published link missing")
		}
		done := make(chan error, 1)
		go func() {
			_, _, err := link.Execute(caller, "blocked", ok)
			done <- err
		}()
		wireCtx := awaitDblinkQueryProbe(t, guard, entered, "wire entry")
		interrupt()
		request := awaitDblinkQueryProbe(t, guard, dispatched, "cancel dispatch")
		if wireCtx.Err() != nil || request.Err() != nil {
			t.Fatal("caller cancellation interrupted wire drain or blocked dispatch", wireCtx.Err(), request.Err())
		}
		close(drain)
		awaitDblinkQueryProbe(t, guard, drained, "terminal response")
		select {
		case err := <-done:
			t.Fatal("command released before provider Cancel joined", err)
		default:
		}
		close(releaseCancel)
		if err := awaitDblinkQueryProbe(t, guard, done, "interrupted return"); !errors.Is(err, context.Canceled) {
			t.Fatal("caller cancellation did not take precedence", err)
		}
		reused, found := owner.LookupDblink("", true)
		if !found || reused != link {
			t.Fatal("drained link was replaced or retired")
		}
		results, terminal, err := reused.Execute(guard, "reuse", ok)
		if err != nil || terminal != nil || len(results) != 1 || results[0].CommandTag != "SET" || cancels.Load() != 1 || closes.Load() != 0 {
			t.Fatal("drained wire was not reusable", results, terminal, err, cancels.Load(), closes.Load())
		}
		if err := owner.DisconnectDblink(guard, "", true); err != nil {
			t.Fatal(err)
		}
	})

	for _, scenario := range []string{"failed-dispatch-with-replacement", "drain-deadline", "detach-during-dispatch"} {
		t.Run(scenario, func(t *testing.T) {
			guard, stop := context.WithTimeout(ctx, 5*time.Second)
			defer stop()
			caller, interrupt := context.WithCancel(guard)
			defer interrupt()
			entered, hardAborted, releaseCancel := make(chan struct{}), make(chan struct{}), make(chan struct{})
			dispatched := make(chan context.Context, 1)
			var executions, cancels, closes atomic.Int32
			wire := &dblinkQueryWireProbe{
				execute: func(wireCtx context.Context) ([]catalog.ExternalSQLResult, error) {
					if executions.Add(1) != 1 {
						return nil, nil
					}
					close(entered)
					select {
					case <-wireCtx.Done():
						close(hardAborted)
						return nil, wireCtx.Err()
					case <-guard.Done():
						return nil, guard.Err()
					}
				},
				cancel: func(request context.Context) error {
					if cancels.Add(1) == 1 {
						dispatched <- request
					}
					if scenario == "drain-deadline" {
						return nil // Request sent, but no terminal response follows.
					}
					select {
					case <-releaseCancel:
						if scenario == "failed-dispatch-with-replacement" {
							return errors.New("cancel dispatch failed")
						}
						return nil
					case <-request.Done():
						return request.Err()
					}
				},
				close: func() error {
					closes.Add(1)
					if scenario == "drain-deadline" {
						return errors.New("close broken transport")
					}
					return nil
				},
			}
			named := scenario == "drain-deadline"
			mode := "default"
			if named {
				mode = "named"
			}
			pending := begin(guard, wire, mode)
			if _, err := pending.Publish(); err != nil {
				t.Fatal(err)
			}
			if err := pending.Finish(); err != nil {
				t.Fatal(err)
			}
			old, found := owner.LookupDblink("", named)
			if !found {
				t.Fatal("published link missing")
			}
			done := make(chan error, 1)
			go func() {
				_, _, err := old.Execute(caller, "blocked", ok)
				done <- err
			}()
			awaitDblinkQueryProbe(t, guard, entered, "wire entry")
			interrupt()
			request := awaitDblinkQueryProbe(t, guard, dispatched, "cancel dispatch")
			var cleanup chan error
			switch scenario {
			case "failed-dispatch-with-replacement":
				next := begin(guard, &dblinkQueryWireProbe{
					execute: func(context.Context) ([]catalog.ExternalSQLResult, error) {
						return []catalog.ExternalSQLResult{{CommandTag: "INSERT 0 1"}}, nil
					},
					cancel: func(context.Context) error { return nil },
					close:  ok,
				}, "default")
				if previous, err := next.Publish(); previous == nil || err != nil {
					t.Fatal("publish concurrent replacement", previous, err)
				}
				if err := next.Finish(); err != nil {
					t.Fatal(err)
				}
				close(releaseCancel)
			case "detach-during-dispatch":
				detached := owner.DetachDblink()
				cleanup = make(chan error, 1)
				go func() { cleanup <- detached.Close() }()
				awaitDblinkQueryProbe(t, guard, hardAborted, "owner hard abort")
				if err := request.Err(); err != nil {
					t.Fatal("owner teardown waited for cancellation grace", err)
				}
				close(releaseCancel)
			}
			if err := awaitDblinkQueryProbe(t, guard, done, "interrupted return"); !errors.Is(err, context.Canceled) {
				t.Fatal("caller cancellation did not take precedence", err)
			}
			if cleanup != nil {
				if err := awaitDblinkQueryProbe(t, guard, cleanup, "detached close"); err != nil {
					t.Fatal(err)
				}
			}
			if cancels.Load() != 1 || closes.Load() != 1 {
				t.Fatal("lost or replayed old transport cleanup", cancels.Load(), closes.Load())
			}
			if _, _, err := old.Execute(guard, "retired", ok); err == nil || executions.Load() != 1 {
				t.Fatal("stale borrow reentered retired transport", err, executions.Load())
			}
			link, found := owner.LookupDblink("", named)
			switch scenario {
			case "detach-during-dispatch":
				if found {
					t.Fatal("detached link remained published")
				}
				return
			case "drain-deadline":
				// The dead handle keeps its name until the caller disconnects it.
				if !found || link != old || len(owner.DblinkNames()) != 1 {
					t.Fatal("lost link was replaced or removed", found, owner.DblinkNames())
				}
				var lost *sqlstate.Error
				if _, _, err := link.Execute(guard, "lost", ok); !errors.As(err, &lost) || lost.Code != "XX000" || executions.Load() != 1 {
					t.Fatal("lost link reached a transport", err, executions.Load())
				}
				if err := owner.DisconnectDblink(guard, "", true); err != nil || len(owner.DblinkNames()) != 0 || closes.Load() != 1 {
					t.Fatal("disconnect lost link", err, owner.DblinkNames(), closes.Load())
				}
				return
			}
			if !found || link == old {
				t.Fatal("retirement removed the replacement")
			}
			results, terminal, err := link.Execute(guard, "replacement", ok)
			if err != nil || terminal != nil || len(results) != 1 || results[0].CommandTag != "INSERT 0 1" {
				t.Fatal("replacement not usable", results, terminal, err)
			}
			if err := owner.DisconnectDblink(guard, "", false); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("detached-active", func(t *testing.T) {
		guard, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		entered, canceled := make(chan struct{}), make(chan struct{})
		closed, releaseClose := make(chan struct{}), make(chan struct{})
		var cancels, closes atomic.Int32
		closeFailure := errors.New("joined close failure")
		wire := &dblinkQueryWireProbe{
			execute: func(context.Context) ([]catalog.ExternalSQLResult, error) {
				close(entered)
				select {
				case <-canceled:
					return nil, nil
				case <-guard.Done():
					return nil, guard.Err()
				}
			},
			cancel: func(context.Context) error {
				if cancels.Add(1) == 1 {
					close(canceled)
				}
				return nil
			},
			close: func() error {
				closes.Add(1)
				close(closed)
				select {
				case <-releaseClose:
				case <-guard.Done():
				}
				return closeFailure
			},
		}
		pending := begin(guard, wire, "transient")
		queryCtx, link := pending.QueryLink()
		type outcome struct{ command, cleanup error }
		invocation, cleanup := make(chan outcome, 1), make(chan error, 1)
		invocationDone := make(chan struct{})
		var cleanupDone chan struct{}
		defer func() {
			stop()
			join, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, done := range []chan struct{}{invocationDone, cleanupDone} {
				if done == nil {
					continue
				}
				select {
				case <-done:
				case <-join.Done():
					t.Error("owner probe did not join")
				}
			}
		}()
		go func() {
			defer close(invocationDone)
			_, _, err := link.Execute(queryCtx, "remote", ok)
			invocation <- outcome{err, pending.Finish()}
		}()
		select {
		case <-entered:
		case <-guard.Done():
			t.Fatal(guard.Err())
		}
		detached := owner.DetachDblink()
		cleanupDone = make(chan struct{})
		go func() {
			defer close(cleanupDone)
			cleanup <- detached.Close()
		}()
		select {
		case <-closed:
		case <-guard.Done():
			t.Fatal("detach did not cancel the wire and reach Close", guard.Err())
		}
		select {
		case err := <-cleanup:
			t.Fatal("detach returned before Close joined", err)
		default:
		}
		close(releaseClose)
		select {
		case result := <-invocation:
			if !errors.Is(result.command, context.Canceled) || !errors.Is(result.cleanup, closeFailure) {
				t.Fatalf("command or sticky cleanup changed: %+v", result)
			}
		case <-guard.Done():
			t.Fatal(guard.Err())
		}
		select {
		case got := <-cleanup:
			if !errors.Is(got, closeFailure) || cancels.Load() != 1 || closes.Load() != 1 {
				t.Fatalf("detach cleanup ownership: %v, cancels=%d closes=%d", got, cancels.Load(), closes.Load())
			}
		case <-guard.Done():
			t.Fatal(guard.Err())
		}
	})
}
