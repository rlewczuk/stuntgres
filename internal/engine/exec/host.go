package exec

import (
	"context"
	"time"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// FunctionStats is one admitted routine's timing scope. End must run before
// leaving the body, including when the body fails.
type FunctionStats interface {
	End(completed bool)
}

// environmentHost is the Environment capability: read where the runtime reads
// them today, because a held cursor detaches the host between fetches.
type environmentHost interface {
	Context() context.Context
	Environments() (sqltype.InputEnvironment, sqltype.OutputEnvironment)
	// CaptureParallelEvaluation captures immutable facts before support can
	// replace lexical scratch. Each factory call owns fresh mutable caches.
	CaptureParallelEvaluation() func() *EvaluationCapture
	StatementStart() time.Time
	// CTEInvocation is the innermost data-modifying CTE owner of the statement.
	CTEInvocation() *CTEInvocation
	// OpenNamedRelation resolves current invocation data, never retained rows.
	OpenNamedRelation(name string, schema plan.QuerySchema) (*Source, error)
}

// queryRowLockHost is the Row locks capability: lock waits and current row
// versions at grant time.
type queryRowLockHost interface {
	AcquireQueryRow(leaf Leaf, row storage.RowVersion, mark plan.RowMark) (bool, error)
	LatestQueryRow(leaf Leaf, candidate storage.RowVersion, hint int, mark plan.RowMark) (storage.RowVersion, bool, error)
	QueryLocks() *LockContext
	// CaptureTupleXmax captures detached presentation scalars outside metadata
	// locks, readmitting the exact canonical header after manager inspection.
	CaptureTupleXmax(ref ids.ObjectRef, rows []storage.RowVersion) ([]uint32, error)
}

// foreignHost is the Foreign owner capability: release the replacement read
// lock before external I/O; enlist the statement's foreign transaction
// participant.
type foreignHost interface {
	ReleaseReplacementRead()
	TouchForeignScan(ctx context.Context, source *ForeignQuerySource) error
	EnlistForeign(ctx context.Context, source *ForeignQuerySource, request *catalog.ForeignRequest, writing bool) (catalog.ForeignTransaction, error)
	ForeignCharacteristics() (*catalog.ForeignTransactionCharacteristics, error)
	AsyncAppendEnabled() bool
	AdmittedPlannerMethods() settings.PlannerMethods
}

// statisticsCaptureHost is the Statistics capability: capture once at a reached
// search; row events touch only owner-local state.
type statisticsCaptureHost interface {
	CaptureIndexAccess(ids.ObjectRef) statistics.IndexAccess
	CaptureRelationAccess(ids.ObjectRef) statistics.RelationAccess
}

// routineAdmissionHost is the Admission capability: the statement's routine
// admission authority and its original dependency manifest. Reads
// statement-owned fields only; fails once the statement has finished.
type routineAdmissionHost interface {
	RoutineAdmission() (RoutineAccess, []catalog.ExpressionDependency, error)
	RoutineInvocationAuthority() (access.View, error)
	EnterNativeRoutine(*catalog.Procedure) (sqltype.RoutineBodyToken, error)
	BeginFunctionStats(ref ids.ObjectRef, procedure *catalog.Procedure, planning bool) FunctionStats
	// EnterNativeRoutineConfiguration borrows the actual SAVE journal without
	// entering the native subject; the caller already admitted the routine.
	EnterNativeRoutineConfiguration(*catalog.Procedure) (func(error) error, error)
	EnterNativeAggregateSupport(*catalog.Procedure, *catalog.Procedure) (sqltype.RoutineBodyToken, error)
	EnterTypeIOCallback(catalog.TypeIOCallback) (sqltype.RoutineBodyToken, error)
	EnterEncodingConversionCallback(catalog.EncodingConversionCallback) (sqltype.RoutineBodyToken, error)
}

// routineInitializationHost creates, validates, initializes and seals routine
// initialization state for each invocation site.
type routineInitializationHost interface {
	EnterDirectRoutine(*catalog.Procedure, ids.ObjectRef) (sqltype.RoutineBodyToken, error)
	InitializeDirectRoutine(RoutineInitialization, DirectRoutineInitializationSite) error
	ValidateDirectRoutineInitialization(RoutineInitialization, DirectRoutineInitializationSite) error
	EnterGroupingCallback(catalog.GroupingRoutineCallback) (sqltype.RoutineBodyToken, error)
	EnterIndexSupportCallback(catalog.IndexRoutineCallback) (sqltype.RoutineBodyToken, error)
	NewRoutineInitialization() (RoutineInitialization, error)
	DefaultRoutineInitialization(DefaultInitializationSource, bool) (RoutineInitialization, error)
	NativeBodyRoutineInitialization(RoutineInitializationCall, RoutineInitializationPhase) (RoutineInitialization, error)
	InitializeRoutineCall(RoutineInitialization, RoutineInitializationSite, authorization.PrincipalRef) error
	ValidateRoutineInitialization(RoutineInitialization, RoutineInitializationSite) (authorization.PrincipalRef, error)
	ValidateRoutineInitializationOwner(RoutineInitialization, catalog.Read) error
	SealRoutineInitialization(RoutineInitialization, catalog.Read) (ClosedRoutineInitialization, error)
}

// sequenceHost is the Sequences capability: acquires the sequence lock, then
// reads the generator under Engine.mu.
type sequenceHost interface {
	CompletePGSequence(ctx context.Context, ref ids.ObjectRef, row []sqltype.Value) error
}

// functionRuntimeHost is the function runtime capability. Host-backed function
// nodes assert FunctionHost() to their declared Runtime and report their own
// detached error. Executor-owned runtimes, including Sequence, retain executor
// entry points; installed contrib evaluators assert their family's Runtime,
// declared beside them, on the live host. Runtime bodies take Engine.mu, read
// session state or have side effects (advisory locks, XID assignment, sequence
// calls, notices).
type functionRuntimeHost interface {
	// FunctionHost returns the value host-backed function nodes assert to
	// their declared Runtime: a pointer conversion, never an allocation or
	// nil. Detached expr.Context.FunctionHost lookup returns nil instead.
	FunctionHost() any
	// functions.SequenceRuntime
	Sequence(request functions.SequenceRequest) (int64, error)
	// expr.Context: session generators, conversion procedure, regex cache
	FunctionArrayRandomHolder() (expr.RandomHolder, error)
	FunctionRandomHolder() (expr.RandomHolder, error)
	FunctionUUIDReady() error
	FunctionUUIDTime() int64
	FunctionUUIDV1(multicast bool) ([16]byte, error)
	FunctionBinaryConversion(source, destination int) (*sqltype.EncodingConversionHandler, error)
	FunctionRegexExecution() *sqltype.PGRegexExecution
}

// routineInvocationHost invokes SQL routine bodies (plan.Runtime).
type routineInvocationHost interface {
	// plan.Runtime
	InvokeSQLRoutine(
		d *catalog.Procedure,
		frame *proc.Frame,
		resultUsage sqltype.Usage,
		inputCollation sqltype.CollationRef,
		assignmentPlanning, constantPlanning bool,
		accepted *AcceptedDefaultInvocation,
		initialized RoutineInitializationCall,
	) (sqltype.Value, error)
	InvokeSQLRoutineSet(
		d *catalog.Procedure,
		frame *proc.Frame,
		resultUsage sqltype.Usage,
		inputCollation sqltype.CollationRef,
		assignmentPlanning, constantPlanning bool,
		initialized RoutineInitializationCall,
	) ([]sqltype.Value, error)
}

// presentationHost is the statement's presentation capability.
type presentationHost interface {
	// Presentation is the statement's formatter set: a pointer conversion,
	// never an allocation or nil.
	Presentation() PresentationFormatters
}

// Host is everything the query runtime reaches above its own layer. Every
// method is called without Engine.mu held; none returns an engine struct.
// Runtime records store the host once (never per row); a detached record holds
// an untyped nil host.
type Host interface {
	environmentHost
	queryRowLockHost
	foreignHost
	statisticsCaptureHost
	routineAdmissionHost
	routineInitializationHost
	sequenceHost
	functionRuntimeHost
	routineInvocationHost
	presentationHost
}

// PresentationFormatters are the nine sqltype output formatters. Each call
// reads the statement's comment/deparse snapshot; without a host, output uses
// DetachedPresentation.
type PresentationFormatters interface {
	sqltype.RegclassFormatter
	sqltype.RegtypeFormatter
	sqltype.RegprocFormatter
	sqltype.RegroleFormatter
	sqltype.OperatorFormatter
	sqltype.RegcollationFormatter
	sqltype.RegnamespaceFormatter
	sqltype.RegTSFormatter
	sqltype.ACLItemFormatter
}

// EvaluationCapture closes outside-gate expression input and presentation.
// One evaluator and its synchronous derived frames own each instance.
type EvaluationCapture struct {
	Input        sqltype.InputEnvironment
	Output       sqltype.OutputEnvironment
	Routines     ClosedRoutineInitialization // Immutable exact-source proof; no live observer or session.
	Presentation PresentationFormatters
	// FlushDiagnostics is called once by the coordinator after workers join,
	// including failure/cancellation. Derived states never flush their owner.
	FlushDiagnostics func()
}
