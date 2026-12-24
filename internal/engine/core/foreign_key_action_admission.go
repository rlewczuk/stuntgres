package core

import (
	"errors"
	"slices"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/publication"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/visibility"
)

func (s *StatementScope) validateForeignKeyActionLocked(ref ids.ObjectRef) error {
	e := s.Engine()
	if err := s.ValidateLockedRelation(); err != nil {
		return err
	}
	admission := s.foreignKeyActionsOrZero().Admissions[ref.Address]
	if admission == nil || admission.Ref != ref || admission.Tx != s.TxRef || s.Owner.Ref != s.TxRef {
		return errors.New("stuntgres: missing internal action admission")
	}
	if ref.Domain() != e.Catalog.Domain || ref.Epoch != e.Catalog.State.Epoch() || ref.Epoch != s.TxRef.Epoch() {
		return ids.ErrCatalogReplaced
	}
	current, ok := e.PrivateCatalogLocked(s.PendingCatalog()).Relation(ref.Address)
	if !ok || !index.SameRelationRowShape(admission.Relation, current) || e.PrivateStorageLocked(s.PendingCatalog(), ref.Address) != admission.Storage {
		return ids.ErrCatalogReplaced
	}
	view := e.PrivateCatalogLocked(s.PendingCatalog())
	for _, captured := range admission.Jobs {
		if err := dml.RefreshForeignKeyActionJob(view, &captured); err != nil {
			return err
		}
	}
	return nil
}

func (s *StatementScope) writeAuthorizationLocked(e *Engine) (AuthorizationView, error) {
	// Query admission owns this immutable catalog independently of RoutineAuth,
	// which any current-authority consumer may refresh. SQL activation supplies
	// its own frontier and restores the enclosing query's slots on unwind.
	if s.largeObjectRead.State() == nil {
		s.largeObjectRead = s.Inquiry.CommentCatalog
		if s.largeObjectRead.State() == nil {
			// Utility/CHECK paths without query admission freeze before their
			// first current-authority operation, not after its catalog effects.
			s.largeObjectRead = e.PrivateCatalogLocked(s.PendingCatalog())
		}
	}
	s.captureLargeObjectOpeningLocked(e)
	auth, err := e.invokerAuthorizationLocked(s.Op)
	if err != nil {
		return auth, err
	}
	// Keep the actual invoker capture in the statement slot. Rule relation
	// authority and RI owner substitution remain local to the returned view.
	s.RoutineAuth = auth
	if s.ruleAction.Auth != nil {
		auth.ActAsOwner(s.ruleAction.Auth.State.CurrentUser)
		if err = auth.Roles.ValidatePrincipal(auth.State.CurrentUser); err != nil {
			return AuthorizationView{}, err
		}
	}
	if s.ForeignKeyActionAuth != nil {
		// A referential action really changes the current user.
		auth.State.CurrentUser, auth.StatementUser = s.ForeignKeyActionAuth.State.CurrentUser, authorization.PrincipalRef{}
		if err = auth.Roles.ValidatePrincipal(auth.State.CurrentUser); err != nil {
			return AuthorizationView{}, err
		}
	}
	return auth, nil
}

func (s *StatementScope) admitForeignKeyAction(ref ids.ObjectRef, job *dml.ForeignKeyJob, writable bool) error {
	e := s.Engine()
	required := lock.RowShare | lock.RowExclusive
	if writable {
		required = lock.RowExclusive
	}
	held := e.Locks.Holds(s.LockTicket, lock.Resource{ObjectRef: ref}, required)
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := s.ValidateLockedRelation(); err != nil {
		return err
	}
	if ref.Domain() != e.Catalog.Domain || ref.Epoch != e.Catalog.State.Epoch() || ref.Epoch != s.TxRef.Epoch() || ref.Address != job.Child.Address() {
		return ids.ErrCatalogReplaced
	}
	if !held {
		return errors.New("stuntgres: internal action admission requires its relation grant")
	}
	current, ok := e.PrivateCatalogLocked(s.PendingCatalog()).Relation(ref.Address)
	storage := e.PrivateStorageLocked(s.PendingCatalog(), ref.Address)
	if !ok || !index.SameRelationRowShape(current, job.Child) || storage == nil {
		return ids.ErrCatalogReplaced
	}
	view := e.PrivateCatalogLocked(s.PendingCatalog())
	if err := dml.RefreshForeignKeyActionJob(view, job); err != nil {
		return err
	}
	if writable && job.Definition.ParentOID != 0 {
		if err := publication.CheckReplicaIdentity(view, current, publication.Actions{Delete: true}); err != nil {
			return err
		}
	}
	if s.foreignKeyActionsOrZero().Admissions == nil {
		s.foreignKeyActions().Admissions = make(map[ids.ObjectAddress]*dml.ForeignKeyActionAdmission)
	}
	if previous := s.foreignKeyActionsOrZero().Admissions[ref.Address]; previous != nil {
		if err := s.validateForeignKeyActionLocked(ref); err != nil {
			return err
		}
		present := false
		for _, captured := range previous.Jobs {
			present = present || captured.Definition.OID == job.Definition.OID
		}
		if !present {
			previous.Jobs = append(previous.Jobs, *job)
		}
		previous.Writable = previous.Writable || writable
		return nil
	}
	s.foreignKeyActions().Admissions[ref.Address] = &dml.ForeignKeyActionAdmission{
		Ref:      ref,
		Storage:  storage,
		Relation: current,
		Tx:       s.TxRef,
		Jobs:     []dml.ForeignKeyJob{*job},
		Writable: writable,
	}
	return nil
}

// Locate the latest live physical row after the row grant, including this
// statement's replacements. Stable snapshots use the ordinary conflict seam.
func (s *StatementScope) foreignKeyActionRow(ref ids.ObjectRef, candidate storage.RowVersion, mode lock.Mode) (storage.RowVersion, bool, error) {
	e := s.Engine()
	e.Mu.Lock()
	err := s.validateForeignKeyActionLocked(ref)
	e.Mu.Unlock()
	if err != nil {
		return storage.RowVersion{}, false, err
	}
	latest, err := s.WriteHost().LatestUpdateRow(
		dml.UpdateRowRequest{RowLookup: dml.RowLookup{Ref: ref, Row: candidate.Row, Physical: candidate.Version, Hint: -1, GrantMode: mode}},
	)
	if err != nil {
		return storage.RowVersion{}, false, err
	}
	e.Mu.Lock()
	err = s.validateForeignKeyActionLocked(ref)
	e.Mu.Unlock()
	return latest.Version, latest.Live, err
}

func (w *WriteStage) deleteForeignKeyAction(ref ids.ObjectRef, old storage.RowVersion) (err error) {
	s := w.scope
	afterDelete := false
	defer func() {
		if err == nil && afterDelete {
			err = s.WriteHost().AfterRow(dml.BeforeRow{Relation: ref, Event: dml.BeforeDelete, Old: old.Values})
		}
	}()
	defer func() {
		if err == nil {
			err = s.flushPhysicalEvents()
		} else {
			s.multiEvents = nil
		}
	}()
	e := s.Engine()
	if !e.Locks.Holds(s.LockTicket, s.admittedTuple(ref, old), lock.ForUpdate) {
		return errors.New("stuntgres: internal action deletion requires its row grant")
	}
	if err := s.tupleStageAndLock(ref, nil, []storage.RowVersion{old}, nil, lock.MultiUpdateAction, 0); err != nil {
		return err
	}
	defer s.Owner.Mu.Unlock()
	defer e.Mu.Unlock()
	if err := s.validateForeignKeyActionLocked(ref); err != nil {
		return err
	}
	if !s.foreignKeyActionsOrZero().Admissions[ref.Address].Writable {
		return errors.New("stuntgres: read-only internal action admission")
	}
	if !s.outcome.worked || s.Owner.State == session.TxIdle || s.Owner.State == session.TxAborted {
		return errors.New("stuntgres: inactive internal action stage")
	}
	childStorage := s.foreignKeyActionsOrZero().Admissions[ref.Address].Storage
	old = childStorage.Headers.Apply(old)
	if index.UniqueRowDeleted(old, s.OwnDeletes[ref.Address], w.Deletes[ref.Address]) {
		return nil
	}
	if err := s.checkTupleProposalLocked(ref, old, -1); err != nil {
		return err
	}
	candidate := visibility.DeleteCandidate{
		Ref:         ref,
		Storage:     childStorage,
		Row:         old.Row,
		Version:     old.Version,
		Own:         old.Born == 0 && !old.ForcedFrozen,
		RepairStamp: old.RepairStamp,
	}
	if candidate.Own {
		candidate.Base = old.Base
		candidate.BaseRepairStamp = old.BaseHeaderStamp()
	}
	if err := w.stageDeletionLocked(e, candidate, old); err != nil {
		return err
	}
	s.foreignKeyActions().Admissions[ref.Address].Mutated = true
	relation, _ := e.PrivateCatalogLocked(s.PendingCatalog()).Relation(ref.Address)
	afterDelete = s.needsAfterRow(ref, relation, stored.TriggerDelete)
	return nil
}

// Row-at-a-time writers retain relevance in their existing physical relation
// binding (including each routed insertion group). Lanes without that binding
// use this allocation-free command value. Exact catalog changes invalidate both.
type foreignKeyEffectAdmission struct {
	ref           ids.ObjectRef
	catalog       *catalog.State
	relevant      bool
	modesCaptured bool
	replica       bool
	suppressed    []dml.ForeignKeyTriggerSuppression
}

func (s *StatementScope) foreignKeyEffectRelevant(ref ids.ObjectRef, view catalog.Read) bool {
	if binding := s.IndexBindings[ref.Address]; binding != nil && binding.Ref == ref && binding.Catalog == view.State() {
		if parent, ok := view.Relation(ref.Address); ok && binding.Parent == parent {
			return binding.ConstraintEffectsRelevant
		}
	}
	if admission := s.foreignKeyActionsOrZero().Admissions[ref.Address]; admission != nil && admission.Ref == ref {
		return true
	}
	cached := &s.effectAdmission
	if cached.ref == ref && cached.catalog == view.State() {
		return cached.relevant
	}
	*cached = foreignKeyEffectAdmission{ref: ref, catalog: view.State()}
	if relation, ok := view.Relation(ref.Address); ok {
		if slices.ContainsFunc(relation.Constraints.ForeignKeys, func(f catalog.ForeignKeyConstraint) bool { return !f.NotEnforced }) ||
			len(relation.Constraints.Exclusion) != 0 ||
			slices.ContainsFunc(relation.Constraints.Unique, func(c catalog.UniqueConstraint) bool { return c.Deferrable || c.WithoutOverlaps }) {
			cached.relevant = true
			return true
		}
	}
	// Incoming FKs can use standalone unique indexes; constraint validity does
	// not disable enforcement on new writes. Use current catalog authority.
	for _, child := range view.Relations() {
		for _, constraint := range child.Constraints.ForeignKeys {
			if !constraint.NotEnforced && constraint.Target == ref.Address {
				cached.relevant = true
				return true
			}
		}
	}
	return false
}

func (s *StatementScope) recordForeignKeyEffect(ref ids.ObjectRef, old, next storage.RowVersion, moved bool) {
	owner := s.RoutineAuth.State.CurrentUser
	if s.ruleAction.Auth != nil {
		owner = s.ruleAction.Auth.State.CurrentUser
	}
	if s.ForeignKeyActionAuth != nil {
		owner = s.ForeignKeyActionAuth.State.CurrentUser
	}
	if s.foreignKeyActionsOrZero().Settling {
		admission := s.foreignKeyActionsOrZero().Admissions[ref.Address]
		if admission != nil {
			admission.Mutated = true
		}
	}
	s.foreignKeyActions().Transitions = append(
		s.foreignKeyActionsOrZero().Transitions,
		dml.ForeignKeyActionTransition{
			Relation:   ref.Address,
			Old:        old,
			Next:       next,
			Moved:      moved,
			Owner:      owner,
			Command:    s.triggers.effectCommand,
			Suppressed: s.foreignKeyTriggerSuppression(ref),
		},
	)
}

// foreignKeyActions returns the statement's foreignKeyActions slot, allocating it on first use.
func (s *StatementScope) foreignKeyActions() *dml.ForeignKeyActionScope {
	if s.foreignKeyActionsSlot == nil {
		s.foreignKeyActionsSlot = new(dml.ForeignKeyActionScope)
	}
	return s.foreignKeyActionsSlot
}

// foreignKeyActionsOrZero reads the foreignKeyActions slot; a nil slot reads as zero.
func (s *StatementScope) foreignKeyActionsOrZero() dml.ForeignKeyActionScope {
	if s.foreignKeyActionsSlot == nil {
		return dml.ForeignKeyActionScope{}
	}
	return *s.foreignKeyActionsSlot
}
