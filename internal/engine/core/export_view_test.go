package core

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/view"
)

// RowSecurityProgram names rowSecurityProgram.
type RowSecurityProgram = rowSecurityProgram

// EngineCaptureRowSecurityRelock calls x.captureRowSecurityRelock.
func EngineCaptureRowSecurityRelock(x *Engine, s *StatementScope, d *catalog.Relation, principal authorization.PrincipalRef, command catalog.PolicyCommand, proposed bool, selectRead bool) (*exec.RLSProgram, error) {
	return x.captureRowSecurityRelock(s, d, principal, command, proposed, selectRead)
}

// EngineEndRowSecurityAdmissionRelock calls x.endRowSecurityAdmissionRelock.
func EngineEndRowSecurityAdmissionRelock(x *Engine, s *StatementScope, err error) error {
	return x.endRowSecurityAdmissionRelock(s, err)
}

// ScopeAcquireBoundViewRelationModes calls x.acquireBoundViewRelationModes.
func ScopeAcquireBoundViewRelationModes(x *StatementScope, refs []ids.ObjectRef, modes map[ids.ObjectRef]lock.Mode) error {
	return x.acquireBoundViewRelationModes(refs, modes)
}

// ScopeAcquireViewWriteTarget calls x.acquireViewWriteTarget.
func ScopeAcquireViewWriteTarget(x *StatementScope, w *view.Write) error {
	return x.acquireViewWriteTarget(w)
}

// ScopeTakeRowSecurityPrograms calls x.rls.takeRowSecurityPrograms.
func ScopeTakeRowSecurityPrograms(x *StatementScope, c *sqlCursor) {
	x.rls.takeRowSecurityPrograms(c)
}

// RowSecurityProgramFields holds the rowSecurityProgram fields tests set.
type RowSecurityProgramFields struct {
	RLSProgram exec.RLSProgram
}

// NewRowSecurityProgram builds a rowSecurityProgram from f.
func NewRowSecurityProgram(f RowSecurityProgramFields) *rowSecurityProgram {
	return &rowSecurityProgram{RLSProgram: f.RLSProgram}
}

// RowSecurityProgramSources returns x.sources.
func RowSecurityProgramSources(x *rowSecurityProgram) []policySourcePreparation { return x.sources }

// RuleAuthorizationOf calls ruleAuthorizationOf.
func RuleAuthorizationOf(auth view.RuleAuthority) AuthorizationView {
	return ruleAuthorizationOf(auth)
}

// CommandState names commandState.
type CommandState = commandState

// ScopeInstallRuleScratch calls x.installRuleScratch.
func ScopeInstallRuleScratch(x *StatementScope, c CommandState) {
	x.installRuleScratch(c)
}

// ScopeRuleScratch calls x.ruleScratch.
func ScopeRuleScratch(x *StatementScope) CommandState {
	return x.ruleScratch()
}

// CommandStateRuleAction returns &c.ruleAction.
func CommandStateRuleAction(c *CommandState) *RuleActionScope { return &c.ruleAction }

// ScopeRuleAction returns x.ruleAction.
func ScopeRuleAction(x *StatementScope) RuleActionScope { return x.ruleAction }
