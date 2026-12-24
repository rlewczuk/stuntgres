package core

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
)

// WithMaintenanceOwner runs work as the owner of parent; see
// EnterMaintenanceOwner.
func (s *StatementScope) WithMaintenanceOwner(parent *catalog.Relation, work func(*exec.Context) error) error {
	evaluation, leave, err := s.EnterMaintenanceOwner(parent.Owner)
	if err != nil {
		return err
	}
	defer leave()
	return work(evaluation)
}

// EnterMaintenanceOwner starts a security-restricted operation of owner, for
// code that a relation's owner supplied and another role's command runs. Its
// settings image and presentation are local, outside lexical SQL/PL scratch.
//
// The caller defers leave at once. It restores every field on success, error,
// cancellation and panic, and neither fails nor evaluates anything. After an
// error the caller's environment is already back and leave is nil.
func (s *StatementScope) EnterMaintenanceOwner(owner authorization.PrincipalRef) (evaluation *exec.Context, leave func(), err error) {
	op, e := s.Op, s.Engine()
	restricted, effectiveUser, actor, ownEvent := op.Restricted, op.EffectiveUser, s.ForeignKeyActionAuth, s.actionOwnEvent
	identity, inquiry, input, output, routineAuth := s.Identity, s.Inquiry, s.Input, s.Output, s.RoutineAuth
	rowSecurity, presentation := s.RowSecurity, s.presentationSlot
	commandSettings, threshold, nonstandard := op.CommandSettings, op.NoticeThreshold, op.NonstandardStrings
	restore := func() {
		current := op.EffectiveSettings()
		current.Mu.Lock()
		beforeRole := current.TypedValue("session_replication_role").Text
		beforeStats := current.Value("stats_fetch_consistency")
		current.Mu.Unlock()
		// A panic skips the leave of routines entered inside.
		op.Restricted, op.EffectiveUser, s.ForeignKeyActionAuth, s.actionOwnEvent = restricted, effectiveUser, actor, ownEvent
		restored := op.EffectiveSettings()
		restored.Mu.Lock()
		restored.RuleRoleChanged(beforeRole)
		restored.StatsChanged(beforeStats)
		restored.Mu.Unlock()
		s.Identity, s.Inquiry, s.Input, s.Output, s.RoutineAuth = identity, inquiry, input, output, routineAuth
		s.RowSecurity, s.presentationSlot = rowSecurity, presentation
		op.CommandSettings, op.NoticeThreshold, op.NonstandardStrings = commandSettings, threshold, nonstandard
	}
	entered := false
	defer func() {
		if !entered {
			restore()
		}
	}()
	// Preserve the active query's immutable read frontier before restricted
	// presentation replaces Inquiry and callable admission selects the owner.
	// Utility/CHECK invocations use the same existing private-catalog capture.
	e.Mu.Lock()
	_, err = s.writeAuthorizationLocked(e)
	e.Mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	op.Restricted = &session.RestrictedInvocation{Owner: owner, Parent: restricted, SafePath: true, LocalUser: localUserChange(op)}
	// The owner's writes must not borrow the actor of an enclosing RI action.
	s.replaceActor(nil)
	s.presentationSlot = nil
	// Force lazy settings capture before taking metadata/identity mutexes.
	settings := op.EffectiveSettings()
	e.Mu.Lock()
	definition := e.Settings.Definitions()["search_path"]
	e.Mu.Unlock()
	value, _, err := settings.ParseValue(definition, "pg_catalog, pg_temp")
	if err != nil {
		return nil, nil, err
	}
	settings.Values["search_path"], settings.Typed["search_path"] = definition.Format(value), value
	settings.Mu.Lock()
	op.RefreshInvocationSettingsLocked(settings)
	settings.Mu.Unlock()
	if err := s.refreshRestrictedPresentation(); err != nil {
		return nil, nil, err
	}
	auth := s.RoutineAuth
	CaptureEnumOperationSafety(op, &s.Input)
	evaluation = &exec.Context{
		EvalStatement: exec.EvalStatement{Context: s.ActivateRuntime(s.executionContext()), Host: HostOf(s), Catalog: auth.Catalog, Input: s.Input, Output: s.Output},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
		EvalAdmission: exec.EvalAdmission{RoutineAuthority: &auth},
	}
	evaluation.Input.DomainChecks = evaluation
	entered = true
	return evaluation, restore, nil
}

// WithMaintenanceOwnerOver is WithMaintenanceOwner for work over view, a stage's
// candidate catalog. The owner's authority reads the same catalog.
func (s *StatementScope) WithMaintenanceOwnerOver(view catalog.Read, parent *catalog.Relation, work func(*exec.Context, *AuthorizationView) error) error {
	return s.WithMaintenanceOwner(parent, func(evaluation *exec.Context) error {
		auth := s.RoutineAuth
		auth.Catalog = view
		auth.Recapture(view)
		evaluation.Catalog, evaluation.RoutineAuthority = view, &auth
		return work(evaluation, &auth)
	})
}

// WithMaintenanceOwnerOver implements index.MaintenanceHost.
func (h *statementHost) WithMaintenanceOwnerOver(view catalog.Read, parent *catalog.Relation, work func(*exec.Context) error) error {
	return h.scope().WithMaintenanceOwnerOver(view, parent, func(evaluation *exec.Context, _ *AuthorizationView) error { return work(evaluation) })
}

var _ index.MaintenanceHost = (*statementHost)(nil)
