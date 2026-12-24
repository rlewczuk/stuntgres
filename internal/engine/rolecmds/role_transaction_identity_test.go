package rolecmds_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/rolecmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func roleTransactionalAST(t *testing.T, e *core.Engine, s *session.Session, statement parser.Statement) {
	t.Helper()
	op := enginetest.TransactionOperation(t, s)
	_, err := e.Execute(op, statement, 0, nil)
	op.Done()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRoleTransactionalIdentityRestoration(t *testing.T) {
	for _, commit := range []bool{false, true} {
		for _, active := range []bool{false, true} {
			label := "rollback"
			if commit {
				label = "commit"
			}
			if active {
				label += "-self"
			}
			t.Run(label, func(t *testing.T) {
				e := engine.New()
				s, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
				for _, name := range []string{"identity_unit_a", "identity_unit_b"} {
					roleTransactionalAST(t, e, s, &parser.CreateRole{Name: parser.Identifier{Text: name}})
				}
				if active {
					roleTransactionalAST(t, e, s, &parser.RoleSelection{Name: "postgres"})
				}
				entry, peerEntry := s.Authorization.State, peer.Authorization.State
				ref := enginetest.TransactionBegin(t, s)
				roleTransactionalAST(t, e, s, &parser.RoleSelection{Name: "identity_unit_a", Local: true})
				roleTransactionalAST(t, e, s, &parser.SessionAuthorization{Name: "identity_unit_b"})
				selected := s.Authorization.State
				if selected.Authenticated != entry.Authenticated || selected.ResetRole != entry.ResetRole || selected.ResetRoleText != entry.ResetRoleText || selected.ActiveRole || selected.RoleText != "" || selected.SessionUser != selected.CurrentUser || selected.SessionUser == entry.SessionUser || s.Transactions.IdentityEntry != entry {
					t.Fatal("session selection lost physical entry identity")
				}
				name := parser.Identifier{Text: "identity_mark"}
				roleTransactionalAST(t, e, s, &parser.SavepointControl{Kind: parser.CreateSavepoint, Name: name})
				mark := s.Transactions.Savepoints[len(s.Transactions.Savepoints)-1]
				for range 2 {
					roleTransactionalAST(t, e, s, &parser.SessionAuthorization{Name: "identity_unit_a"})
					roleTransactionalAST(t, e, s, &parser.SavepointControl{Kind: parser.RollbackSavepoint, Name: name})
					if s.Authorization.State != selected || s.Settings.RoleAction != mark.Settings.RoleAction {
						t.Fatal("inline restore lost identity or typed role action")
					}
				}
				roleTransactionalAST(t, e, s, &parser.SavepointControl{Kind: parser.ReleaseSavepoint, Name: name})
				roleTransactionalAST(t, e, s, &parser.SessionAuthorization{Name: "identity_unit_a"})
				// The failed-statement restoration path consumes a cloned settings mark
				// and exact refs; it neither resolves names nor repeats SET eligibility.
				core.RestoreSavepoint(s.Transactions, mark, mark.Settings.Clone())
				e.Locks.Restore(s.Transactions.Ticket, mark.Locks)
				if s.Authorization.State != selected || s.Settings.RoleAction != mark.Settings.RoleAction || peer.Authorization.State != peerEntry {
					t.Fatal("cached restoration changed peer/physical identity or role action")
				}
				revision := s.Authorization.Revision
				s.Authorization.Revision = ^uint64(0) - 1
				op := enginetest.TransactionOperation(t, s)
				e.Mu.Lock()
				err := rolecmds.SwitchSessionRoleLocked(e, op, entry, false)
				e.Mu.Unlock()
				op.Done()
				if err == nil || s.Authorization.State != selected || s.Settings.RoleAction != mark.Settings.RoleAction {
					t.Fatal("exhausted revision changed identity/settings")
				}
				s.Authorization.Revision = revision
				enginetest.TransactionEnd(t, s, ref, commit)
				want := entry
				if commit {
					want = selected
				}
				if s.Authorization.State != want || peer.Authorization.State != peerEntry || s.Transactions.IdentityCaptured || s.Settings.RoleAction.Present {
					t.Fatal("outer finish restored the wrong complete identity")
				}
			})
		}
	}
}

func TestRoleTransactionalProtocolIdentityStatus(t *testing.T) {
	e := engine.New()
	s, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
	check := func(name string, superuser, retired bool) {
		t.Helper()
		identity, revision := s.Authorization.State, s.Authorization.Revision
		journal, published := s.Transactions.Journal(), e.RoleStore.Published
		principal, version := e.RoleStore.NextPrincipal(), e.RoleStore.NextRevision()
		got, privileged, missing, err := e.ProtocolAuthorizationStatus(s)
		if err != nil || missing != retired || !retired && (got != name || privileged != superuser) {
			t.Fatal("identity status", got, privileged, missing, err)
		}
		if s.Authorization.State != identity || s.Authorization.Revision != revision || s.Transactions.Journal() != journal || e.RoleStore.Published != published || e.RoleStore.NextPrincipal() != principal || e.RoleStore.NextRevision() != version {
			t.Fatal("transport snapshot changed identity, roots or allocation")
		}
	}
	check("postgres", true, false)
	ref := enginetest.TransactionBegin(t, s)
	mark := parser.Identifier{Text: "status_mark"}
	roleTransactionalAST(t, e, s, &parser.SavepointControl{Kind: parser.CreateSavepoint, Name: mark})
	roleTransactionalAST(t, e, s, &parser.CreateRole{Name: parser.Identifier{Text: "status_target"}})
	roleTransactionalAST(t, e, s, &parser.RoleSelection{Name: "status_target"})
	check("postgres", false, false)
	roleTransactionalAST(t, e, s, &parser.RoleSelection{Reset: true})
	check("postgres", true, false)
	roleTransactionalAST(t, e, s, &parser.SessionAuthorization{Name: "status_target"})
	first := s.Authorization.State.SessionUser
	check("status_target", false, false)
	if name, superuser, retired, err := e.ProtocolAuthorizationStatus(peer); err != nil || retired || name != "postgres" || !superuser {
		t.Fatal("private identity leaked to peer", name, superuser, retired, err)
	}
	roleTransactionalAST(t, e, s, &parser.SavepointControl{Kind: parser.RollbackSavepoint, Name: mark})
	check("postgres", true, false)
	roleTransactionalAST(t, e, s, &parser.CreateRole{Name: parser.Identifier{Text: "status_target"}})
	roleTransactionalAST(t, e, s, &parser.SessionAuthorization{Name: "status_target"})
	if s.Authorization.State.SessionUser == first {
		t.Fatal("savepoint rollback reused the private principal")
	}
	roleTransactionalAST(t, e, s, &parser.SavepointControl{Kind: parser.ReleaseSavepoint, Name: mark})
	enginetest.TransactionEnd(t, s, ref, true)
	selected := s.Authorization.State
	check("status_target", false, false)
	ref = enginetest.TransactionBegin(t, s)
	roleTransactionalAST(t, e, s, &parser.SessionAuthorization{Default: true})
	check("postgres", true, false)
	enginetest.TransactionEnd(t, s, ref, false)
	if s.Authorization.State != selected {
		t.Fatal("outer rollback did not restore the cached identity")
	}
	check("status_target", false, false)

	// Retirement is a known cached identity outcome, not permission to execute
	// as a same-name replacement and not a new error merely for reporting status.
	roleTransactionalAST(t, e, peer, &parser.DropRole{Names: []string{"status_target"}})
	check("", false, true)
	roleTransactionalAST(t, e, peer, &parser.CreateRole{Name: parser.Identifier{Text: "status_target"}})
	replacement, exists := e.Roles().Lookup("status_target")
	if !exists || replacement.Ref == selected.SessionUser || s.Authorization.State != selected {
		t.Fatal("same-name recreation adopted a cached principal")
	}
	check("", false, true)
	roleTransactionalAST(t, e, s, &parser.SessionAuthorization{Default: true})
	check("postgres", true, false)

	foreign := engine.New()
	if _, _, retired, err := foreign.ProtocolAuthorizationStatus(s); err == nil || retired {
		t.Fatal("foreign attachment was treated as retired", retired, err)
	}
	alien, _ := foreign.Roles().Lookup("postgres")
	s.Mu.Lock()
	valid := s.Authorization.State
	s.Authorization.State.SessionUser = alien.Ref
	s.Mu.Unlock()
	_, _, retired, err := e.ProtocolAuthorizationStatus(s)
	s.Mu.Lock()
	s.Authorization.State = valid
	s.Mu.Unlock()
	if err == nil || retired {
		t.Fatal("foreign principal was treated as retired", retired, err)
	}
	check("postgres", true, false)
}
