package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/session"
)

// WithMaintenanceOwner keeps the restricted owner environment outside lexical
// SQL/PL scratch. Its settings image and presentation are local to this work.
func (s *StatementScope) WithMaintenanceOwner(parent *catalog.Relation, work func(*exec.Context) error) error {
	op, e := s.Op, s.Engine()
	previous := op.Restricted
	identity, inquiry, input, output, RoutineAuth := s.Identity, s.Inquiry, s.Input, s.Output, s.RoutineAuth
	RowSecurity, presentation := s.RowSecurity, s.presentationSlot
	threshold, nonstandard := op.NoticeThreshold, op.NonstandardStrings
	lockTimeout, deadlockDelay := op.LockTimeout, op.DeadlockDelay
	defer func() {
		current := op.EffectiveSettings()
		current.Mu.Lock()
		beforeRole := current.TypedValue("session_replication_role").Text
		beforeStats := current.Value("stats_fetch_consistency")
		current.Mu.Unlock()
		op.Restricted = previous
		restored := op.EffectiveSettings()
		restored.Mu.Lock()
		restored.RuleRoleChanged(beforeRole)
		restored.StatsChanged(beforeStats)
		restored.Mu.Unlock()
		s.Identity, s.Inquiry, s.Input, s.Output, s.RoutineAuth = identity, inquiry, input, output, RoutineAuth
		s.RowSecurity, s.presentationSlot = RowSecurity, presentation
		op.NoticeThreshold, op.NonstandardStrings = threshold, nonstandard
		op.LockTimeout, op.DeadlockDelay = lockTimeout, deadlockDelay
	}()
	// Preserve the active query's immutable read frontier before restricted
	// presentation replaces Inquiry and callable admission selects the owner.
	// Utility/CHECK invocations use the same existing private-catalog capture.
	e.Mu.Lock()
	_, err := s.writeAuthorizationLocked(e)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	op.Restricted = &session.RestrictedInvocation{Owner: parent.Owner, Parent: previous, SafePath: true}
	s.presentationSlot = nil
	// Force lazy settings capture before taking metadata/identity mutexes.
	settings := op.EffectiveSettings()
	e.Mu.Lock()
	definition := e.Settings.Definitions()["search_path"]
	e.Mu.Unlock()
	value, _, err := settings.ParseValue(definition, "pg_catalog, pg_temp")
	if err != nil {
		return err
	}
	settings.Values["search_path"], settings.Typed["search_path"] = definition.Format(value), value
	settings.Mu.Lock()
	op.RefreshInvocationSettingsLocked(settings)
	settings.Mu.Unlock()
	if err := s.refreshRestrictedPresentation(); err != nil {
		return err
	}
	auth := s.RoutineAuth
	CaptureEnumOperationSafety(op, &s.Input)
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: s.ActivateRuntime(s.executionContext()), Host: HostOf(s), Catalog: auth.Catalog, Input: s.Input, Output: s.Output},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
		EvalAdmission: exec.EvalAdmission{RoutineAuthority: &auth},
	}
	evaluation.Input.DomainChecks = &evaluation
	return work(&evaluation)
}
