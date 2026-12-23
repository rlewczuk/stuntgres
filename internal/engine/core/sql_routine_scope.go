package core

import (
	"maps"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// This is a native active-body safety bound, not PostgreSQL's byte-valued
// max_stack_depth setting. Mutual and direct calls borrow the same root owner.
const maxSQLRoutineDepth = 128

func (r *routineInvocation) enter() error {
	if r.depth >= maxSQLRoutineDepth {
		return sqlstate.New("54001", "stack depth limit exceeded")
	}
	r.depth++
	return nil
}

func (r *routineInvocation) leave() {
	r.depth--
}

// sqlRoutineScratch saves one lexicalState value and lexical values derived from
// statement slots, plus a transaction identity compared after the body, never
// installed. SQL routines share one actual StatementScope/WriteStage/Finish.
// This deliberately excludes effects, constraint queues and completion programs.
// The live replacement reservation is root owner state, not lexical scratch;
// existing waits/providers alone release/reacquire it and Finish sees its real flag.
// TRUNCATE's admitted manifest is command-local: nested commands start fresh
// and restore the suspended caller's manifest, never append to an earlier one.
// It is balanced on every nested success/error/cancellation, never concurrent.
type sqlRoutineScratch struct {
	txRef         ids.TxRef // compared after the body, never installed
	lexicalState            // embedded: saved.Input, saved.OwnWrites, ...
	activeViews   []ids.ObjectAddress
	partitionView *visibility.View
	domains       domainRoutineLexical
	foreign       foreignRoutineLexical
}

func (s *StatementScope) sqlRoutineScratch() (c sqlRoutineScratch) {
	c.txRef = s.TxRef
	c.lexicalState = s.lexicalState
	c.activeViews = s.viewCreationSlot.SaveRoutineLexical()
	c.partitionView = s.partitionsSlot.SaveRoutineLexical()
	c.domains = s.Domains.saveRoutineLexical()
	c.foreign = s.foreignTablesSlot.saveRoutineLexical()
	return
}
func (s *StatementScope) installSQLRoutineScratch(c sqlRoutineScratch) {
	s.lexicalState = c.lexicalState
	s.restoreViewCreationLexical(c.activeViews)
	s.restorePartitionLexical(c.partitionView)
	s.Domains.restoreRoutineLexical(c.domains)
	s.restoreForeignLexical(c.foreign)
}

// sqlRoutineDemand returns the statement's SQL routine demand slot, allocating
// it on first use.
func (s *StatementScope) sqlRoutineDemand() *sqlRoutineDemand {
	if s.sqlRoutine == nil {
		s.sqlRoutine = new(sqlRoutineDemand)
	}
	return s.sqlRoutine
}

// sqlRoutineDemandOrZero reads the SQL routine demand slot; a nil slot reads
// as zero.
func (s *StatementScope) sqlRoutineDemandOrZero() sqlRoutineDemand {
	if s.sqlRoutine == nil {
		return sqlRoutineDemand{}
	}
	return *s.sqlRoutine
}

func (s *StatementScope) pushPLDiagnostic(identity string) func() {
	wasNil := s.sqlRoutine == nil
	previous := s.sqlRoutineDemandOrZero().plDiagnostic
	s.sqlRoutineDemand().plDiagnostic = identity
	return func() {
		if wasNil {
			s.sqlRoutine = nil
			return
		}
		s.sqlRoutineDemand().plDiagnostic = previous
	}
}

func (s *StatementScope) routinePrivateFrontier(saved lexicalState, policy routineCommandPolicy) (map[ids.ObjectAddress][]storage.RowVersion, map[ids.ObjectAddress]*visibility.PrivateDeletes) {
	ownWrites := saved.OwnWrites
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
	ownDeletes := saved.OwnDeletes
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
	return ownWrites, ownDeletes
}

// ActivateSQLRoutine borrows the statement journal with fresh lexical command
// scratch. The caller must invoke the returned restoration exactly once.
func (s *StatementScope) ActivateSQLRoutine(inputs []sqltype.Usage, largeObjectRead catalog.Read) func(error) error {
	saved := s.sqlRoutineScratch()
	// Preserve the live operation's presentation/time policy, but create fresh
	// provider/capture/query state. The parameter frame itself is proc-owned.
	policy := s.sqlRoutineDemandOrZero().policy
	ownWrites, ownDeletes := s.routinePrivateFrontier(saved.lexicalState, policy)
	// Nonvolatile bodies inherit the caller's already admitted immutable
	// frontier, not the current journal after argument evaluation. VOLATILE
	// commands leave it empty for fresh command admission (including the
	// retained committed LO base under stable isolation).
	opening := catalog.Read{}
	if policy.readOnly {
		opening = saved.largeObjectOpening
	}
	child := sqlRoutineScratch{
		lexicalState: lexicalState{
			PlannerMethods:     saved.PlannerMethods,
			Input:              saved.Input,
			Output:             saved.Output,
			initialParameters:  inputs,
			sqlRoutine:         &sqlRoutineDemand{scalar: true, policy: policy},
			OwnWrites:          ownWrites,
			OwnDeletes:         ownDeletes,
			largeObjectRead:    largeObjectRead,
			largeObjectOpening: opening,
			snap:               snapshotState{exportRootDemand: saved.snap.exportRootDemand},
		},
	}
	if !policy.active || policy.readOnly || s.Owner.Isolation.Stable() {
		child.snap.current, child.snap.frontier, child.snap.exportCapture = saved.snap.current, saved.snap.frontier, saved.snap.exportCapture
		child.snap.maintenancePhase = saved.snap.maintenancePhase
		child.snap.target, child.snap.targets, child.snap.targetAdmission = saved.snap.target, saved.snap.targets, saved.snap.targetAdmission
	}
	s.installSQLRoutineScratch(child)
	s.stmtStats.depth = saved.stmtStats.depth + 1
	s.stmtStats.parent = saved.stmtStats.frame
	if s.stmtStats.parent == nil {
		s.stmtStats.parent = saved.stmtStats.parent
	}
	s.autoExp.family = saved.autoExp.family
	s.Input.LockedDomainInput, s.Input.DomainChecks = s, s
	return func(primary error) error {
		if holder := s.foreignTablesSlot.takeHolder(); holder != nil {
			// The owner retains cleanup failures even when a nested producer
			// already closed during scalar evaluation. Do not let an existing
			// primary hide that fatal cleanup at the activation boundary.
			cleanup := s.finishForeignHolder(holder, nil)
			primary = plCleanupFailure(primary, cleanup, nil)
		}
		if s.View != nil && s.View != saved.View {
			s.View.Release()
		}
		s.partitionsSlot.ReleaseValidationViewIfDistinct(saved.partitionView)
		if s.authority != nil && s.authority != saved.authority {
			s.authority.Host = nil
		}
		if saved.txRef != s.TxRef {
			saved = s.rebaseRoutineScratch(saved)
		} else if saved.snap.current == nil && s.snap.current != nil && s.Owner.Isolation.Stable() {
			// A lazy stable successor may acquire its first owner snapshot in
			// this child. Empty caller scratch must not hide that admitted
			// pair; RC and already-admitted callers retain their lexical cut.
			saved.snap.current, saved.snap.frontier = s.snap.current, s.snap.frontier
			if saved.snap.exportRootDemand {
				saved.snap.exportCapture = s.snap.exportCapture
			}
		}
		s.captureStatementStatsTerminal(s.stmtStats.frame)
		childStatistics := s.stmtStats.frame
		childCompletions := s.stmtStats.completions
		s.finishAutoExplain(primary == nil)
		s.stmtStats.frame = nil
		s.installSQLRoutineScratch(saved)
		// Scratch-only activation has no live operation/publication authority.
		// Restore its immutable frontiers normally without entering a runtime.
		if !s.snap.maintenancePhase && s.Op != nil && s.Op.Session != nil && s.TxRef != (ids.TxRef{}) {
			if e := s.Engine(); e != nil && !exec.InParallelOperation(s.executionContext()) {
				e.Mu.Lock()
				e.advertiseActivitySnapshotLocked(s.TxRef, s.snap.current)
				e.Mu.Unlock()
			}
		}
		if policy.active && !exec.InParallelOperation(s.executionContext()) {
			// A reached SET may escape this lexical command. Restoring query
			// scratch must not restore its obsolete codecs, lookup inputs or
			// identity over the operation's current effective environment.
			cleanup := s.refreshRestrictedPresentation()
			s.Input.LockedDomainInput, s.Input.DomainChecks = saved.Input.LockedDomainInput, saved.Input.DomainChecks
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
	plDescribeOnly       bool                  // Descriptorless static RETURN QUERY analysis has no execution phase.
	closedParameters     bool                  // Reached dynamic USING frame, including an empty frame.
	plSimpleExpression   bool                  // Actual admitted scalar provenance at executor handoff.
	plExpressionFallback bool                  // Same checked expression site already active in this operation.
	plTemplate           *plTemplateUse        // Retained analysis of the evaluated expression site.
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
	if c.View != nil {
		c.View.Release()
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
	var demand *sqlRoutineDemand
	if c.sqlRoutine != nil {
		cloned := *c.sqlRoutine
		cloned.policy.base, cloned.policy.writes, cloned.policy.deletes = nil, nil, nil
		demand = &cloned
	}
	return sqlRoutineScratch{
		txRef: s.TxRef,
		lexicalState: lexicalState{
			Input:  input,
			Output: output,
			stmtStats: statementStatsState{
				frame:       c.stmtStats.frame,
				parent:      c.stmtStats.parent,
				depth:       c.stmtStats.depth,
				utilityBody: c.stmtStats.utilityBody,
				source:      c.stmtStats.source,
				offset:      c.stmtStats.offset,
				spans:       c.stmtStats.spans,
				completions: c.stmtStats.completions,
			},
			autoExp:           c.autoExp,
			snap:              s.snap,
			initialParameters: c.initialParameters,
			sqlRoutine:        demand,
			Expected:          c.Expected,
			protocolSlot:      c.protocolSlot,
			OwnWrites:         s.Owner.Writes,
			OwnDeletes:        s.Owner.Deletes,
		},
	}
}
