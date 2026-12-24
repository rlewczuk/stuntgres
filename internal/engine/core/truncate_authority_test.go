package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// Publish through the real host stage authority: these graph changes are the
// existing control-plane seam, not a pretend explicit-transaction SQL provider.
func truncateUnitPublish(t *testing.T, e *core.Engine, stage *core.CatalogStage) {
	t.Helper()
	prepared, err := e.ValidateCatalogStage(context.Background(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = enginetest.PublishCatalog(e, prepared, core.PublishToken{Epoch: stage.Base.Epoch()}); err != nil {
		t.Fatal(err)
	}
}
func truncateUnitReplace(t *testing.T, e *core.Engine, ref ids.ObjectRef, change func(*catalog.Relation)) {
	t.Helper()
	base := e.CatalogRead()
	original := base.MustRelation(ref.Address)
	next := *original
	next.ObjectRevision++
	change(&next)
	stage := e.BeginCatalogStage(base)
	if err := stage.Replace(&next); err != nil {
		t.Fatal(err)
	}
	truncateUnitPublish(t, e, stage)
}
func truncateUnitFK(t *testing.T, e *core.Engine, parent, child ids.ObjectRef) {
	t.Helper()
	base := e.CatalogRead()
	stage := e.BeginCatalogStage(base)
	next := *base.MustRelation(child.Address)
	next.ObjectRevision++
	raw := parser.ForeignKeyConstraint{Columns: []parser.Identifier{{Text: "id"}}, Referenced: []parser.Identifier{{Text: "id"}}, Target: parser.ObjectName{Parts: []parser.Identifier{{Text: "p"}}}}
	e.Mu.Lock()
	err := table.StageForeignKey(tablecmds.TableHost{DDLHost: core.DDLHost{E: e, CatalogStage: stage}}, catalogAuthorization(e, base), &next, raw, parent.Address, ids.ObjectAddress{})
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	truncateUnitPublish(t, e, stage)
}
func truncateUnitAsync(t *testing.T, e *core.Engine, s *session.Session, stmt *parser.Truncate) (<-chan error, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		op, err := s.Acquire(ctx)
		if err == nil {
			_, err = e.Execute(op, stmt, 0, nil)
			op.Done()
		}
		done <- err
	}()
	// A separate completion signal lets cleanup join even if the result was
	// already consumed. Cancellation unwinds a held prefix before session cleanup.
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("truncate worker did not terminate")
		}
	})
	return done, cancel
}
func truncateUnitJoin(t *testing.T, done <-chan error, wantCode string) {
	t.Helper()
	select {
	case err := <-done:
		if wantCode == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else {
			var state *sqlstate.Error
			if !errors.As(err, &state) || state.Code != wantCode {
				t.Fatalf("error %v, want SQLSTATE %s", err, wantCode)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("truncate worker did not terminate")
	}
}

func TestTruncateClosure(t *testing.T) {
	e, s, p, _ := truncateUnitFixture(t)
	for _, q := range []string{"CREATE TABLE c(id INT PRIMARY KEY REFERENCES p)", "CREATE TABLE g(id INT REFERENCES c)", "CREATE TABLE u(id INT PRIMARY KEY)", "CREATE TABLE outgoing(id INT REFERENCES u)"} {
		enginetest.SessionSQL(t, s, q)
	}
	// c needs a real referenced key for the second edge; retain the ordinary
	// target-independent table as proof that closure walks incoming edges only.
	selected := map[ids.ObjectAddress]int{p.Address: 1}
	edges := dml.TruncateReferencers(e.CatalogRead(), selected)
	if len(edges) != 1 || edges[0].Relation.Name() != "c" || edges[0].Parent.Name() != "p" {
		t.Fatal("not relation-level incoming closure", edges)
	}
	c := roleTableRef(t, e, "c")
	selected[c.Address] = 2
	edges = dml.TruncateReferencers(e.CatalogRead(), selected)
	if len(edges) != 1 || edges[0].Relation.Name() != "g" {
		t.Fatal("not next FK wave", edges)
	}
	selected[roleTableRef(t, e, "g").Address] = 3
	if len(dml.TruncateReferencers(e.CatalogRead(), selected)) != 0 {
		t.Fatal("closure includes unrelated/outgoing relations")
	}
}
func TestTruncateGraph(t *testing.T) {
	for _, kind := range []string{"foreign-key", "inheritance"} {
		for _, retained := range []bool{false, true} {
			t.Run(kind+"/"+map[bool]string{false: "original", true: "retained"}[retained], func(t *testing.T) {
				e, s, p, _ := truncateUnitFixture(t)
				var inheritance *catalog.TableInheritance
				if kind == "inheritance" {
					enginetest.SessionSQL(t, s, "CREATE TABLE c(extra INT) INHERITS(p)")
					c := roleTableRef(t, e, "c")
					inheritance = e.Catalog.State.MustRelation(c.Address).Inheritance
					truncateUnitReplace(t, e, c, func(d *catalog.Relation) { d.Inheritance = nil })
				} else {
					enginetest.SessionSQL(t, s, "CREATE TABLE c(id INT)")
				}
				child := roleTableRef(t, e, "c")
				var tx ids.TxRef
				if retained {
					tx = enginetest.TransactionBegin(t, s)
					truncateReplayRetain(t, e, s, false, "p")
				}
				scope := truncateUnitStage(t, e, s, "p")
				old := e.Storage.Relations[p.Address]
				if kind == "foreign-key" {
					truncateUnitFK(t, e, p, child)
				} else {
					truncateUnitReplace(t, e, child, func(d *catalog.Relation) { d.Inheritance = inheritance })
				}
				if err := scope.Finish(nil); err != (catalog.Conflict{}) {
					t.Fatalf("late host graph: %v", err)
				}
				scope.Op.Done()
				if e.Storage.Relations[p.Address] != old || old.TruncateLineage != nil || len(old.Versions) != 2 {
					t.Fatal("late graph veto changed rows")
				}
				if retained {
					enginetest.TransactionEnd(t, s, tx, false)
				}
			})
		}
	}
}
func TestTruncateGraphTemporarySessions(t *testing.T) {
	for _, retained := range []bool{false, true} {
		t.Run(map[bool]string{false: "original", true: "retained"}[retained], func(t *testing.T) {
			truncateGraphTemporarySessions(t, retained)
		})
	}
}

func truncateGraphTemporarySessions(t *testing.T, retained bool) {
	t.Helper()
	e, owner, parent, _ := truncateUnitFixture(t)
	peer := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, owner, "CREATE TEMP TABLE own_child() INHERITS(p)")
	enginetest.SessionSQL(t, owner, "INSERT INTO own_child VALUES(2)")
	enginetest.SessionSQL(t, owner, "CREATE TABLE persistent_child() INHERITS(p)")
	enginetest.SessionSQL(t, owner, "INSERT INTO persistent_child VALUES(4)")
	enginetest.SessionSQL(t, peer, "CREATE TEMP TABLE peer_child() INHERITS(p)")
	enginetest.SessionSQL(t, peer, "INSERT INTO peer_child VALUES(3)")
	view := e.CatalogRead()
	ownAddress := view.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: owner.TemporaryNamespace, Name: "own_child"})
	peerAddress := view.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: peer.TemporaryNamespace, Name: "peer_child"})
	persistent := roleTableRef(t, e, "persistent_child")
	if ownAddress == (ids.ObjectAddress{}) || peerAddress == (ids.ObjectAddress{}) || ownAddress == peerAddress {
		t.Fatal("fixture did not create distinct session-owned temporary descendants")
	}
	peerRef := e.Catalog.Domain.Ref(view.Epoch(), peerAddress)
	oldPeer := e.Storage.Relations[peerAddress]
	oldVersions, oldEnds, oldGeneration := oldPeer.Versions, oldPeer.Ends, oldPeer.Generation
	var tx ids.TxRef
	if retained {
		tx = enginetest.TransactionBegin(t, owner)
		truncateReplayRetain(t, e, owner, false, "p")
	}
	scope := truncateUnitStage(t, e, owner, "p")
	_, stagedPeer := scope.StatementCatalog().Storage[peerAddress]
	excluded := core.ScopeTruncateOrZero(scope).Selected[peerAddress] == 0 && !stagedPeer && len(core.ScopeTruncateOrZero(scope).Relations) == 3
	lockState := e.Locks.Inspect(scope.LockTicket)
	_, journaledPeer := lockState.Journals[scope.LockTicket][lock.Resource{ObjectRef: peerRef}]
	excluded = excluded && !journaledPeer && lockState.Resources[lock.Resource{ObjectRef: peerRef}] == nil
	admitted := true
	for _, address := range []ids.ObjectAddress{parent.Address, ownAddress, persistent.Address} {
		ref := e.Catalog.Domain.Ref(view.Epoch(), address)
		entry := lockState.Resources[lock.Resource{ObjectRef: ref}]
		if entry == nil {
			admitted = false
			continue
		}
		grant, held := entry.Holders[scope.LockTicket]
		admitted = admitted && held && grant.Mode == lock.AccessExclusive && core.ScopeTruncateOrZero(scope).Selected[address] != 0
	}
	if !excluded || !admitted {
		t.Fatalf("temporary descendant admission: foreign excluded=%v, own/persistent AX admitted=%v", excluded, admitted)
	}
	// A real host rename changes the excluded descriptor after acquisition.
	// Final hierarchy reconciliation must apply the same TEMP-token exclusion.
	truncateUnitReplace(t, e, peerRef, func(d *catalog.Relation) { d.ObjectName = "renamed_peer_child" })
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	scope.Op.Done()
	if retained {
		enginetest.TransactionEnd(t, owner, tx, true)
	}
	if e.Storage.Relations[peerAddress] != oldPeer || !storage.SameVersionRoot(oldPeer.Versions, oldVersions) || oldPeer.Ends != oldEnds || oldPeer.Generation != oldGeneration || oldPeer.TruncateLineage != nil {
		t.Fatal("foreign-session temporary storage was replaced or stamped")
	}
	enginetest.TransactionRows(t, peer, "SELECT id FROM renamed_peer_child", 3)
	enginetest.TransactionRows(t, owner, "SELECT id FROM own_child")
	enginetest.TransactionRows(t, owner, "SELECT id FROM persistent_child")
	enginetest.TransactionRows(t, owner, "SELECT id FROM p")
}
func TestTruncateLocks(t *testing.T) {
	e, holder, p, q := truncateUnitFixture(t)
	waiter := enginetest.StartSession(t, e, nil)
	tx := enginetest.TransactionBegin(t, holder)
	enginetest.SessionSQL(t, holder, "LOCK q IN ACCESS SHARE MODE")
	done, cancel := truncateUnitAsync(t, e, waiter, truncateUnitAST("p", "q"))
	enginetest.LockPending(t, e, 1)
	lockState := e.Locks.Inspect()
	prefix := lockState.Resources[lock.Resource{ObjectRef: p}]
	blocked := lockState.Resources[lock.Resource{ObjectRef: q}]
	valid := prefix != nil && len(prefix.Holders) == 1 && blocked != nil && len(blocked.Pending) == 1
	if valid {
		request := blocked.Pending[0]
		ticket := request.Ticket
		_, prefixJournal := lockState.Journals[ticket][lock.Resource{ObjectRef: p}]
		_, pendingJournal := lockState.Journals[ticket][lock.Resource{ObjectRef: q}]
		grant, held := prefix.Holders[ticket]
		valid = held && grant.Mode == lock.AccessExclusive && request.Mode == lock.AccessExclusive && request.Resource == (lock.Resource{ObjectRef: q}) && request.Provenance.Session() == waiter.SessionToken && lockState.Owners[request.Provenance] == ticket && prefixJournal && pendingJournal
	}
	if !valid {
		t.Fatal("missing real AX prefix/second-target pending request")
	}
	cancel()
	enginetest.LockAwait(t, done, context.Canceled)
	lockState = e.Locks.Inspect()
	prefix = lockState.Resources[lock.Resource{ObjectRef: p}]
	blocked = lockState.Resources[lock.Resource{ObjectRef: q}]
	clean := prefix == nil && blocked != nil && len(blocked.Pending) == 0
	if !clean || len(e.Storage.Relations[p.Address].Versions) != 2 || len(e.Storage.Relations[q.Address].Versions) != 1 {
		t.Fatal("cancellation retained prefix or changed roots")
	}
	enginetest.TransactionEnd(t, holder, tx, false)
	enginetest.LockEmpty(t, e)
}
func TestTruncateAdmission(t *testing.T) {
	for _, kind := range []string{"name", "nontruncate-storage", "control-epoch"} {
		t.Run(kind, func(t *testing.T) {
			e, holder, p, _ := truncateUnitFixture(t)
			waiter := enginetest.StartSession(t, e, nil)
			tx := enginetest.TransactionBegin(t, holder)
			enginetest.SessionSQL(t, holder, "LOCK p IN ACCESS SHARE MODE")
			old := e.Storage.Relations[p.Address]
			versions, ends := old.Versions, old.Ends
			done, _ := truncateUnitAsync(t, e, waiter, truncateUnitAST("p"))
			enginetest.LockPending(t, e, 1)
			switch kind {
			case "name":
				truncateUnitReplace(t, e, p, func(d *catalog.Relation) { d.ObjectName = "renamed" })
			case "nontruncate-storage":
				base := e.CatalogRead()
				stage := e.BeginCatalogStage(base)
				next := *base.MustRelation(p.Address)
				next.ObjectRevision++
				replacement := &storage.Relation{Versions: old.Versions, Ends: old.Ends, Generation: old.Generation + 1}
				if err := stage.AlterRelation(context.Background(), p, &next, old, replacement, len(old.Versions), old.Generation, old.Ends); err != nil {
					t.Fatal(err)
				}
				truncateUnitPublish(t, e, stage)
			case "control-epoch":
				if err := engine.Restore(context.Background(), e, strings.NewReader("CREATE TABLE p(id INT PRIMARY KEY); INSERT INTO p VALUES(9);")); err != nil {
					t.Fatal(err)
				}
			}
			if kind != "control-epoch" {
				enginetest.TransactionEnd(t, holder, tx, false)
			}
			enginetest.LockAwait(t, done, ids.ErrCatalogReplaced)
			if kind == "control-epoch" {
				enginetest.TransactionEnd(t, holder, tx, false)
				enginetest.TransactionRows(t, waiter, "SELECT id FROM p", 9)
			}
			if old.TruncateLineage != nil || !storage.SameVersionRoot(old.Versions, versions) || old.Ends != ends {
				t.Fatal("rejected waiter stamped/mutated retired source")
			}
			enginetest.LockEmpty(t, e)
		})
	}
	for _, only := range []bool{false, true} {
		t.Run(map[bool]string{false: "late-inheritance", true: "late-inheritance-only"}[only], func(t *testing.T) {
			e, holder, p, _ := truncateUnitFixture(t)
			enginetest.SessionSQL(t, holder, "CREATE TABLE c(extra INT) INHERITS(p)")
			enginetest.SessionSQL(t, holder, "INSERT INTO c(id,extra) VALUES(1,9)")
			child := roleTableRef(t, e, "c")
			inheritance := e.Catalog.State.MustRelation(child.Address).Inheritance
			truncateUnitReplace(t, e, child, func(d *catalog.Relation) { d.Inheritance = nil })
			waiter := enginetest.StartSession(t, e, nil)
			tx := enginetest.TransactionBegin(t, holder)
			enginetest.SessionSQL(t, holder, "LOCK p IN ACCESS SHARE MODE")
			stmt := truncateUnitAST("p")
			stmt.Targets[0].Only = only
			done, _ := truncateUnitAsync(t, e, waiter, stmt)
			enginetest.LockPending(t, e, 1)
			truncateUnitReplace(t, e, child, func(d *catalog.Relation) { d.Inheritance = inheritance })
			enginetest.TransactionEnd(t, holder, tx, false)
			truncateUnitJoin(t, done, "")
			want := 0
			if only {
				want = 1
			}
			if len(e.Storage.Relations[p.Address].Versions) != 0 || len(e.Storage.Relations[child.Address].Versions) != want {
				t.Fatal("grant-time hierarchy/ONLY selection wrong")
			}
			enginetest.LockEmpty(t, e)
		})
	}
	t.Run("queued-same-lineage", func(t *testing.T) {
		e, holder, p, _ := truncateUnitFixture(t)
		waiter := enginetest.StartSession(t, e, nil)
		original := e.Storage.Relations[p.Address]
		frontier := e.Visibility.CommitSeq()
		tx := enginetest.TransactionBegin(t, holder)
		truncateUnitExecute(t, e, holder, truncateUnitAST("p"))
		done, _ := truncateUnitAsync(t, e, waiter, truncateUnitAST("p"))
		enginetest.LockPending(t, e, 1)
		enginetest.TransactionEnd(t, holder, tx, true)
		truncateUnitJoin(t, done, "")
		if e.Storage.Relations[p.Address].Generation != original.Generation+2 || !original.SameTruncateLineage(e.Storage.Relations[p.Address]) || e.Visibility.CommitSeq() != frontier+2 {
			t.Fatal("queued truncate was retargeted or rejected legal lineage")
		}
		enginetest.LockEmpty(t, e)
	})
	t.Run("late-FK-at-grant", func(t *testing.T) {
		e, holder, p, _ := truncateUnitFixture(t)
		enginetest.SessionSQL(t, holder, "CREATE TABLE c(id INT)")
		enginetest.SessionSQL(t, holder, "INSERT INTO c VALUES(1)")
		child := roleTableRef(t, e, "c")
		waiter := enginetest.StartSession(t, e, nil)
		tx := enginetest.TransactionBegin(t, holder)
		enginetest.SessionSQL(t, holder, "LOCK p IN ACCESS SHARE MODE")
		stmt := truncateUnitAST("p")
		stmt.Mode = parser.DropCascade
		done, _ := truncateUnitAsync(t, e, waiter, stmt)
		enginetest.LockPending(t, e, 1)
		truncateUnitFK(t, e, p, child)
		enginetest.TransactionEnd(t, holder, tx, false)
		truncateUnitJoin(t, done, "")
		if len(e.Storage.Relations[p.Address].Versions) != 0 || len(e.Storage.Relations[child.Address].Versions) != 0 {
			t.Fatal("grant-time incoming graph was not captured")
		}
		enginetest.LockEmpty(t, e)
	})
}
func TestTruncateAuthority(t *testing.T) {
	e, holder, p, _ := truncateUnitFixture(t)
	enginetest.SessionSQL(t, holder, "CREATE USER reader")
	reader, _ := e.Roles().Lookup("reader")
	acl := authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{{Grantor: e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("postgres"), Grantee: authorization.ACLGrantee{Role: reader.Ref}, Privileges: authorization.TruncatePrivilege}}}
	if err := enginetest.SetObjectACL(e, context.Background(), p, acl); err != nil {
		t.Fatal(err)
	}
	waiter := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, waiter, "SET SESSION AUTHORIZATION reader")
	tx := enginetest.TransactionBegin(t, holder)
	enginetest.SessionSQL(t, holder, "LOCK p IN ACCESS SHARE MODE")
	original := e.Storage.Relations[p.Address]
	done, _ := truncateUnitAsync(t, e, waiter, truncateUnitAST("p"))
	enginetest.LockPending(t, e, 1)
	if err := enginetest.SetObjectACL(e, context.Background(), p, authorization.ACLValue{Explicit: true}); err != nil {
		t.Fatal(err)
	}
	enginetest.TransactionEnd(t, holder, tx, false)
	truncateUnitJoin(t, done, "42501")
	if e.Storage.Relations[p.Address] != original || original.TruncateLineage != nil {
		t.Fatal("revoked queued statement changed incarnation")
	}
	enginetest.LockEmpty(t, e)
}
func TestTruncateFinalVeto(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "implicit", true: "explicit"}[explicit], func(t *testing.T) {
			e, s, p, q := truncateUnitFixture(t)
			var tx ids.TxRef
			if explicit {
				tx = enginetest.TransactionBegin(t, s)
				enginetest.SessionSQL(t, s, "INSERT INTO p VALUES(3)")
				enginetest.SessionSQL(t, s, "SAVEPOINT recover")
			}
			priorWrites := s.Transactions.Writes[p.Address]
			if explicit {
				truncateReplayRetain(t, e, s, false, "p", "q")
			}
			oldP, oldQ := e.Storage.Relations[p.Address], e.Storage.Relations[q.Address]
			ctx, cancel := context.WithCancel(context.Background())
			scope, op := truncateUnitScope(t, e, s, ctx)
			if _, err := scope.Execute(truncateUnitAST("p", "q"), 0, nil); err != nil {
				t.Fatal(err)
			}
			cancel()
			if err := scope.Finish(nil); !errors.Is(err, context.Canceled) {
				t.Fatal("final cancellation not vetoed", err)
			}
			op.Done()
			if e.Storage.Relations[p.Address] != oldP || e.Storage.Relations[q.Address] != oldQ || oldP.TruncateLineage != nil || oldQ.TruncateLineage != nil {
				t.Fatal("final cancellation partially published roots")
			}
			if explicit {
				enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
				if !storage.SameVersionRoot(s.Transactions.Writes[p.Address], priorWrites) || s.Transactions.Journal() != nil && len(s.Transactions.Journal().Storage) != 0 {
					t.Fatal("failed statement/savepoint lost prior private root")
				}
				enginetest.TransactionEnd(t, s, tx, false)
			}
		})
	}
}

// Retain several actual graph fences and exercise complete successful current
// preflights before changing any final authority in the negative matrix.
func truncateReplayRetain(t *testing.T, e *core.Engine, s *session.Session, restart bool, names ...string) {
	t.Helper()
	stmt := truncateUnitAST(names...)
	stmt.RestartIdentity = restart
	for range 4 {
		truncateUnitExecute(t, e, s, stmt)
		e.Mu.Lock()
		err := e.CatalogPreflightLocked(s.Transactions.Journal())
		e.Mu.Unlock()
		if err != nil {
			t.Fatal("prior complete retained preflight", err)
		}
	}
}
