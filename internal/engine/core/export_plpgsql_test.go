package core

import (
	"context"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// ClosePLCapture calls closePLCapture.
func ClosePLCapture(result Result, primary error, format func(error) error) error {
	return closePLCapture(result, primary, format)
}

// DemandPLCapture calls demandPLCapture.
func DemandPLCapture(ctx context.Context, rows plCaptureRows, columns plColumns, exact bool) ([]sqltype.Value, bool, bool, error) {
	return demandPLCapture(ctx, rows, columns, exact)
}

func DrainPLSQL(ctx context.Context, rows exec.RowResult) (int64, error) {
	return drainPLSQL(ctx, rows)
}

func DrainPLDynamic(ctx context.Context, rows exec.RowResult) ([]sqltype.Value, int, int64, error) {
	var out plDynamicResult
	err := drainPLDynamic(ctx, rows, true, &out)
	return out.first, out.count, out.processed, err
}

func ScopeInvokePLRoutineSet(x *StatementScope, d *catalog.Procedure, input *proc.Frame, read catalog.Read, collation sqltype.CollationRef, values *[]sqltype.Value) (sqltype.Value, error) {
	return x.invokePLRoutineSpecialized(d, input, read, collation, d.SQL.Result, values)
}

// PLColumns names plColumns.
type PLColumns = plColumns

// PLHost names plHost.
type PLHost = plHost

// PLHostBeginQueryRows calls x.beginQueryRows.
func PLHostBeginQueryRows(x *plHost, f *proc.PLFrame, in proc.PLInstruction) *plQueryRows {
	return x.beginQueryRows(f, in)
}

// ScopeAppendPLNoticeContext calls x.appendPLNoticeContext.
func ScopeAppendPLNoticeContext(x *StatementScope, start int, origin plNoticeOrigin) {
	x.appendPLNoticeContext(start, origin)
}

// ScopeAssignPLCursorTargets calls x.assignPLCursorTargets.
func ScopeAssignPLCursorTargets(x *StatementScope, run *proc.PLRun, f *proc.PLFrame, targets []proc.PLTarget, cursor *sqlCursor, fields []sqltype.Value, read catalog.Read) error {
	return x.assignPLCursorTargets(run, f, targets, cursor, fields, read)
}

// ScopeEvaluatePLExpression calls x.evaluatePLExpression.
func ScopeEvaluatePLExpression(x *StatementScope, f *proc.PLFrame, statement *parser.Select, read catalog.Read, assignment *analyze.PLAssignment, origin plNoticeOrigin) (sqltype.Value, sqltype.Usage, bool, error) {
	return x.evaluatePLExpression(f, statement, read, assignment, parser.PLExpression{}, origin, nil)
}

// ScopeInvokePLRoutine calls x.invokePLRoutine.
func ScopeInvokePLRoutine(x *StatementScope, d *catalog.Procedure, input *proc.Frame, read catalog.Read, collation sqltype.CollationRef) (sqltype.Value, error) {
	return x.invokePLRoutine(d, input, read, collation, nil)
}

// ScopeMovePLCursorPortal calls x.movePLCursorPortal.
func ScopeMovePLCursorPortal(x *StatementScope, run *proc.PLRun, f *proc.PLFrame, targets []proc.PLTarget, cursor *sqlCursor, motion *parser.FetchCursor, read catalog.Read) error {
	return x.movePLCursorPortal(run, f, targets, cursor, motion, read)
}

// ScopeNewPLRun calls x.newPLRun.
func ScopeNewPLRun(x *StatementScope, d *catalog.Procedure, f *proc.PLFrame, read catalog.Read) *proc.PLRun {
	return x.newPLRun(d, f, read)
}

// ScopePreparePLTargetValue calls x.preparePLTargetValue.
func ScopePreparePLTargetValue(x *StatementScope, run *proc.PLRun, f *proc.PLFrame, checked proc.PLTarget, value sqltype.Value, current sqltype.Value, read catalog.Read) (sqltype.Value, error) {
	return x.preparePLTargetValue(run, f, checked, value, current, read)
}

// PLExceptionCheckpointSerial returns x.serial.
func PLExceptionCheckpointSerial(x *plExceptionCheckpoint) uint64 { return x.serial }

// PLNoticeOriginFields holds the plNoticeOrigin fields tests set.
type PLNoticeOriginFields struct {
	Position parser.Position
	Action   string
}

// NewPLNoticeOrigin builds a plNoticeOrigin from f.
func NewPLNoticeOrigin(f PLNoticeOriginFields) plNoticeOrigin {
	return plNoticeOrigin{position: f.Position, action: f.Action}
}

// PLQueryRowsResultRef returns &x.result.
func PLQueryRowsResultRef(x proc.PLRows) *Result { return &x.(*plQueryRows).result }

// PLQueryRowsSchemaRef returns &x.schema.
func PLQueryRowsSchemaRef(x proc.PLRows) *[]catalog.Column { return &x.(*plQueryRows).schema }

// FormatPLDiagnosticIdentity calls formatPLDiagnosticIdentity.
func FormatPLDiagnosticIdentity(read catalog.Read, reader catalog.DefinitionReader, path []ids.ObjectAddress, d *catalog.Procedure) string {
	return formatPLDiagnosticIdentity(read, reader, path, d)
}

// PLTriggerRelation calls plTriggerRelation.
func PLTriggerRelation(read catalog.Read, relation *catalog.Relation) (proc.PLTriggerRelation, error) {
	return plTriggerRelation(read, relation)
}

// ScopeAssignPLTarget calls x.assignPLTarget.
func ScopeAssignPLTarget(x *StatementScope, f *proc.PLFrame, checked proc.PLTarget, raw parser.Expr, query *parser.Select, read catalog.Read, origin plNoticeOrigin) (sqltype.Value, error) {
	return x.assignPLTarget(f, checked, raw, query, read, parser.PLExpression{}, origin)
}

// ScopeConvertPLValue calls x.convertPLValue.
func ScopeConvertPLValue(x *StatementScope, value sqltype.Value, target sqltype.Usage) (sqltype.Value, error) {
	return x.convertPLValue(value, target)
}

// ScopePLRoutineDiagnosticIdentity calls x.plRoutineDiagnosticIdentity.
func ScopePLRoutineDiagnosticIdentity(x *StatementScope, read catalog.Read, d *catalog.Procedure) string {
	return x.plRoutineDiagnosticIdentity(read, d)
}

// ScopePLRuntimeError calls x.plRuntimeError.
func ScopePLRuntimeError(x *StatementScope, err error, read catalog.Read, d *catalog.Procedure, start parser.Position, end parser.Position, origin parser.Position, action string, expression bool) error {
	return x.plRuntimeError(err, read, d, start, end, origin, action, expression)
}

func ScopeRotatePLTransaction(x *StatementScope, commit, chain bool) error {
	return x.rotatePLTransaction(commit, chain)
}

// PLSite evaluates expression sites of one frame as a running body does, with
// the retained analyses of its routine.
type PLSite struct {
	host  *plHost
	frame *proc.PLFrame
}

// NewPLSite enters a routine invocation over f. d may be nil.
func NewPLSite(x *StatementScope, d *catalog.Procedure, f *proc.PLFrame, trigger uint32, read catalog.Read) *PLSite {
	h := x.newPLRun(d, f, read).Host.(*plHost)
	h.trigger = trigger
	h.EnterRoutine()
	return &PLSite{host: h, frame: f}
}

// Leave ends the invocation.
func (p *PLSite) Leave() { p.host.LeaveRoutine() }

// Evaluate evaluates statement through its retained analysis.
func (p *PLSite) Evaluate(statement *parser.Select, action string) (sqltype.Value, error) {
	value, _, err := p.host.Evaluate(p.frame, statement, proc.PLOrigin{Action: action})
	return value, err
}

// Retained returns the retained expression and whether it needs no statement.
func (p *PLSite) Retained(statement *parser.Select) (expr.Expr, bool) {
	t := p.host.templates.templates[statement]
	if t == nil {
		return nil, false
	}
	return t.expression, t.direct
}

// Analysis identifies the retained analysis of statement.
func (p *PLSite) Analysis(statement *parser.Select) *plTemplate {
	return p.host.templates.templates[statement]
}

// RequireStatement makes a retained expression use the statement path.
func (p *PLSite) RequireStatement(statement *parser.Select) {
	t := *p.host.templates.templates[statement]
	t.direct = false
	p.host.templates.templates[statement] = &t
}

// Fill returns the retained expression over the frame's current values.
func (p *PLSite) Fill(statement *parser.Select) (expr.Expr, error) {
	return p.host.templates.templates[statement].fill(p.frame, nil)
}

// Bind analyzes statement afresh over the frame's current values.
func (p *PLSite) Bind(statement *parser.Select) (expr.Expr, error) {
	s := p.host.s
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return nil, err
	}
	b, err := analyze.DescribePL(s.executionContext(), e.AnalysisHost(s.Op), statement, AuthorityOf(auth), ids.ObjectRef{}, s.Input, nil, p.frame, nil)
	if err != nil {
		return nil, err
	}
	return b.Query.Root.(*plan.ProjectNode).Expressions[0], nil
}

// SameTemplates reports whether both invocations share their retained analyses.
func (p *PLSite) SameTemplates(other *PLSite) bool {
	return p.host.templates != nil && p.host.templates == other.host.templates
}

// SessionRetainsPLTemplates reports whether the session holds any.
func SessionRetainsPLTemplates(s *session.Session) bool {
	for _, retained := range PayloadOf(s).sqlRoutines {
		if retained.plTemplates != nil {
			return true
		}
	}
	return false
}

// SetScopeContext replaces the statement's execution context.
func SetScopeContext(x *StatementScope, ctx context.Context) { x.run.invocation = ctx }
