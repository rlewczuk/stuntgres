package core

import (
	"fmt"
	"sort"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// DISCARD retains physical attachments. Only TEMP uses the rollbackable catalog
// overlay; the other subsets are irreversible owner-local session effects.
func (s *StatementScope) executeDiscard(raw *parser.Discard, count int) (Result, error) {
	if count != 0 {
		return Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	if raw.Category > parser.DiscardTemp {
		return Result{}, fmt.Errorf("stuntgres: invalid DISCARD category")
	}
	if raw.Category == parser.DiscardAll && s.InOutsideBlockUtilityBlock() {
		return Result{}, sqlstate.New("25001", "DISCARD ALL cannot run inside a transaction block")
	}
	sess := s.Op.Session
	if raw.Category == parser.DiscardPlans || raw.Category == parser.DiscardAll {
		if err := sess.PlanGenerationHeadroom(s.Op, 2); err != nil {
			return Result{}, err
		}
	}
	var reset authorization.RoleState
	if raw.Category == parser.DiscardAll {
		var err error
		reset, err = s.discardAllPreflight(raw)
		if err != nil {
			return Result{}, err
		}
	}
	if raw.Category == parser.DiscardTemp || raw.Category == parser.DiscardAll {
		if err := s.stageDiscardTemporary(raw.Category == parser.DiscardAll); err != nil {
			return Result{}, err
		}
		if raw.Category == parser.DiscardTemp {
			return Result{}, nil
		}
	}
	if err := s.sessionPublishPreflight(); err != nil {
		return Result{}, err
	}
	if raw.Category == parser.DiscardAll {
		e := EngineOf(sess)
		e.Mu.Lock()
		state := PayloadOf(sess).notifications.State
		history := state != nil && state.History
		e.Mu.Unlock()
		if history {
			s.commit.NotificationActions = append(s.commit.NotificationActions, session.NotificationAction{All: true})
		}
		s.Op.DiscardRoleReset = reset
		defer func() { s.Op.DiscardRoleReset = authorization.RoleState{} }()
		// Commit the validated TEMP closure with the normal combined publisher.
		// Admission and replacement authority stay held until Finish. After this
		// succeeds, no fallible owner operation or context check remains.
		if err := e.publishRows(s.Op, s.TxRef, s.Stage.Rows, s.Stage.Deletes, s.Catalog, s.CatalogAuthority, s); err != nil {
			return Result{}, err
		}
		// This journal has been consumed by the combined publisher. Finish must
		// not replay its original descriptor/storage predecessors.
		s.Catalog = nil
		e.Mu.Lock()
		sess.Settings.Mu.Lock()
		sess.Mu.Lock()
		sess.Settings.ResetAllLocked(e.Settings)
		sess.Mu.Unlock()
		sess.Settings.Mu.Unlock()
		e.Mu.Unlock()
		if s.ReplacementRead {
			e.ReplacementMu.RUnlock()
			s.ReplacementRead = false
		}
		if err := disposeSQLCursors(s.Op.Context(), PayloadOf(sess).Cursors.clear(), s); err != nil {
			return Result{}, err
		}
		PayloadOf(sess).PreparedSQL.ClearDefinitions()
		// The persistent ticket was validated before publication and cannot end
		// while this operation lease is live. Manager callbacks run unlocked.
		e.Locks.DiscardAdvisoryHolds(sess.Advisory.Ticket)
	}
	if raw.Category == parser.DiscardPlans || raw.Category == parser.DiscardAll {
		sess.DiscardPlansGeneration++
		e := EngineOf(sess)
		e.Mu.Lock()
		PayloadOf(sess).sqlRoutines = nil
		e.Mu.Unlock()
	}
	if raw.Category == parser.DiscardSequences || raw.Category == parser.DiscardAll {
		e := EngineOf(sess)
		e.Mu.Lock()
		PayloadOf(sess).Sequences.DiscardLocked(raw.Category == parser.DiscardAll)
		e.Mu.Unlock()
	}
	s.Completed, s.sessionCompleted = true, true
	return Result{}, nil
}

func (s *StatementScope) discardAllPreflight(raw *parser.Discard) (reset authorization.RoleState, err error) {
	sess, e := s.Op.Session, s.Engine()
	ticket := sess.Advisory.Ticket
	if !e.Locks.ValidSession(ticket, sess.SessionToken) {
		return authorization.RoleState{}, fmt.Errorf("stuntgres: invalid advisory session")
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	defer func() { s.AdmitUtilityStatementStatsLocked(raw, reset.CurrentUser) }()
	sess.Settings.Mu.Lock()
	defer sess.Settings.Mu.Unlock()
	sess.Mu.Lock()
	defer sess.Mu.Unlock()
	if err := sess.Settings.AdmitLocked(DomainOf(e), s.Op); err != nil {
		return authorization.RoleState{}, err
	}
	reset = session.DiscardRoleReset(sess.Authorization)
	roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current())
	if err := session.ValidateRoleResetLocked(sess.Authorization, reset, roles); err != nil {
		return authorization.RoleState{}, err
	}
	return reset, nil
}

func (s *StatementScope) stageDiscardTemporary(closeCursors bool) error {
	e := s.Engine()
	e.Mu.Lock()
	stage, base, children, changes, err := s.beginDiscardTemporaryLocked(closeCursors)
	e.Mu.Unlock()
	if err != nil || stage == nil {
		return err
	}
	defer e.DiscardCatalogStage(stage)
	drop := StageDropProvider(s.Op.Context(), stage, s, changes, nil)
	dependencies, err := drop.PrepareExpressionDependencies(children, parser.DropCascade, ids.ObjectAddress{})
	if err != nil {
		return err
	}
	// Keep the original root-removal frontier before surviving projections.
	e.Mu.Lock()
	for _, address := range children {
		if err = stage.RemoveObjectLocked(e.Catalog.Domain.Ref(base.Epoch(), address), false); err != nil {
			break
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	if err = drop.ApplyExpressionDependencies(dependencies); err != nil {
		return err
	}
	if err = drop.ApplyOwnedExpressionDependencies(dependencies); err != nil {
		return err
	}
	var relations []ids.ObjectAddress
	for address := range stage.Removals() {
		if address.ClassID == ids.RelationClassID {
			relations = append(relations, address)
		}
	}
	for _, address := range children {
		if address.ClassID == ids.RelationClassID {
			relations = append(relations, address)
		}
	}
	sort.Slice(relations, func(i, j int) bool { return relations[i].ObjectID < relations[j].ObjectID })
	if !closeCursors {
		for i, address := range relations {
			if i != 0 && address == relations[i-1] {
				continue
			}
			if _, removed := stage.Removal(address); !removed {
				continue
			}
			if err := s.discardTemporaryCursorPreflight(stage, address); err != nil {
				return err
			}
		}
	}
	for i, address := range relations {
		if i != 0 && address == relations[i-1] {
			continue
		}
		if err = s.AcquireSequence(e.Catalog.Domain.Ref(base.Epoch(), address), lock.AccessExclusive, true); err != nil {
			return err
		}
	}
	if _, err = e.ValidateCatalogStage(s.Op.Context(), stage); err != nil {
		return err
	}
	if err = e.StageCatalogOverlay(s, stage, changes); err != nil {
		return err
	}
	s.Owner.AccessedTemporary = true
	return nil
}

// beginDiscardTemporaryLocked finds the objects of the session's temporary
// namespaces and begins the drop stage for them. A nil stage means there is
// nothing to drop.
func (s *StatementScope) beginDiscardTemporaryLocked(closeCursors bool) (*CatalogStage, catalog.Read, []ids.ObjectAddress, *session.Journal, error) {
	e, session := s.Engine(), s.Op.Session
	auth, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return nil, catalog.Read{}, nil, nil, err
	}
	base := auth.Catalog
	owned := make(map[ids.ObjectAddress]bool)
	for address, d := range base.Descriptors() {
		if ns, ok := d.(*catalog.Namespace); ok && ns.Temporary == session.SessionToken {
			owned[address] = true
		}
	}
	children, err := catalog.NamespaceChildren(base, owned)
	if err != nil {
		return nil, catalog.Read{}, nil, nil, err
	}
	if len(children) == 0 {
		return nil, catalog.Read{}, nil, nil, nil
	}
	changes := s.PendingCatalog().Clone()
	stage := e.BeginCatalogStage(base)
	stage.AuthorizeLocked(auth, session)
	stage.Drop.closesCursors = closeCursors
	for address := range owned {
		stage.DomainBases = append(stage.DomainBases, base.MustNamespace(address))
	}
	return stage, base, children, changes, nil
}

// Both destructive utilities check the actual selected closure. Exhausted
// portals retain source pins; failed and exported HOLD roots do not.
func (s *StatementScope) discardTemporaryCursorPreflight(stage *CatalogStage, address ids.ObjectAddress) error {
	return s.relationCursorPreflight(stage.Base, address, "DROP TABLE")
}

func (s *StatementScope) relationCursorPreflight(catalog catalog.Read, address ids.ObjectAddress, command string) error {
	session := s.Op.Session
	for _, cursor := range PayloadOf(session).Cursors.Entries {
		if cursor.tx != s.TxRef || cursor.Root == nil || cursor.Place == exec.CursorFailed {
			continue
		}
		for _, leaf := range cursor.leaves {
			if leaf.Ref.Domain() != catalog.CatalogOwner().Domain || leaf.Ref.Epoch != catalog.Epoch() || leaf.Ref.Address != address {
				continue
			}
			_, ok := catalog.Relation(address)
			if !ok || leaf.Relation == nil {
				continue
			}
			return relationActiveQueryError(catalog, address, command)
		}
	}
	return nil
}
