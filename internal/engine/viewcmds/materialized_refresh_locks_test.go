package viewcmds_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/viewcmds"
	"stuntgres/internal/parser"
)

func refreshUnitScope(t *testing.T, e *core.Engine, ctx context.Context) *core.StatementScope {
	t.Helper()
	session := enginetest.StartSession(t, e, nil)
	op, err := session.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := e.StartStatement(op)
	if err != nil {
		op.Done()
		t.Fatal(err)
	}
	t.Cleanup(func() { scope.Finish(nil); op.Done() })
	stmt := &parser.RefreshMaterializedView{}
	if err := scope.Gate(stmt); err != nil {
		t.Fatal(err)
	}
	return scope
}

func TestMaterializedRefreshLocks(t *testing.T) {
	for _, tc := range []struct {
		name            string
		target          bool
		held            lock.Mode
		noData, blocked bool
	}{
		{"reader_target", true, lock.AccessShare, false, true},
		{"refresh_target", true, lock.AccessExclusive, false, true},
		{"source_exclusive", false, lock.AccessExclusive, false, true},
		{"source_insert", false, lock.RowExclusive, false, false},
		{"no_data_source_exclusive", false, lock.AccessExclusive, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine.New()
			d := refreshUnitRelation(t, e)
			stage, source := queryCreateStage(t, e, "refresh_unit_source", 1)
			queryCreatePublish(t, e, stage)
			sourceRef := e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), source.Address())
			d.View = stored.ViewOf(d).With(func(p *stored.ViewParts) {
				p.Sources = []stored.ViewLeaf{{Ref: sourceRef, Attributes: source.Attributes, Reads: source.Attributes}}
			})
			holder := enginetest.StartSession(t, e, nil)
			tx := enginetest.TransactionBegin(t, holder)
			ref := sourceRef
			if tc.target {
				ref.Address = d.Address()
			}
			if err := e.Locks.Acquire(context.Background(), holder.Transactions.Ticket, lock.Resource{ObjectRef: ref}, tc.held); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			scope := refreshUnitScope(t, e, ctx)
			stmt := &parser.RefreshMaterializedView{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: d.Name()}}}, NoData: tc.noData}
			done := make(chan error, 1)
			go func() { done <- core.ScopeAcquireMaterializedRefresh(scope, stmt) }()
			joined := false
			defer func() {
				cancel()
				enginetest.TransactionEnd(t, holder, tx, false)
				if !joined {
					enginetest.LockAwait(t, done, context.Canceled)
				}
			}()
			if tc.blocked {
				enginetest.LockPending(t, e, 1)
				cancel()
				enginetest.LockAwait(t, done, context.Canceled)
				joined = true
				if err := scope.Finish(context.Canceled); err == nil {
					t.Fatal("canceled refresh scope succeeded")
				}
			} else {
				enginetest.LockAwait(t, done, nil)
				joined = true
				if tc.noData && len(scope.MaterializedOrZero().Sources) != 0 {
					t.Fatal("NO DATA traversed sources")
				}
				if !tc.noData && len(scope.MaterializedOrZero().Sources) != 2 {
					t.Fatal("DATA did not retain source fences")
				}
				if err := scope.Finish(nil); err != nil {
					t.Fatal(err)
				}
			}
			lockState := e.Locks.Inspect()
			for _, entry := range lockState.Resources {
				if len(entry.Pending) != 0 {
					t.Error("refresh leaked pending lock")
				}
			}
		})
	}
}

func TestMaterializedRefreshQueuedReplacement(t *testing.T) {
	for _, noData := range []bool{false, true} {
		name := "data_data"
		if noData {
			name = "no_data_data"
		}
		t.Run(name, func(t *testing.T) {
			e := engine.New()
			d := refreshUnitRelation(t, e)
			original := e.Storage.Relations[d.Address()]
			first := &parser.RefreshMaterializedView{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: d.Name()}}}, NoData: noData}
			second := &parser.RefreshMaterializedView{Name: first.Name}
			a := refreshUnitScope(t, e, context.Background())
			if err := core.ScopeAcquireMaterializedRefresh(a, first); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			b := refreshUnitScope(t, e, ctx)
			done := make(chan error, 1)
			go func() { done <- core.ScopeAcquireMaterializedRefresh(b, second) }()
			joined := false
			defer func() {
				cancel()
				a.Finish(nil)
				if !joined {
					enginetest.LockAwait(t, done, context.Canceled)
				}
			}()
			enginetest.LockPending(t, e, 1)
			before := e.Visibility.CommitSeq()
			execute := func(scope *core.StatementScope, stmt *parser.RefreshMaterializedView) {
				t.Helper()
				e.Mu.Lock()
				auth, err := e.AuthorizationLocked(scope.Op)
				if err == nil {
					err = scope.CaptureIdentityLocked(auth)
				}
				if err != nil {
					e.Mu.Unlock()
					t.Fatal(err)
				}
				result, err := viewcmds.RefreshMaterializedAndUnlock(e, scope, auth, stmt, 0)
				if err != nil || result.Count != 0 || result.Rows != nil {
					t.Fatal(result, err)
				}
			}
			execute(a, first)
			afterA := e.Storage.Relations[d.Address()]
			descriptorA := e.Catalog.State.MustRelation(d.Address())
			firstCount := 1
			if noData {
				firstCount = 0
			}
			if descriptorA.Populated == noData || len(afterA.Versions) != firstCount || e.Visibility.CommitSeq() != before+1 || len(original.Versions) != 3 {
				t.Fatal("first refresh did not publish its exact immutable transition")
			}
			if err := a.Finish(nil); err != nil {
				t.Fatal(err)
			}
			enginetest.LockAwait(t, done, nil)
			joined = true
			if b.LockedDescriptor != descriptorA || b.LockedStorage != afterA {
				t.Fatal("queued refresh did not capture grant-time store")
			}
			execute(b, second)
			if err := b.Finish(nil); err != nil {
				t.Fatal(err)
			}
			final := e.Catalog.State.MustRelation(d.Address())
			if e.Visibility.CommitSeq() != before+2 || e.Storage.Relations[d.Address()] == afterA || len(e.Storage.Relations[d.Address()].Versions) != 1 || len(afterA.Versions) != firstCount || !final.Populated || final.Address() != d.Address() || final.View != d.View || final.RowType != d.RowType {
				t.Fatal("serialized refresh failed complete immutable replacement")
			}
			values := e.Storage.Relations[d.Address()].Versions[0].Values
			want := refreshUnitRows(t, d, 1)[0]
			if len(values) != len(want) || values[0] != want[0] {
				t.Fatal("queued refresh final typed row differs from defining SELECT1")
			}
			enginetest.LockEmpty(t, e)
		})
	}
}
