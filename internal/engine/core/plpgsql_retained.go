package core

import (
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// plTemplateSet holds the retained expressions of one compiled program, keyed
// by expression site. Engine.Mu guards the map; the templates are immutable.
type plTemplateSet struct {
	program   *proc.PLProgram
	templates map[*parser.Select]*plTemplate
}

// plTemplateContext separates the analyses that PostgreSQL compiles separately:
// a trigger function has one compilation per trigger, and every function one per
// input collation.
type plTemplateContext struct {
	trigger   uint32
	collation sqltype.CollationRef
}

// plRetainedTemplates is the session's part of a routine's retained analysis. It
// belongs to one compiled program and is replaced with it.
type plRetainedTemplates struct {
	program *proc.PLProgram
	sets    map[plTemplateContext]*plTemplateSet
}

// plTemplateUse is one evaluation's access to its retained expression. The
// evaluation publishes candidate once its preflight has succeeded.
type plTemplateUse struct {
	set       *plTemplateSet
	site      *parser.Select
	hit       bool
	candidate *plTemplate
}

// templatesLocked returns the set of the running program. An invocation keeps
// its set even when a nested invocation replaces the session's entry. Code
// without a catalog identity, such as a DO block, has a private set.
func (h *plHost) templatesLocked(f *proc.PLFrame) *plTemplateSet {
	if h.templates != nil && h.templates.program == f.Program {
		return h.templates
	}
	h.templates = &plTemplateSet{program: f.Program, templates: make(map[*parser.Select]*plTemplate)}
	if h.d == nil || h.d.Address().ObjectID == 0 {
		return h.templates
	}
	payload := PayloadOf(h.s.Op.Session)
	retained := payload.sqlRoutines[h.d.Address()]
	if retained.plTemplates == nil || retained.plTemplates.program != f.Program {
		retained.plTemplates = &plRetainedTemplates{program: f.Program, sets: make(map[plTemplateContext]*plTemplateSet)}
		if payload.sqlRoutines == nil {
			payload.sqlRoutines = make(map[ids.ObjectAddress]sqlRoutineAnalysis)
		}
		payload.sqlRoutines[h.d.Address()] = retained
	}
	context := plTemplateContext{trigger: h.trigger, collation: f.InputCollation}
	if set := retained.plTemplates.sets[context]; set != nil {
		h.templates = set
	} else {
		retained.plTemplates.sets[context] = h.templates
	}
	return h.templates
}

// validPLTemplateLocked checks a template against the current catalog, path and
// session, like a prepared statement.
func (e *Engine) validPLTemplateLocked(auth AuthorizationView, env PreparedEnvironment, t *plTemplate) (bool, error) {
	if t.generation != env.Discard || !t.analysis.Valid(auth.Catalog, env) {
		return false, nil
	}
	valid, err := e.sequenceAnalysisValidLocked(auth, t.sequences)
	if !valid || err != nil {
		return false, err
	}
	return e.regtypeAnalysisValidLocked(auth, t.regtypes)
}

func (e *Engine) plTemplateEnvironmentLocked(auth AuthorizationView, rowSecurity bool) (PreparedEnvironment, error) {
	path, err := e.sequenceEnvironmentLocked(auth)
	if err != nil {
		return PreparedEnvironment{}, err
	}
	return e.preparedEnvironmentAtPathLocked(auth, path, rowSecurity), nil
}

// fillPLTemplateLocked returns the site's template over the current inputs, or
// nil when the expression needs a new analysis.
func (e *Engine) fillPLTemplateLocked(auth AuthorizationView, env PreparedEnvironment, use *plTemplateUse, frame *proc.PLFrame, assignment *analyze.PLAssignment) (*plTemplate, expr.Expr, error) {
	t := use.set.templates[use.site]
	if t == nil {
		return nil, nil, nil
	}
	if valid, err := e.validPLTemplateLocked(auth, env, t); !valid || err != nil {
		return nil, nil, err
	}
	filled, err := t.fill(frame, assignment)
	if errors.Is(err, errPLTemplateMiss) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return t, filled, nil
}

// describePLTemplateLocked binds a PL expression from its retained analysis, or
// analyzes it and offers the result for retention. The analysis may release
// Engine.Mu inside; it is held on entry and return.
func (e *Engine) describePLTemplateLocked(scope *StatementScope, stmt *parser.Select, auth AuthorizationView, use *plTemplateUse) (analyze.Binding, error) {
	routine := scope.sqlRoutineDemand()
	frame := routine.lexical
	env, err := e.plTemplateEnvironmentLocked(auth, scope.RowSecurity)
	if err != nil {
		return analyze.Binding{}, err
	}
	t, filled, err := e.fillPLTemplateLocked(auth, env, use, frame, routine.assignment)
	if err != nil {
		return analyze.Binding{}, err
	}
	if t != nil {
		input, err := e.plTemplateInputLocked(scope, auth, t.inputs)
		if err != nil {
			return analyze.Binding{}, err
		}
		use.hit, routine.plPlanning = true, false
		return t.bind(filled, input), nil
	}
	binding, err := analyze.DescribePL(
		scope.executionContext(),
		e.AnalysisHost(scope.Op),
		stmt,
		AuthorityOf(auth),
		scope.LockedRef,
		scope.Input,
		&scope.QueryLockAdmission,
		frame,
		routine.assignment,
	)
	if err != nil {
		return binding, err
	}
	if t = newPLTemplate(binding, routine.assignment); t == nil {
		return binding, nil
	}
	t.generation = env.Discard
	if t.analysis, err = CollectAnalysis(auth.Catalog, env, AnalysisInput{Binding: binding}); err != nil {
		return binding, err
	}
	sequences, err := e.sequenceAnalysisLocked(auth, binding.Prepared.SequenceConstants)
	if err != nil {
		return binding, err
	}
	t.sequences = &sequences
	if t.regtypes, err = e.regtypeAnalysisLocked(auth, binding.Prepared.RegtypeConstants); err != nil {
		return binding, err
	}
	use.candidate = t
	return binding, nil
}

// plTemplateInputLocked captures the resolvers that a fresh analysis would
// capture, from the current authority.
func (e *Engine) plTemplateInputLocked(scope *StatementScope, auth AuthorizationView, need plTemplateInputs) (sqltype.InputEnvironment, error) {
	input, op := scope.Input, scope.Op
	CaptureEnumOperationSafety(op, &input)
	var err error
	if need.element {
		err = CaptureElementInput(auth, op, &input)
	} else if need.textSearch && input.RegTS == nil {
		input.RegTS, err = CaptureRegTSInput(auth)
	}
	if err == nil && need.typeName && input.TypeDiagnosticName == nil {
		input.TypeDiagnosticName, err = CaptureTypeDiagnosticName(auth)
	}
	if need.textSearchNotices && input.FTS == nil {
		input.FTS = session.FTSInput{Op: op}
	}
	if need.acl && input.ACLItem == nil {
		input.ACLItem = e.CaptureACLItemInput(auth, op)
	}
	return input, err
}

// publishPLTemplate retains an analysis whose preflight succeeded.
func (s *StatementScope) publishPLTemplate(use *plTemplateUse) {
	if use == nil || use.candidate == nil || s.sqlRoutineDemandOrZero().plPlanning {
		return
	}
	e := s.Engine()
	e.Mu.Lock()
	use.set.templates[use.site] = use.candidate
	e.Mu.Unlock()
}
