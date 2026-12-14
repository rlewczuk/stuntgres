package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
)

func TestControlTransactionsEndMatrix(t *testing.T) {
	coreParallel(t)
	for _, replacement := range []string{"reset", "restore"} {
		for _, writer := range []bool{false, true} {
			for _, state := range []string{"active", "stale_failure", "sql_failure"} {
				for _, end := range []string{"COMMIT", "END AND NO CHAIN", "COMMIT AND CHAIN", "ROLLBACK", "ABORT AND CHAIN"} {
					t.Run(replacement+"/"+map[bool]string{false: "reader", true: "writer"}[writer]+"/"+state+"/"+end, func(t *testing.T) {
						e := engine.New()
						a, b := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
						token := a.SessionToken
						enginetest.SessionSQL(t, b, "CREATE TABLE t(v INT NOT NULL)")
						enginetest.SessionSQL(t, b, "INSERT INTO t VALUES(77)")
						controlsRequire(t, a, "BEGIN")
						if writer {
							enginetest.SessionSQL(t, a, "INSERT INTO t VALUES(1)")
						}
						old := a.Transactions.Ref
						if state == "sql_failure" {
							controlsAbort(t, a)
						}
						var err error
						if replacement == "reset" {
							err = engine.Reset(context.Background(), e)
						} else {
							err = engine.Restore(context.Background(), e, strings.NewReader("CREATE TABLE t(v INT NOT NULL); INSERT INTO t VALUES(99);"))
						}
						if err != nil {
							t.Fatal(err)
						}
						frontier := e.Visibility.CommitSeq()
						if state == "stale_failure" {
							for range 2 {
								op := enginetest.TransactionOperation(t, a)
								_, err = e.Execute(op, enginetest.Statement(t, "SELECT v FROM t"), 0, nil)
								op.Done()
								if !errors.Is(err, ids.ErrCatalogReplaced) {
									t.Fatal(err)
								}
							}
						}
						err = controlsExecute(t, a, end)
						commit := strings.HasPrefix(end, "COMMIT") || strings.HasPrefix(end, "END")
						if commit {
							if !errors.Is(err, ids.ErrCatalogReplaced) {
								t.Fatal("stale commit", err)
							}
						} else if err != nil {
							t.Fatal(err)
						}
						chain := !commit && strings.HasSuffix(end, "AND CHAIN")
						if a.SessionToken != token || a.Transactions.Writes != nil || e.Visibility.CommitSeq() != frontier {
							t.Fatal("replacement/end mutated identity/private writes/frontier")
						}
						if chain {
							if a.TransactionState() != session.TxActive || a.Transactions.Ref.Epoch() != e.CatalogRead().Epoch() || a.Transactions.Ref.ID() <= old.ID() {
								t.Fatal("rollback chain not current")
							}
							controlsRequire(t, a, "ROLLBACK")
						} else if a.TransactionState() != session.TxIdle || a.Transactions.Ref != (ids.TxRef{}) || a.Transactions.Ticket != nil {
							t.Fatal("end retained owner/installed commit chain")
						}
						enginetest.LockEmpty(t, e)
						if replacement == "restore" {
							enginetest.TransactionRows(t, b, "SELECT v FROM t", 99)
						}
					})
				}
			}
		}
	}
}

// This context is used only at the real prepared-generation install seam.
// Cancellation either precedes its final observation or follows a successful
// observation, without depending on how many checks preparation performs.
type controlReplacementContext struct {
	context.Context
	cancel   context.CancelFunc
	late     bool
	observed bool
}

func (c *controlReplacementContext) Err() error {
	c.observed = true
	if c.late {
		err := c.Context.Err()
		c.cancel()
		return err
	}
	c.cancel()
	return c.Context.Err()
}

func TestControlTransactionsReplacementCancellationBoundary(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(map[bool]string{false: "before_install", true: "after_install"}[late], func(t *testing.T) {
			source, target := engine.New(), engine.New()
			enginetest.Run(t, source, "CREATE TABLE t(v INT NOT NULL)")
			enginetest.Run(t, source, "INSERT INTO t VALUES(99)")
			enginetest.Run(t, source, "CREATE SUBSCRIPTION boundary_import CONNECTION 'password=import_secret' PUBLICATION remote_import WITH (connect=false,slot_name=NONE,binary=true,two_phase=true)")
			enginetest.Run(t, target, "CREATE SUBSCRIPTION boundary_retained CONNECTION 'password=retained_secret' PUBLICATION remote_retained WITH (connect=false,slot_name=NONE)")
			a, b := enginetest.StartSession(t, target, nil), enginetest.StartSession(t, target, nil)
			enginetest.SessionSQL(t, b, "CREATE TABLE t(v INT NOT NULL)")
			enginetest.SessionSQL(t, b, "INSERT INTO t VALUES(77)")
			retained := enginetest.TransactionRows(t, b, "SELECT v FROM t", 77)
			defer retained.Close()
			before := target.CatalogRead()
			ref := enginetest.CatalogRef(t, target, before, "t")
			owner, stored, frontier := target.Catalog.Domain, target.Storage.Relations[ref.Address], target.Visibility.CommitSeq()
			beforeOID := target.Catalog.NextOID()
			var reservedNext ids.OID
			stage := target.BeginCatalogStage(before)
			controlsRequire(t, a, "BEGIN")
			enginetest.SessionSQL(t, a, "INSERT INTO t VALUES(1)")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			boundary := &controlReplacementContext{Context: ctx, cancel: cancel, late: late}
			// Full ReplaceCatalog behavior is covered by the catalog replacement
			// tests. Prepare a genuine foreign generation here so cancellation
			// targets installation, not admission or the live-row scan.
			replacement := source.CatalogRead()
			sourceRoles, targetRoles := source.Roles(), target.Roles()
			preparedStorage := make(map[ids.ObjectAddress]*storage.Relation)
			source.Mu.Lock()
			for address, relation := range source.Storage.Relations {
				preparedStorage[address] = &storage.Relation{Versions: append([]storage.RowVersion(nil), relation.Versions...)}
			}
			preparedSequences, sequenceErr := sequence.CopyGenerators(replacement, source.Storage.Sequences)
			indexes, indexErr := core.EngineCaptureIndexSnapshot(source, context.Background(), replacement, source.Storage.Relations, source.Storage.IndexRoots, source.Visibility.CommitSeq())
			source.Mu.Unlock()
			if sequenceErr != nil {
				t.Fatal(sequenceErr)
			}
			if indexErr != nil {
				t.Fatal(indexErr)
			}
			err := func() error {
				target.ReplacementMu.Lock()
				defer target.ReplacementMu.Unlock()
				target.Mu.Lock()
				defer target.Mu.Unlock()
				oids := target.Catalog.OIDReservationLocked()
				if _, err := target.Catalog.AllocateOIDFromLocked(&oids.Next, 0); err != nil {
					return err
				}
				reservedNext = oids.Next
				next, _, err := core.EngineRemapPreparedCatalog(target, replacement.WithState(catalog.CloneState(replacement.State())), sourceRoles, targetRoles, nil)
				if err != nil {
					return err
				}
				nextRevision := target.Catalog.NextRevision()
				for _, descriptor := range next.Descriptors() {
					if err := access.ValidateACL(target.RoleStore.PublishedRead(&target.Catalog.Owner, target.Catalog.Read(next)), descriptor); err != nil {
						return err
					}
					nextRevision, _ = catalog.AdvanceRevisionFrontier(nextRevision, descriptor)
				}
				prepared, err := core.EnginePrepareForeignIndexStorage(target, ctx, next, preparedStorage, indexes)
				if err != nil {
					return err
				}
				return core.EngineInstallForeignCatalogLocked(target, boundary, next, preparedStorage, preparedSequences, nextRevision, prepared, oids)
			}()
			if err == nil {
				target.Locks.Fence(target.Catalog.Domain, target.CatalogRead().Epoch())
			}
			if ctx.Err() != context.Canceled || !boundary.observed || target.Catalog.Domain != owner {
				t.Fatal("boundary not exercised", boundary.observed, err)
			}
			expectedOID := beforeOID
			if late {
				expectedOID = reservedNext
			}
			if target.Catalog.NextOID() != expectedOID {
				t.Fatal("canceled installation changed OID issuance boundary", target.Catalog.NextOID(), expectedOID)
			}
			if late {
				if err != nil || target.CatalogRead().Epoch() != before.Epoch()+1 || target.Visibility.CommitSeq() != frontier+1 {
					t.Fatal("late cancellation retracted install", err)
				}
				imports := 0
				for _, sub := range target.CatalogRead().Subscriptions() {
					imports++
					if sub.Name() != "boundary_import" || sub.Connection != "password=import_secret" || !sub.Binary || sub.TwoPhase != 'p' || sub.Database != target.Catalog.DatabaseAddress() {
						t.Fatal("successful install lost imported subscription", sub)
					}
				}
				if imports != 1 {
					t.Fatal("successful install subscription count", imports)
				}
				enginetest.TransactionRows(t, b, "SELECT v FROM t", 99)
				if !errors.Is(enginetest.ValidateObjectRef(target, target.CatalogRead(), ref), ids.ErrCatalogReplaced) {
					t.Fatal("old ref eligible")
				}
				prepared, err := target.ValidateCatalogStage(context.Background(), stage)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = enginetest.PublishCatalog(target, prepared, core.PublishToken{Epoch: before.Epoch()}); !errors.Is(err, ids.ErrCatalogReplaced) {
					t.Fatal("old stage publishable", err)
				}
				op := enginetest.TransactionOperation(t, a)
				_, err = target.Execute(op, enginetest.Statement(t, "SELECT v FROM t"), 0, nil)
				op.Done()
				if !errors.Is(err, ids.ErrCatalogReplaced) {
					t.Fatal(err)
				}
				if err = controlsExecute(t, a, "COMMIT"); !errors.Is(err, ids.ErrCatalogReplaced) {
					t.Fatal(err)
				}
			} else {
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if target.CatalogRead().State() != before.State() || target.Storage.Relations[ref.Address] != stored || target.Visibility.CommitSeq() != frontier {
					t.Fatal("failed replacement changed state/storage/frontier")
				}
				retainedSubscriptions := 0
				for _, sub := range target.CatalogRead().Subscriptions() {
					retainedSubscriptions++
					if sub.Name() != "boundary_retained" || sub.Connection != "password=retained_secret" || sub.Binary || sub.TwoPhase != 'd' {
						t.Fatal("canceled final install changed subscription", sub)
					}
				}
				if retainedSubscriptions != 1 {
					t.Fatal("canceled install subscription count", retainedSubscriptions)
				}
				if err = enginetest.ValidateObjectRef(target, before, ref); err != nil {
					t.Fatal(err)
				}
				prepared, err := target.ValidateCatalogStage(context.Background(), stage)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = enginetest.PublishCatalog(target, prepared, core.PublishToken{Epoch: before.Epoch()}); err != nil {
					t.Fatal("eligible stage fenced", err)
				}
				controlsRequire(t, a, "COMMIT")
				enginetest.TransactionRows(t, b, "SELECT v FROM t ORDER BY v", 1, 77)
			}
			if retained.Count != 1 || retained.Source.View.Data().Catalog.State() != before.State() || enginetest.Export(stored.Versions[0].Values[0]) != int64(77) {
				t.Fatal("retained generation changed")
			}
		})
	}
}
