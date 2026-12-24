package core

import (
	"context"
	"sync"
	"time"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// snapshotState is the statement's current snapshot and its export bookkeeping.
type snapshotState struct {
	current          *sqltype.Snapshot
	frontier         ids.CommitSeq
	maintenancePhase bool // Active for expressions, not advertised.
	exportRootDemand bool
	exportCapture    *exportedSnapshot
	target           visibility.Root
	targets          map[ids.ObjectAddress]visibility.Root
	targetAdmission  bool // Actual snapshotPhase command, not CTE bookkeeping.
}

type statementStatsState struct {
	batchSpan   parser.StatementSpan
	frame       *statementStatsFrame
	parent      *statementStatsFrame // Borrowed only during active lexical nesting.
	depth       int
	utilityBody bool // Current typed utility execution, excluding command-end transaction cleanup.
	source      string
	offset      int
	spans       []statementStatsSpan
	completions []*statementStatsFrame
	move        statementStatsMove
}

type autoExplainState struct {
	frame       *autoExplainFrame
	family      *bool
	completions []*autoExplainFrame
	statement   parser.Statement
}

// commandState is the command scratch: the target, sources and lock context of
// the command the scope executes now. A rule action, a data-modifying CTE and a
// SQL routine body install their own value and restore the caller's. Data only.
type commandState struct {
	StatementMutation
	QuerySources       []exec.Leaf
	QueryLockAdmission analyze.LockAdmission
	QueryLockContext   *exec.LockContext
	ruleAction         RuleActionScope
	FoldCaptures       *exec.FoldCaptureCandidate // sealed before executor/source publication
	rlsCommand         *admittedCommand           // Active original logical command, lexical scratch.
}

// newCommandState is the command scratch of a freshly bound command: the
// mutation m retargeted at the bound physical relation, with no insert state,
// lock context, rule action or fold captures.
func newCommandState(
	m StatementMutation,
	ref ids.ObjectRef,
	descriptor catalog.Descriptor,
	relation *storage.Relation,
	write *view.Write,
	sources []exec.Leaf,
) commandState {
	m.LockedRef, m.LockedDescriptor, m.LockedStorage = ref, descriptor, relation
	m.ViewWrite = write
	m.InsertConflict, m.InsertReturning, m.PartitionInsert = nil, nil, nil
	return commandState{StatementMutation: m, QuerySources: sources}
}

// lexicalState is the lexical state of the statement scope: everything a nested
// SQL routine activation replaces for the body it runs and restores afterwards
// (ActivateSQLRoutine). Data only: it declares no methods.
type lexicalState struct {
	commandState
	snap           snapshotState
	mutations      []StatementMutation
	ActiveMutation int
	cteInvocation  *exec.CTEInvocation
	stmtStats      statementStatsState
	autoExp        autoExplainState
	PlannerMethods settings.PlannerMethods // Immutable effective statement admission.
	admitted       parser.Statement        // Utility that passed utilityEligibility; not checked again after its event triggers.
	rlsDataRefs    []ids.ObjectRef         // Complete prepared physical union before the first snapshot.
	authority      *exec.Authority
	// Borrowed only during this statement's admission/execution. Admission
	// refreshes this coherent snapshot serially before publishing parallel reads;
	// it is neither prepared-plan state nor a cached permission decision.
	RoutineAuth        AuthorizationView
	View               *visibility.View
	Completed          bool
	sessionCompleted   bool // A successful session utility; Finish merges its stage only when a routine it ran changed the catalog or roles, not for rows alone.
	OwnWrites          map[ids.ObjectAddress][]storage.RowVersion
	OwnDeletes         map[ids.ObjectAddress]*visibility.PrivateDeletes
	Expected           *Description
	admissionWaited    bool
	Input              sqltype.InputEnvironment
	Output             sqltype.OutputEnvironment
	initialParameters  []sqltype.Usage
	largeObjectRead    catalog.Read // Immutable active-query READ view, saved/restored by SQL body activation.
	largeObjectOpening catalog.Read // Descriptor-only active frontier, including stable isolation base.
	Identity           exec.IdentitySnapshot
	// Feature state lives in slots. Groups that every statement writes are
	// values. A pointer slot xSlot stays nil until its first write through
	// x(); reads use xOrZero(), which never allocates, so nil means all zero.
	// Only the SQL routine scratch swaps slot pointers (protocol,
	// presentation); nothing else resets a slot to nil. Statement slots on
	// StatementScope are typed.
	Inquiry          inquirySnapshot
	prepared         preparedRebind
	sqlRoutine       *sqlRoutineDemand
	Inheritance      inheritanceScope
	protocolSlot     *protocolScope
	presentationSlot *presentationCaches
	truncateSlot     *dml.TruncateScope
	MaterializedSlot *view.MaterializedRefreshScope // Lexical admission; routine activation restores exact identity.
}

// pendingState is the pending state of the statement scope: the unpublished
// effects, other than rows, that a PL/pgSQL exception checkpoint saves
// (checkpointPending), a rollback to it restores and a PL transaction segment
// boundary clears. Data only: it declares no methods.
type pendingState struct {
	journal               session.StatementJournal // used only through the accessors in statement_catalog.go
	CatalogAuthority      *session.CatalogAuthority
	ProjectedRoots        bool                          // Stage owns complete private roots, not append-only suffixes.
	alterNames            map[ids.NameKey]ids.ObjectRef // Phased ALTER claims acquired only at Finish.
	multiEvents           []lock.MultiEvent
	commit                session.CommitEffects
	afterTriggers         *afterTriggerState
	consumedDrops         map[*table.DropPreparation]struct{}
	ForeignKeysSlot       *table.ForeignKeyCreation
	foreignKeyActionsSlot *dml.ForeignKeyActionScope
	indexesSlot           *index.Scope
}

// commandReceipts is what the statement's commands were admitted to run and
// what the sepgsql simulation observed for them. It ends with the statement
// or PL transaction segment; the two completion counters never rewind.
type commandReceipts struct {
	routinePrograms                 []commandRoutineProgram                        // Consumed command graphs; same admission lease as exec.Authority.
	checkPrograms                   map[*catalog.Relation]exec.CheckProgram        // Lazy ordinary CHECK preparation; shared by borrowed evaluations.
	sepgsqlObservations             []access.SepgsqlObservation                    // Actual command phases only; never persistent program grants.
	sepgsqlRetirements              map[ids.ObjectAddress]sepgsqlRetirementReceipt // Completed command-owned semantic DROP decisions only.
	routineInitializationOwners     map[exec.RoutineInitialization]*restoreInitializationOrigin
	routineInitializations          map[exec.RoutineInitializationCall]routineInitializationReceipt
	defaultInitializations          map[exec.DefaultInitializationSource]exec.RoutineInitialization
	nativeBodyInitializations       map[nativeBodyInitializationSource]exec.RoutineInitialization
	directRoutineInitializations    map[exec.DirectRoutineInitializationCall]uint64
	routineInitializationCompletion uint64
	retirementCompletion            uint64
}

// reset drops everything but the completion counters.
func (r *commandReceipts) reset() {
	r.routinePrograms = nil
	r.checkPrograms = nil
	r.sepgsqlObservations = nil
	r.sepgsqlRetirements = nil
	r.routineInitializationOwners = nil
	r.routineInitializations = nil
	r.defaultInitializations = nil
	r.nativeBodyInitializations = nil
	r.directRoutineInitializations = nil
}

// triggerInvocation is the trigger invocation bookkeeping of a statement:
// command event ownership and the active trigger ancestry. It is invocation
// state: never part of the lexical state and never rewound by a checkpoint.
type triggerInvocation struct {
	effectCommand, effectSerial uint64              // admission-private command event ownership; never rewound
	deferProducers              bool                // Lexical eager-CTE materialization boundary.
	deferredCommand             uint64              // Nested routine queries never borrow that boundary.
	depth                       int                 // Actual user/RI invocations, independent of routine safety depth.
	constraints                 []ids.ObjectAddress // Call-owned LIFO ancestry; never checkpointed as transaction state.
	namedRelations              []namedRelation     // Balanced one-function invocation namespace, not command scratch.
}

// routineInvocation is the routine invocation state of a statement: how deep
// it is inside SQL routine bodies and which PL/pgSQL frame is live. The code
// that enters a routine sets it and restores it; it is never part of the
// lexical state and never checkpointed.
type routineInvocation struct {
	depth           int             // Root invocation owner; never saved/reset as lexical scratch.
	atomic          bool            // Captured command context, then defer-scoped active invocation barriers.
	initialExtended bool            // Block-free protocol admission; unchanged by nested execution.
	sqlExecute      bool            // SQL EXECUTE runs the command, as a function would.
	noticeStream    bool            // Top-level DO body: RAISE publishes its final notices at once.
	loops           *plQueryRows    // Borrowed active adapters; not a named portal registry.
	portal          *protocolPortal // Current CALL/DO portal survives its own internal boundaries.
	live            *routineLive
	expression      *plExpressionLive
}

// statementOutcome is how the statement and its protocol message end: what
// Finish settles and reports. It is written by the statement's own control
// flow, never saved as lexical state and never checkpointed.
type statementOutcome struct {
	message       bool
	messageEnded  bool
	messageResult error
	result        error
	worked        bool
	published     bool // Finish installed the effects: a later failure cannot discard them.
	control       controlOutcome
	statsIdle     bool // Command admitted before any transaction owner.
	statsCommand  bool // Once-only control/pre-owner completion authority.
	topLevel      bool // Admitted client statement: its error is PostgreSQL's top-level ERROR.
}

// rowSecurityAdmission is the row-level-security admission state of a
// statement: the policy expansion path and the admitted policy programs.
type rowSecurityAdmission struct {
	active      []ids.ObjectAddress   // Active policy expansion path, not an occurrence cache.
	programs    []*rowSecurityProgram // Owns runtime plus original selected admission identities.
	depth       int                   // Whole target/source admission, including recursive policies.
	importWaits uint64                // Scope-monotonic actual policy-source waits, never row work.
}

// progressViews are the pg_stat_progress_* entries this statement owns.
type progressViews struct {
	copying   *copyProgress // Finish-owned COPY lifetime, before transaction publication.
	indexing  *indexProgress
	analyzing *AnalyzeProgress
}

// executionContexts are the contexts derived from the operation's context for
// the running command: the aggregate gate, the context of the invocation
// scoped under it, and the COPY input projection retired at Finish.
type executionContexts struct {
	gateOnce        sync.Once
	gate            chan struct{}
	invocation      context.Context // Scoped under run.gate; inherited by nested commands.
	copyInputRaw    context.Context // Only actual session-owned standard effective children.
	copyInputActive context.Context // Invocation-private projection, retired at Finish.
}

// StatementScope serializes one session's statement, from parsing through Finish.
// Its members are grouped by lifetime (commandState, lexicalState, pendingState)
// and by concern (components); see the package README, section Statement scope
// layout.
// Binding uses current resolution metadata; data consumers explicitly acquire a
// policy-selected committed view. Writes stage effects here, never in storage.
type StatementScope struct {
	lexicalState
	pendingState
	explain                   *explainExecution
	explainAdmission          *explainAdmission
	run                       executionContexts
	self                      *StatementScope
	statsFunction             *statsFunctionFrame
	autoExplainNoticeContexts map[int]sqlstate.Error
	statsPopulation           statistics.Ledger
	Owner                     *session.TransactionOwner
	Op                        *session.Operation
	RowSecurity               bool // Immutable effective setting for this admitted statement.
	rls                       rowSecurityAdmission
	catalogKeep               *catalogrt.KeepQuery // Current occurrence-owned root during metadata admission or SELECT capture.
	Stage                     WriteStage
	logicalRelations          logicalRelationCache
	Finished                  bool
	ReplacementRead           bool
	progress                  progressViews
	outcome                   statementOutcome
	LockTicket                *lock.Ticket
	tupleAdmissions           map[tupleIdentity]lock.Resource
	TxRef                     ids.TxRef
	CommandID                 ids.CommandID
	activityCommand           ids.CommandIdentity // Top-level publication, never nested lexical scratch.
	implicit                  bool
	receipts                  commandReceipts
	statementStart            time.Time
	transactionStart          time.Time
	lease                     session.StatementLease // identity for session-layer state; never copied on purpose
	triggers                  triggerInvocation
	invocation                routineInvocation
	foreignConstructions      map[ids.ObjectAddress]*ForeignConstruction // Statement-owned, never lexical routine scratch.
	EventCommand              *EventCommand                              // Borrowed lexical boundary; never publication authority.
	ForeignKeyActionAuth      *AuthorizationView
	actionOwnEvent            bool // Inside an action, but under no actor: see ownEventQueuer.
	Domains                   domainScope
	viewCreationSlot          *view.CreationScope
	partitionsSlot            *partition.Scope
	foreignTablesSlot         *foreignTableScope
}

// DropConsumed reports whether prepared has already been consumed by this statement.
func (s *StatementScope) DropConsumed(prepared *table.DropPreparation) bool {
	if s == nil || prepared == nil {
		return false
	}
	_, ok := s.consumedDrops[prepared]
	return ok
}

// MarkDropConsumed records prepared as consumed by this statement.
func (s *StatementScope) MarkDropConsumed(prepared *table.DropPreparation) {
	if s == nil || prepared == nil {
		return
	}
	if s.consumedDrops == nil {
		s.consumedDrops = make(map[*table.DropPreparation]struct{})
	}
	s.consumedDrops[prepared] = struct{}{}
}

type WriteStage struct {
	self           *WriteStage
	scope          *StatementScope
	Rows           map[ids.ObjectAddress][]storage.RowVersion
	Deletes        map[ids.ObjectAddress]*visibility.PrivateDeletes
	Stats          statistics.Ledger
	DiscardedHeaps []session.HeapDiscard
	Replacing      bool // Rows replace complete private roots instead of appending.
}
