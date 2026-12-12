package core_test

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
)

func brinMaintenanceOwnerFixture(t *testing.T) (*core.Engine, *catalog.Relation, *storage.IndexRoot) {
	t.Helper()
	e := engine.New()
	enginetest.Run(t, e, "CREATE TABLE t(n INT)")
	enginetest.Run(t, e, "INSERT INTO t VALUES(1),(9),(4),(NULL),(7)")
	enginetest.Run(t, e, "CREATE INDEX bx ON t USING brin(n) WITH(pages_per_range=2)")
	ref := enginetest.CatalogRef(t, e, e.CatalogRead(), "bx")
	return e, e.CatalogRead().MustRelation(ref.Address), e.Storage.IndexRoots[ref.Address]
}
func brinMaintenanceHost(scope *core.StatementScope) functions.BrinMaintenanceRuntime {
	return core.HostOf(scope).FunctionHost().(functions.BrinMaintenanceRuntime)
}
func brinMaintenanceRequest(d *catalog.Relation, kind functions.BrinMaintenanceKind, block int64) functions.BrinMaintenanceRequest {
	return functions.BrinMaintenanceRequest{Kind: kind, OID: d.Address().ObjectID, Block: block}
}

func TestBrinMaintenancePublication(t *testing.T) {
	e, d, original := brinMaintenanceOwnerFixture(t)
	reader, _ := blockingUnitOwner(t, e)
	scope := pgrowlocksUnitScope(t, e, reader)
	host := brinMaintenanceHost(scope)
	if _, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0)); err != nil {
		t.Fatal(err)
	}
	unknown := e.Storage.IndexRoots[d.Address()]
	if unknown == original || unknown.Brin.Ranges[0].Summarized || !original.Brin.Ranges[0].Summarized {
		t.Fatal("missing immutable root installation")
	}
	count, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinSummarizeNew, 0))
	if err != nil || count != 1 || e.Storage.IndexRoots[d.Address()] == unknown || unknown.Brin.Ranges[0].Summarized {
		t.Fatal(count, err)
	}
	current := e.Storage.IndexRoots[d.Address()]
	count, err = host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinSummarizeNew, 0))
	if err != nil || count != 0 || current != e.Storage.IndexRoots[d.Address()] {
		t.Fatal("no-op replaced immutable root", count, err)
	}
}

func TestBrinMaintenanceLocks(t *testing.T) {
	for _, prior := range []lock.Mode{0, lock.AccessShare, lock.RowExclusive, lock.ShareUpdateExclusive, lock.AccessExclusive} {
		for _, outcome := range []string{"success", "cancel", "nested", "ordinary_during", "ordinary_during_cancel"} {
			ordinaryDuring := outcome == "ordinary_during" || outcome == "ordinary_during_cancel"
			canceled := outcome == "cancel" || outcome == "ordinary_during_cancel"
			t.Run(lockModeTestName(prior)+"/"+outcome, func(t *testing.T) {
				e, d, _ := brinMaintenanceOwnerFixture(t)
				reader, ticket := blockingUnitOwner(t, e)
				scope := pgrowlocksUnitScope(t, e, reader)
				host := brinMaintenanceHost(scope)
				if _, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0)); err != nil {
					t.Fatal(err)
				}
				heap := lock.Resource{ObjectRef: e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), d.SQLIndex.Parent)}
				idx := lock.Resource{ObjectRef: e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), d.Address())}
				if prior != 0 {
					for _, resource := range []lock.Resource{heap, idx} {
						wait, err := e.Locks.StartAcquire(context.Background(), ticket, resource, prior, lock.Policy{})
						if err != nil || wait != nil {
							t.Fatal(wait, err)
						}
					}
				}
				before := e.Locks.Checkpoint(ticket)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				active := &amcheckScopedRecipeContext{Context: ctx}
				_, peer := blockingUnitOwner(t, e)
				var waiter *lock.Request
				active.work = func() {
					if scope.Op.Restricted == nil || !e.Locks.HasRelationMode(ticket, heap, lock.ShareUpdateExclusive) || !e.Locks.HasRelationMode(ticket, idx, lock.ShareUpdateExclusive) {
						t.Fatal("not in admitted locked owner scan")
					}
					e.Mu.Lock()
					e.Mu.Unlock() // the real scan callback must be detached
					if prior == 0 && outcome == "success" {
						for _, resource := range []lock.Resource{heap, idx} {
							wait, err := e.Locks.StartAcquire(context.Background(), peer, resource, lock.RowExclusive, lock.Policy{})
							if err != nil || wait != nil {
								t.Fatal("SUE blocked compatible DML", wait, err)
							}
						}
						var err error
						waiter, err = e.Locks.StartAcquire(context.Background(), peer, heap, lock.ShareUpdateExclusive, lock.Policy{})
						if err != nil || waiter == nil {
							t.Fatal("SUE failed to block peer SUE", waiter, err)
						}
					}
					if outcome == "nested" {
						if _, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0)); err != nil {
							t.Fatal(err)
						}
						if !e.Locks.HasRelationMode(ticket, idx, lock.ShareUpdateExclusive) {
							t.Fatal("nested invocation removed outer contribution")
						}
					}
					if ordinaryDuring {
						err := func() (failure error) {
							restore := scope.ActivateSQLRoutine(nil, catalog.Read{})
							defer func() { failure = restore(failure) }()
							finish, err := scope.BeginRoutineCommand()
							if err != nil {
								return err
							}
							defer func() { failure = finish(failure) }()
							statement := enginetest.Statement(t, "LOCK TABLE public.t IN SHARE UPDATE EXCLUSIVE MODE")
							if err := scope.AcquireRelation(statement, true); err != nil {
								return err
							}
							result, err := core.EngineExecuteStatement(e, scope, statement, 0, nil)
							if result.Rows != nil {
								result.Rows.Close()
							}
							return err
						}()
						if err != nil {
							t.Fatal(err)
						}
					}
					if canceled {
						cancel()
					}
				}
				scope.Op.Ctx = active
				_, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinSummarizeRange, 0))
				if !active.entered {
					t.Fatal("real recipe not reached", err)
				}
				if canceled {
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				// Assert before Finish: abort/transaction cleanup cannot hide leaks.
				if !ordinaryDuring && !reflect.DeepEqual(before, e.Locks.Checkpoint(ticket)) {
					t.Fatal("scoped grants became ordinary")
				}
				for _, resource := range []lock.Resource{heap, idx} {
					want := prior == lock.ShareUpdateExclusive || ordinaryDuring && resource == heap
					if e.Locks.HasRelationMode(ticket, resource, lock.ShareUpdateExclusive) != want {
						t.Fatal("contribution release changed genuine ownership", resource, want)
					}
					if prior != 0 && !e.Locks.HasRelationMode(ticket, resource, prior) {
						t.Fatal("prior ordinary grant removed")
					}
				}
				if waiter != nil {
					select {
					case <-waiter.Done():
						if err := waiter.Err(); err != nil {
							t.Fatal(err)
						}
					default:
						t.Fatal("callable did not settle real peer before Finish")
					}
				}
			})
		}
	}
}

func lockModeTestName(mode lock.Mode) string {
	switch mode {
	case 0:
		return "none"
	case lock.AccessShare:
		return "access_share"
	case lock.RowExclusive:
		return "row_exclusive"
	case lock.ShareUpdateExclusive:
		return "share_update_exclusive"
	default:
		return "access_exclusive"
	}
}

func TestBrinMaintenanceCancellation(t *testing.T) {
	for _, atIndex := range []bool{false, true} {
		t.Run(map[bool]string{false: "parent", true: "index_after_parent"}[atIndex], func(t *testing.T) {
			e, d, original := brinMaintenanceOwnerFixture(t)
			reader, ticket := blockingUnitOwner(t, e)
			scope := pgrowlocksUnitScope(t, e, reader)
			_, blocker := blockingUnitOwner(t, e)
			heap := lock.Resource{ObjectRef: e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), d.SQLIndex.Parent)}
			idx := lock.Resource{ObjectRef: e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), d.Address())}
			resource := heap
			if atIndex {
				resource = idx
			}
			if wait, err := e.Locks.StartAcquire(context.Background(), blocker, resource, lock.ShareUpdateExclusive, lock.Policy{}); err != nil || wait != nil {
				t.Fatal(wait, err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scope.Op.Ctx = ctx
			finished := make(chan error, 1)
			go func() {
				_, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0))
				finished <- err
			}()
			deadline := time.After(5 * time.Second)
			for {
				state := e.Locks.Inspect(ticket).Resources[resource]
				queued := false
				if state != nil {
					for _, wait := range state.Pending {
						queued = queued || wait.Ticket == ticket && !wait.Terminal
					}
				}
				if queued {
					break
				}
				select {
				case err := <-finished:
					t.Fatal("host returned before real wait", err)
				case <-deadline:
					t.Fatal("missing queue")
				default:
					runtime.Gosched()
				}
			}
			if atIndex && !e.Locks.HasRelationMode(ticket, heap, lock.ShareUpdateExclusive) {
				t.Fatal("parent not acquired first")
			}
			cancel()
			select {
			case err := <-finished:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-deadline:
				t.Fatal("canceled host stuck")
			}
			if e.Storage.IndexRoots[d.Address()] != original || e.Locks.HasRelationMode(ticket, heap, lock.ShareUpdateExclusive) || e.Locks.HasRelationMode(ticket, idx, lock.ShareUpdateExclusive) {
				t.Fatal("canceled invocation installed or leaked")
			}
			e.Locks.End(blocker)
			_, peer := blockingUnitOwner(t, e)
			for _, resource := range []lock.Resource{heap, idx} {
				if wait, err := e.Locks.StartAcquire(context.Background(), peer, resource, lock.ShareUpdateExclusive, lock.Policy{}); err != nil || wait != nil {
					t.Fatal("leaked callable lock", wait, err)
				}
			}
		})
	}
}

func TestBrinMaintenanceDerivedRoutine(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE TABLE t(n INT)")
	enginetest.Run(t, e, "INSERT INTO t VALUES (1),(9),(4),(NULL),(7)")
	enginetest.Run(t, e, "CREATE FUNCTION brin_double(v INT) RETURNS INT LANGUAGE SQL IMMUTABLE AS $$ SELECT v * 2 $$")
	enginetest.Run(t, e, "CREATE INDEX bx_fn ON t USING brin((brin_double(n))) WITH (pages_per_range=2)")
	ref := enginetest.CatalogRef(t, e, e.CatalogRead(), "bx_fn")
	d := e.CatalogRead().MustRelation(ref.Address)
	reader, _ := blockingUnitOwner(t, e)
	scope := pgrowlocksUnitScope(t, e, reader)
	host := brinMaintenanceHost(scope)
	if _, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0)); err != nil {
		t.Fatal(err)
	}
	unknown := e.Storage.IndexRoots[ref.Address]
	if unknown == nil || unknown.Brin == nil || unknown.Brin.Ranges[0].Summarized {
		t.Fatal("derived routine BRIN range was not desummarized")
	}
	count, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinSummarizeRange, 0))
	if err != nil || count != 1 {
		t.Fatal("derived routine BRIN summarize failed", count, err)
	}
	resummarized := e.Storage.IndexRoots[ref.Address]
	if resummarized == nil || resummarized.Brin == nil || !resummarized.Brin.Ranges[0].Summarized {
		t.Fatal("derived routine BRIN range was not resummarized")
	}
	key := resummarized.Brin.Ranges[0].Keys[0]
	minVal, err := key.Min.Integer()
	if err != nil {
		t.Fatal(err)
	}
	maxVal, err := key.Max.Integer()
	if err != nil {
		t.Fatal(err)
	}
	if !key.HasNonNull || minVal != 2 || maxVal != 18 {
		t.Fatalf("derived routine BRIN bounds = [%d, %d] (hasNonNull=%v), want [2, 18]", minVal, maxVal, key.HasNonNull)
	}
}
