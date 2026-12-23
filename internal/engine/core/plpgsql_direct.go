package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

// evaluatePLDirect evaluates a retained direct expression (plDirectExpression)
// in the enclosing scope, without an activation or a statement. It reports
// false, before any effect, when the site needs the statement path: nothing is
// retained or valid, an input changed shape, the site is already active in this
// operation, or the operation is cancelled.
func (s *StatementScope) evaluatePLDirect(f *proc.PLFrame, use *plTemplateUse, origin plNoticeOrigin) (sqltype.Value, sqltype.Usage, bool, error) {
	for active := s.invocation.expression; active != nil; active = active.parent {
		if active.site == use.site {
			return sqltype.Value{}, sqltype.Usage{}, false, nil
		}
	}
	if s.executionContext().Err() != nil {
		return sqltype.Value{}, sqltype.Usage{}, false, nil
	}
	evaluation, node := s.fillPLDirect(f, use)
	if node == nil {
		return sqltype.Value{}, sqltype.Usage{}, false, nil
	}
	noticeStart := len(s.Op.Notices)
	value, err := evalPLAssignmentValue(evaluation, node)
	s.appendPLNoticeContext(noticeStart, origin)
	if err != nil {
		return sqltype.Value{}, sqltype.Usage{}, true, &proc.PLExpressionExecutionError{Err: err, Simple: true}
	}
	return value, node.ResultUsage(), true, nil
}

// refreshPLPresentation recaptures the scope's settings, identity and catalog
// input resolvers. Direct expressions and value conversions read them from the
// scope, and only a nested command refreshes them on return. So a PL body also
// refreshes them where they change without one: on entry, after an exception
// rollback and after COMMIT or ROLLBACK. A parallel operation is
// fenced from such effects, so it keeps the presentation of its scope.
func (s *StatementScope) refreshPLPresentation() error {
	if exec.InParallelOperation(s.executionContext()) {
		return nil
	}
	s.presentationSlot = nil
	return s.refreshRestrictedPresentation()
}

// fillPLDirect validates the retained expression and reads its inputs under
// Engine.Mu. Evaluation runs outside it, with the current authority.
func (s *StatementScope) fillPLDirect(f *proc.PLFrame, use *plTemplateUse) (*exec.Context, expr.Expr) {
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if t := use.set.templates[use.site]; t == nil || !t.direct || e.Sepgsql != nil {
		return nil, nil
	}
	// The statement path repeats a failed admission and reports it.
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return nil, nil
	}
	env, err := e.plTemplateEnvironmentLocked(auth, s.RowSecurity)
	if err != nil {
		return nil, nil
	}
	t, node, err := e.fillPLTemplateLocked(auth, env, use, f, nil)
	if t == nil || err != nil {
		return nil, nil
	}
	evaluation := new(exec.Context)
	s.initPLEvaluation(evaluation, s.Input, t.binding.Dependencies, &auth)
	return evaluation, node
}
