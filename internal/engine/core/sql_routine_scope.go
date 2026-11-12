package core

import (
	"maps"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// This is a native active-body safety bound, not PostgreSQL's byte-valued
// max_stack_depth setting. Mutual and direct calls borrow the same root owner.
const maxSQLRoutineDepth = 128

func (s *StatementScope) enterSQLRoutine() error {
	if s.activeSQLRoutineDepth >= maxSQLRoutineDepth {
		return sqlstate.New("54001", "stack depth limit exceeded")
	}
	s.activeSQLRoutineDepth++
	return nil
}

func (s *StatementScope) leaveSQLRoutine() {
	s.activeSQLRoutineDepth--
}

// SQL routines use the existing rule-command activation convention: one actual
// StatementScope/WriteStage/Finish and private query/admission/presentation scratch.
// This deliberately excludes effects, constraint queues and completion programs.
// The live replacement reservation is root owner state, not lexical scratch;
// existing waits/providers alone release/reacquire it and Finish sees its real flag.
// TRUNCATE's admitted manifest is command-local: nested commands start fresh
// and restore the suspended caller's manifest, never append to an earlier one.
// It is balanced on every nested success/error/cancellation, never concurrent.
type sqlRoutineScratch struct {
	txRef                     ids.TxRef
	statementStats            *statementStatsFrame
	statementStatsParent      *statementStatsFrame
	statementStatsDepth       int
	statementStatsUtilityBody bool
	statementStatsSource      string
	statementStatsOffset      int
	statementStatsSpans       []statementStatsSpan
	statementStatsCompletions []*statementStatsFrame
	statementStatsMove        statementStatsMove
	autoExplain               *autoExplainFrame
	autoExplainFamily         *bool
	autoExplainCompletions    []*autoExplainFrame
	autoExplainStatement      parser.Statement
	currentSnapshot           *sqltype.Snapshot
	snapshotFrontier          ids.CommitSeq
	exportCapture             *exportedSnapshot
	exportRootDemand          bool
	snapshotTarget            visibility.Root
	snapshotTargets           map[ids.ObjectAddress]visibility.Root
	snapshotTargetAdmission   bool
	command                   ruleCommandScratch
	mutations                 []StatementMutation
	activeMutation            int
	cteInvocation             *exec.CTEInvocation
	activeViews               []ids.ObjectAddress
	inheritance               inheritanceScope
	materialized              *view.MaterializedRefreshScope
	truncate                  *dml.TruncateScope
	largeObjectRead           catalog.Read
	largeObjectOpening        catalog.Read
	authority                 *exec.Authority
	routineAuth               AuthorizationView
	routineDependencies       []catalog.ExpressionDependency
	expected                  *Description
	prepared                  preparedRebind
	admissionWaited           bool
	sqlRoutine                sqlRoutineDemand
	inquiry                   inquirySnapshot
	initialParameters         []sqltype.Usage
	protocol                  *protocolScope // Swapped as a unit: a nested body starts with no protocol slot.
	input                     sqltype.InputEnvironment
	output                    sqltype.OutputEnvironment
	methods                   plan.PlannerMethods
	view, partitionView       *visibility.View
	rlsDataRefs               []ids.ObjectRef // Same lexical snapshot owner as view; not a global source cache.
	ownWrites                 map[ids.ObjectAddress][]storage.RowVersion
	ownDeletes                map[ids.ObjectAddress]*visibility.PrivateDeletes
	domainEvaluation          *exec.Context
	domainInputCatalog        catalog.Read
	foreignOwner              *exec.ForeignScanOwner
	foreignCursor             *sqlCursor
	presentation              *presentationCaches // Swapped as a unit: a nested body starts with empty caches.
	identity                  exec.IdentitySnapshot
	completed                 bool // Nested utility outcome, not root row publication.
	sessionCompleted          bool
}

func (s *StatementScope) sqlRoutineScratch() sqlRoutineScratch {
	return sqlRoutineScratch{
		txRef:          s.TxRef,
		statementStats: s.statementStats, statementStatsDepth: s.statementStatsDepth, statementStatsSource: s.statementStatsSource,
		statementStatsParent:      s.statementStatsParent,
		statementStatsUtilityBody: s.statementStatsUtilityBody,
		statementStatsOffset:      s.statementStatsOffset,
		statementStatsSpans:       s.statementStatsSpans,
		statementStatsCompletions: s.statementStatsCompletions,
		statementStatsMove:        s.statementStatsMove,
		autoExplain:               s.autoExplain, autoExplainFamily: s.autoExplainFamily, autoExplainCompletions: s.autoExplainCompletions,
		autoExplainStatement: s.autoExplainStatement,
		currentSnapshot:      s.currentSnapshot, snapshotFrontier: s.snapshotFrontier,
		exportCapture: s.exportCapture, exportRootDemand: s.exportRootDemand,
		snapshotTarget: s.snapshotTarget, snapshotTargets: s.snapshotTargets, snapshotTargetAdmission: s.snapshotTargetAdmission,
		command: s.ruleScratch(), mutations: s.mutations, activeMutation: s.ActiveMutation, cteInvocation: s.cteInvocation,
		activeViews: s.ViewCreationOrZero().Active, inheritance: s.Inheritance,
		materialized: s.MaterializedSlot,
		truncate:     s.truncateSlot,
		authority:    s.authority, routineAuth: s.RoutineAuth, expected: s.Expected,
		routineDependencies: s.RoutineDependencies,
		prepared:            s.prepared, admissionWaited: s.admissionWaited,
		initialParameters: s.initialParameters, input: s.Input, output: s.Output,
		methods:    s.PlannerMethods,
		sqlRoutine: s.sqlRoutine, inquiry: s.Inquiry,
		protocol: s.protocolSlot,
		view:     s.View, partitionView: s.PartitionsOrZero().ValidationView, ownWrites: s.OwnWrites, ownDeletes: s.OwnDeletes,
		domainEvaluation: s.Domains.evaluation, domainInputCatalog: s.Domains.InputCatalog, foreignOwner: s.foreignTablesOrZero().owner, foreignCursor: s.foreignTablesOrZero().cursor,
		presentation: s.presentationSlot, identity: s.Identity,
		largeObjectRead:    s.largeObjectRead,
		largeObjectOpening: s.largeObjectOpening,
		rlsDataRefs:        s.rlsDataRefs,
		completed:          s.Completed, sessionCompleted: s.sessionCompleted,
	}
}
func (s *StatementScope) installSQLRoutineScratch(c sqlRoutineScratch) {
	s.installRuleScratch(c.command)
	s.statementStats, s.statementStatsDepth, s.statementStatsSource = c.statementStats, c.statementStatsDepth, c.statementStatsSource
	s.statementStatsParent = c.statementStatsParent
	s.statementStatsUtilityBody = c.statementStatsUtilityBody
	s.statementStatsOffset = c.statementStatsOffset
	s.statementStatsSpans = c.statementStatsSpans
	s.statementStatsCompletions = c.statementStatsCompletions
	s.statementStatsMove = c.statementStatsMove
	s.autoExplain, s.autoExplainFamily, s.autoExplainCompletions = c.autoExplain, c.autoExplainFamily, c.autoExplainCompletions
	s.autoExplainStatement = c.autoExplainStatement
	s.currentSnapshot, s.snapshotFrontier = c.currentSnapshot, c.snapshotFrontier
	s.exportCapture, s.exportRootDemand = c.exportCapture, c.exportRootDemand
	s.snapshotTarget, s.snapshotTargets, s.snapshotTargetAdmission = c.snapshotTarget, c.snapshotTargets, c.snapshotTargetAdmission
	s.mutations, s.ActiveMutation, s.cteInvocation = c.mutations, c.activeMutation, c.cteInvocation
	s.setActiveViews(c.activeViews)
	s.Inheritance = c.inheritance
	s.MaterializedSlot = c.materialized
	s.truncateSlot = c.truncate
	s.authority, s.RoutineAuth, s.Expected = c.authority, c.routineAuth, c.expected
	s.RoutineDependencies = c.routineDependencies
	s.prepared, s.admissionWaited = c.prepared, c.admissionWaited
	s.initialParameters, s.sqlRoutine, s.Inquiry = c.initialParameters, c.sqlRoutine, c.inquiry
	s.protocolSlot = c.protocol
	s.Input, s.Output = c.input, c.output
	s.PlannerMethods = c.methods
	s.View = c.view
	s.setPartitionValidationView(c.partitionView)
	s.OwnWrites, s.OwnDeletes = c.ownWrites, c.ownDeletes
	s.Domains.evaluation, s.Domains.InputCatalog = c.domainEvaluation, c.domainInputCatalog
	s.setForeignLexical(c.foreignOwner, c.foreignCursor)
	s.presentationSlot, s.Identity = c.presentation, c.identity
	s.largeObjectRead = c.largeObjectRead
	s.largeObjectOpening = c.largeObjectOpening
	s.rlsDataRefs = c.rlsDataRefs
	s.Completed, s.sessionCompleted = c.completed, c.sessionCompleted
}

// ActivateSQLRoutine borrows the statement journal with fresh lexical command
// scratch. The caller must invoke the returned restoration exactly once.
func (s *StatementScope) ActivateSQLRoutine(inputs []sqltype.Usage, largeObjectRead catalog.Read) func(error) error {
	saved := s.sqlRoutineScratch()
	// Preserve the live operation's presentation/time policy, but create fresh
	// provider/capture/query state. The parameter frame itself is proc-owned.
	ownWrites := saved.ownWrites
	policy := saved.sqlRoutine.policy
	if policy.readOnly {
		ownWrites = policy.writes
	}
	if !policy.readOnly && s.ProjectedRoots {
		// Projection/TRUNCATE replaced the complete private frontier. Missing
		// entries mean removed rows, not an empty append-only suffix.
		ownWrites = maps.Clone(s.Stage.Rows)
	} else if !policy.readOnly && len(s.Stage.Rows) != 0 {
		ownWrites = maps.Clone(ownWrites)
		if ownWrites == nil {
			ownWrites = make(map[ids.ObjectAddress][]storage.RowVersion, len(s.Stage.Rows))
		}
		for address, rows := range s.Stage.Rows {
			ownWrites[address] = visibility.MergePrivateRows(ownWrites[address], rows, true)
		}
	}
	ownDeletes := saved.ownDeletes
	if policy.readOnly {
		ownDeletes = policy.deletes
	} else if s.ProjectedRoots {
		ownDeletes = visibility.MergeDeletions(nil, s.Stage.Deletes)
	} else {
		ownDeletes = visibility.MergeDeletions(ownDeletes, s.Stage.Deletes)
	}
	if !policy.readOnly {
		// A nested command publishes immutable own-delete facts, while the
		// enclosing statement may keep mutating its unpublished stage. Merge
		// already clones overlapping roots; detach only roots still borrowed
		// directly from that mutable stage, including both collision maps.
		for address, root := range s.Stage.Deletes {
			if ownDeletes[address] == root {
				ownDeletes[address] = root.Clone()
			}
		}
	}
	// Nonvolatile bodies inherit the caller's already admitted immutable
	// frontier, not the current journal after argument evaluation. VOLATILE
	// commands leave it empty for fresh command admission (including the
	// retained committed LO base under stable isolation).
	opening := catalog.Read{}
	if policy.readOnly {
		opening = saved.largeObjectOpening
	}
	child := sqlRoutineScratch{methods: saved.methods, input: saved.input, output: saved.output, initialParameters: inputs, sqlRoutine: sqlRoutineDemand{scalar: true, policy: policy}, ownWrites: ownWrites, ownDeletes: ownDeletes, largeObjectRead: largeObjectRead, largeObjectOpening: opening, exportRootDemand: saved.exportRootDemand}
	if !policy.active || policy.readOnly || s.Owner.Isolation.Stable() {
		child.currentSnapshot, child.snapshotFrontier, child.exportCapture = saved.currentSnapshot, saved.snapshotFrontier, saved.exportCapture
		child.snapshotTarget, child.snapshotTargets, child.snapshotTargetAdmission = saved.snapshotTarget, saved.snapshotTargets, saved.snapshotTargetAdmission
	}
	s.installSQLRoutineScratch(child)
	s.statementStatsDepth = saved.statementStatsDepth + 1
	s.statementStatsParent = saved.statementStats
	if s.statementStatsParent == nil {
		s.statementStatsParent = saved.statementStatsParent
	}
	s.autoExplainFamily = saved.autoExplainFamily
	s.Input.LockedDomainInput, s.Input.DomainChecks = s, s
	return func(primary error) error {
		if s.foreignTablesOrZero().owner != nil {
			// The owner retains cleanup failures even when a nested producer
			// already closed during scalar evaluation. Do not let an existing
			// primary hide that fatal cleanup at the activation boundary.
			cleanup := s.finishForeignOwner(s.foreignTablesOrZero().owner, nil)
			primary = plCleanupFailure(primary, cleanup, nil)
		}
		if s.View != nil && s.View != saved.view {
			s.View.Release()
		}
		if s.PartitionsOrZero().ValidationView != nil && s.PartitionsOrZero().ValidationView != saved.partitionView {
			s.PartitionsOrZero().ValidationView.Release()
		}
		if s.authority != nil && s.authority != saved.authority {
			s.authority.Host = nil
		}
		if saved.txRef != s.TxRef {
			saved = s.rebaseRoutineScratch(saved)
		} else if saved.currentSnapshot == nil && s.currentSnapshot != nil && s.Owner.Isolation.Stable() {
			// A lazy stable successor may acquire its first owner snapshot in
			// this child. Empty caller scratch must not hide that admitted
			// pair; RC and already-admitted callers retain their lexical cut.
			saved.currentSnapshot, saved.snapshotFrontier = s.currentSnapshot, s.snapshotFrontier
			if saved.exportRootDemand {
				saved.exportCapture = s.exportCapture
			}
		}
		s.captureStatementStatsTerminal(s.statementStats)
		childStatistics := s.statementStats
		childCompletions := s.statementStatsCompletions
		s.finishAutoExplain(primary == nil)
		s.statementStats = nil
		s.installSQLRoutineScratch(saved)
		// Scratch-only activation has no live operation/publication authority.
		// Restore its immutable frontiers normally without entering a runtime.
		if s.Op != nil && s.Op.Session != nil && s.TxRef != (ids.TxRef{}) {
			if e := s.Engine(); e != nil && !exec.InParallelOperation(s.executionContext()) {
				e.Mu.Lock()
				e.advertiseActivitySnapshotLocked(s.TxRef, s.currentSnapshot)
				e.Mu.Unlock()
			}
		}
		if policy.active && !exec.InParallelOperation(s.executionContext()) {
			// A reached SET may escape this lexical command. Restoring query
			// scratch must not restore its obsolete codecs, lookup inputs or
			// identity over the operation's current effective environment.
			cleanup := s.refreshRestrictedPresentation()
			s.Input.LockedDomainInput, s.Input.DomainChecks = saved.input.LockedDomainInput, saved.input.DomainChecks
			if primary == nil {
				primary = cleanup
			}
		}
		childStatistics.finish(primary == nil)
		for _, completed := range childCompletions {
			completed.finish(primary == nil)
		}
		return primary
	}
}

// sqlRoutineDemand is the internal SQL routine result demand of a statement.
type sqlRoutineDemand struct {
	lexical              *proc.PLFrame
	plDiagnostic         string                // Invocation-private cached PL signature; balanced with lexical scratch.
	plPlanning           bool                  // PL diagnostic provenance; cleared at the real executor handoff.
	closedParameters     bool                  // Reached dynamic USING frame, including an empty frame.
	plSimpleExpression   bool                  // Actual admitted scalar provenance at executor handoff.
	plExpressionFallback bool                  // Same checked expression site already active in this operation.
	assignment           *analyze.PLAssignment // Reached semantic-datum projection, never retained.
	assignmentPlanning   bool                  // Borrowed PL origin for a called SQL body, not its destination.
	scalar               bool                  // Internal single-row SELECT demand, never public finalization.
	plArgumentRow        bool                  // NonSTRICT bound-argument projection: one row, always SPI.
	nestedCursor         bool                  // Nested all-row cursor demand with separate open/fetch diagnostics.
	readOnlySPI          bool                  // Connectby classifies the canonical executable binding before execution.
	policy               routineCommandPolicy  // Lexical invocation policy, shared by its reached commands only.
	rows                 bool                  // Private all-row PL demand; no rewrite policy or scalar cardinality.
	plCapture            bool                  // Bounded primary SELECT capture, including after writable CTE completion.
	sourceBase           *visibility.Data      // Borrowed coherent roots for runtime-named nested sources; saved outer View owns them.
	result               sqltype.Usage
	resultPlan           proc.ResultPlan
	definition           *proc.Definition
	name                 string // Live declaration qualifier, separate from immutable body syntax.
	terminal             bool
	binding              *analyze.Binding
	plCallBinding        *analyze.Binding     // One reached winner; never a frozen SQL-body recipe.
	inputCollation       sqltype.CollationRef // Only quoted aggregate-support formal annotation.
	cursor               *parser.DeclareCursor
	cursorName           *string // nil means allocate only at actual installation; explicit empty stays distinct.
	openedCursor         *sqlCursor
	openedCursorName     string
}

// A saved lexical activation owns its views, but no authority over a successor
// transaction. Keep only invocation inputs and result policy across rotation.
func (s *StatementScope) rebaseRoutineScratch(c sqlRoutineScratch) sqlRoutineScratch {
	if c.view != nil {
		c.view.Release()
	}
	if c.partitionView != nil {
		c.partitionView.Release()
	}
	if c.authority != nil {
		c.authority.Host = nil
	}
	input, output := s.Input, s.Output
	input.TransactionStart = s.Owner.Start
	input.LockedDomainInput, input.DomainChecks = s, s
	demand := c.sqlRoutine
	demand.policy.base, demand.policy.writes, demand.policy.deletes = nil, nil, nil
	return sqlRoutineScratch{txRef: s.TxRef, input: input, output: output,
		statementStats: c.statementStats, statementStatsDepth: c.statementStatsDepth, statementStatsSource: c.statementStatsSource, statementStatsOffset: c.statementStatsOffset,
		statementStatsParent:      c.statementStatsParent,
		statementStatsUtilityBody: c.statementStatsUtilityBody,
		statementStatsCompletions: c.statementStatsCompletions,
		autoExplain:               c.autoExplain, autoExplainFamily: c.autoExplainFamily, autoExplainCompletions: c.autoExplainCompletions,
		autoExplainStatement: c.autoExplainStatement,
		statementStatsSpans:  c.statementStatsSpans,
		currentSnapshot:      s.currentSnapshot, snapshotFrontier: s.snapshotFrontier, exportCapture: s.exportCapture, exportRootDemand: s.exportRootDemand,
		snapshotTarget: s.snapshotTarget, snapshotTargets: s.snapshotTargets, snapshotTargetAdmission: s.snapshotTargetAdmission,
		initialParameters: c.initialParameters, sqlRoutine: demand, expected: c.expected,
		protocol: c.protocol, ownWrites: s.Owner.Writes, ownDeletes: s.Owner.Deletes}
}
