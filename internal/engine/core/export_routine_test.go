package core

import (
	"context"
	"reflect"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// SameSQLRoutineDemand preserves the old scratch identity comparison while
// including immutable row-plan slices. Pointer and map fields compare by
// identity, never by following their contents as reflect.DeepEqual would.
func SameSQLRoutineDemand(a, b sqlRoutineDemand) bool {
	var same func(reflect.Value, reflect.Value) bool
	same = func(a, b reflect.Value) bool {
		if a.Type().Comparable() {
			return a.Equal(b)
		}
		switch a.Kind() {
		case reflect.Map:
			return a.UnsafePointer() == b.UnsafePointer()
		case reflect.Struct:
			for i := range a.NumField() {
				if !same(a.Field(i), b.Field(i)) {
					return false
				}
			}
			return true
		case reflect.Slice:
			if a.IsNil() != b.IsNil() || a.Len() != b.Len() || a.Cap() != b.Cap() || a.Pointer() != b.Pointer() {
				return false
			}
			for i := range a.Len() {
				if !same(a.Index(i), b.Index(i)) {
					return false
				}
			}
			return true
		default:
			panic("unhandled SQL routine scratch comparison")
		}
	}
	return same(reflect.ValueOf(a), reflect.ValueOf(b))
}

// FinalizeSQLRoutineQuery calls finalizeSQLRoutineQuery.
func FinalizeSQLRoutineQuery(ctx context.Context, root plan.Node, source *exec.Source, parameters []sqltype.Value) (exec.RowResult, int, error) {
	return finalizeSQLRoutineQuery(ctx, root, source, parameters, false)
}

// MaxSQLRoutineDepth is maxSQLRoutineDepth.
const MaxSQLRoutineDepth = maxSQLRoutineDepth

// ScopeEnterSQLRoutine calls x.invocation.enter.
func ScopeEnterSQLRoutine(x *StatementScope) error {
	return x.invocation.enter()
}

// ScopeLeaveSQLRoutine calls x.invocation.leave.
func ScopeLeaveSQLRoutine(x *StatementScope) {
	x.invocation.leave()
}

// CommandRoutineProgramAdmission returns x.admission.
func CommandRoutineProgramAdmission(x *commandRoutineProgram) *exec.RoutineProgram {
	return x.admission
}

// RoutineAnalysisDescriptions returns x.descriptions.
func RoutineAnalysisDescriptions(x *sqlRoutineAnalysis) []Description { return x.descriptions }

// RoutineAnalysisPLDiagnostic returns x.plDiagnostic.
func RoutineAnalysisPLDiagnostic(x *sqlRoutineAnalysis) string { return x.plDiagnostic }

// RoutineAnalysisPLProcedure returns x.plProcedure.
func RoutineAnalysisPLProcedure(x *sqlRoutineAnalysis) *catalog.Procedure { return x.plProcedure }

// RoutineDemandLexical returns x.lexical.
func RoutineDemandLexical(x *sqlRoutineDemand) *proc.PLFrame { return x.lexical }

// RoutineDemandPLDiagnostic returns x.plDiagnostic.
func RoutineDemandPLDiagnostic(x *sqlRoutineDemand) string { return x.plDiagnostic }

// RoutineDemandPLPlanning returns x.plPlanning.
func RoutineDemandPLPlanning(x *sqlRoutineDemand) bool { return x.plPlanning }

// RoutineDemandResult returns x.result.
func RoutineDemandResult(x *sqlRoutineDemand) sqltype.Usage { return x.result }

// RoutineDemandScalar returns x.scalar.
func RoutineDemandScalar(x *sqlRoutineDemand) bool { return x.scalar }

// SetRoutineDemandLexical sets x.lexical.
func SetRoutineDemandLexical(x *sqlRoutineDemand, v *proc.PLFrame) { x.lexical = v }

// SetRoutineDemandPLDiagnostic sets x.plDiagnostic.
func SetRoutineDemandPLDiagnostic(x *sqlRoutineDemand, v string) { x.plDiagnostic = v }

func RoutineDemandClosedParameters(x *sqlRoutineDemand) bool { return x.closedParameters }

func SetRoutineDemandClosedParameters(x *sqlRoutineDemand, v bool) { x.closedParameters = v }

// SetRoutineDemandResult sets x.result.
func SetRoutineDemandResult(x *sqlRoutineDemand, v sqltype.Usage) { x.result = v }

// AdmitInquiryBody calls admitInquiryBody.
func AdmitInquiryBody(c *exec.Context, node expr.Info) error {
	return admitInquiryBody(c, node)
}

// ScopeInstallSQLRoutineScratch calls x.installSQLRoutineScratch.
func ScopeInstallSQLRoutineScratch(x *StatementScope, c sqlRoutineScratch) {
	x.installSQLRoutineScratch(c)
}

// ScopeInvokeSQLRoutine calls x.invokeSQLRoutine.
func ScopeInvokeSQLRoutine(x *StatementScope, d *catalog.Procedure, frame *proc.Frame, resultUsage sqltype.Usage, supportOwner *catalog.Procedure, inputCollation sqltype.CollationRef, assignmentPlanning bool) (sqltype.Value, error) {
	return x.invokeSQLRoutine(d, frame, resultUsage, supportOwner, inputCollation, assignmentPlanning, false, nil)
}

// ScopeSQLRoutineScratch calls x.sqlRoutineScratch.
func ScopeSQLRoutineScratch(x *StatementScope) sqlRoutineScratch {
	return x.sqlRoutineScratch()
}

// ScopeSQLRoutineLexicalScratch excludes only presentation/authority values
// deliberately recaptured by refreshRestrictedPresentation after nested SQL.
// Keep the enclosing input boundary and output formatter owners in the proof.
func ScopeSQLRoutineLexicalScratch(x *StatementScope) sqlRoutineScratch {
	c := x.sqlRoutineScratch()
	c.Input = sqltype.InputEnvironment{
		TransactionStart:  c.Input.TransactionStart,
		LockedDomainInput: c.Input.LockedDomainInput, DomainChecks: c.Input.DomainChecks,
		ExactSnapshot: c.Input.ExactSnapshot, RawBoxReplay: c.Input.RawBoxReplay,
		EnumMemberSafe: c.Input.EnumMemberSafe, FTS: c.Input.FTS, XMLInput: c.Input.XMLInput,
	}
	c.Output = sqltype.OutputEnvironment{
		Regclass: c.Output.Regclass, Regtype: c.Output.Regtype, Regproc: c.Output.Regproc,
		Regrole: c.Output.Regrole, Operator: c.Output.Operator,
		Regcollation: c.Output.Regcollation, Regnamespace: c.Output.Regnamespace, RegTS: c.Output.RegTS,
		ACLItem: c.Output.ACLItem,
	}
	c.RoutineAuth = AuthorizationView{}
	c.Identity = exec.IdentitySnapshot{}
	c.Inquiry.CurrentSchemaResult = sqltype.Value{}
	c.Inquiry.searchPathResults = [2]sqltype.Value{}
	return c
}

// InquirySearchPathResults exposes only the actor-dependent cache retained in
// routine scratch, so ownership tests can distinguish its deliberate reset.
func InquirySearchPathResults(x *inquirySnapshot) *[2]sqltype.Value {
	return &x.searchPathResults
}

// CommandRoutineProgramRi returns x.ri.
func CommandRoutineProgramRi(x *commandRoutineProgram) bool { return x.ri }

// RoutineDemandFields holds the sqlRoutineDemand fields tests set.
type RoutineDemandFields struct {
	Lexical    *proc.PLFrame
	Result     sqltype.Usage
	ResultPlan proc.ResultPlan
	Scalar     bool
}

// NewRoutineDemand builds a sqlRoutineDemand from f.
func NewRoutineDemand(f RoutineDemandFields) sqlRoutineDemand {
	return sqlRoutineDemand{lexical: f.Lexical, result: f.Result, resultPlan: f.ResultPlan, scalar: f.Scalar}
}

// ScopeAdmitSQLRoutineCommand calls the real bound-command admission owner.
func ScopeAdmitSQLRoutineCommand(s *StatementScope, d *catalog.Procedure, program *stored.RoutineProgram, index int) error {
	return s.admitSQLRoutineCommand(d, program, index)
}
func NestedTupleStatement(stmt parser.Statement) bool { return nestedTupleStatement(stmt) }

func NestedReadOnlyViolation(stmt parser.Statement) string { return nestedReadOnlyViolation(stmt) }

func ActivateNestedSource(s *StatementScope, read catalog.Read) func(error) error {
	return s.activateNestedSource(read)
}

func RoutineDemandNestedCursor(x *sqlRoutineDemand) bool { return x.nestedCursor }

func SetRoutineDemandScalar(x *sqlRoutineDemand, v bool) { x.scalar = v }

func SetRoutineDemandNestedCursor(x *sqlRoutineDemand, v bool) { x.nestedCursor = v }

// SubstituteRestoreInitializationOrigin changes only private provenance for
// rejection tests. Positive cases obtain it exclusively from RestoreStage.
func SubstituteRestoreInitializationOrigin(e, source *Engine, change string) func() {
	e.Mu.Lock()
	original := e.Import.initializationOrigin
	state := e.Catalog.State
	switch change {
	case "missing":
		e.Import.initializationOrigin = nil
	case "foreign":
		e.Import.initializationOrigin = source.Import.initializationOrigin
	case "stage_epoch":
		next := catalog.CloneState(state)
		next.SetEpoch(state.Epoch() + 1)
		e.Catalog.PublishLocked(next)
	case "copy", "epoch", "policy", "domain", "engine", "session":
		replacement := *original
		if change == "epoch" {
			replacement.epoch++
		}
		if change == "policy" {
			replacement.policy = nil
		}
		if change == "domain" {
			replacement.domain = source.Catalog.Domain
		}
		if change == "engine" {
			replacement.engine = source
		}
		if change == "session" {
			replacement.session = source.Import.initializationOrigin.session
		}
		e.Import.initializationOrigin = &replacement
	default:
		panic("unknown restore initialization rejection")
	}
	e.Mu.Unlock()
	return func() {
		e.Mu.Lock()
		e.Import.initializationOrigin = original
		if change == "stage_epoch" {
			e.Catalog.PublishLocked(state)
		}
		e.Mu.Unlock()
	}
}
