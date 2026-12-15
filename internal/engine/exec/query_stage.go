package exec

import (
	"context"
	"fmt"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqltype"
)

// Indexed stages retain occurrences, not copied input tuples. All scalar work
// delegates to the sole expression evaluator; each stage owns its private state.
type State struct {
	observation            *Observation
	Methods                settings.PlannerMethods
	methodsCaptured        bool
	foreignParallelMaximum int // Only admitted eager top-level SELECT may set this.
	AsyncAppend            bool
	asyncCaptured          bool
	asyncInvocation        bool // Sticky lifetime exclusion, even when a child omits lexical frames.
	asyncFrontier          *foreignAppendFrontier
	Source                 *Source
	SourceMode             SourceMode
	Invocation             *Context // Borrowed same-query P+L frame; outer remains lexical.
	foreignOwner           any
	HashFilter             *plan.FilterNode
	Parameters             []sqltype.Value
	Input                  sqltype.InputEnvironment
	Output                 sqltype.OutputEnvironment
	ClosedEvaluation       *EvaluationCapture
	RoutineInitialization  RoutineInitialization // Actual initialized execution frame, copied on pulls.
	routineSource          routineSourceBinding  // Existing live attachment shared by retained state copies.
	Locking                bool
	IdentityReads          bool
	associationAdmission   uint8
	associationRoot        *plan.ProjectNode
	inherited              plan.RowMark
	Frame                  uint32
	Outer                  *Context
	Retain                 bool
	derived                map[*plan.DerivedNode]*Source
	Ctes                   *CTEInvocation
	hashOwner              *State
	Memberships            map[SubqueryMembershipKey]*subqueryMembership
	InitPlans              map[SubqueryMembershipKey]sqltype.Value // Uncorrelated scalar/EXISTS results.
	// Only the positive SELECT coordinator activates these on a physical leaf.
	ExecutionContext   context.Context
	ScanRange          bool
	scanCounts         *relationScanCounts // Non-nil only in a physical worker.
	ScanStart, scanEnd int
	aggregatePartials  *[]QueryGroup // Non-nil only inside the partial coordinator.
	aggregateAdmission *parallelAggregateAdmission

	deferral                        *deferral
	enclosed, enclosingWhole, whole bool                            // See openProjectDemand.
	project                         *plan.ProjectNode               // Nearest projection of this state's query.
	lateral                         *plan.JoinNode                  // Its dependent rows are read whole.
	sharedReads                     bool                            // A CTE with several readers shares these captured producers.
	restricted                      map[plan.Node]*plan.ProjectNode // Execution-private roots of FROM leaves; see restrictInputs.
	reduced                         map[*plan.JoinNode]bool         // Outer joins that a strict outer conjunct makes inner.
	buffercacheOccupied             map[*plan.FunctionFromNode]bool
	buffercacheView                 map[*Source]map[*plan.FunctionFromNode]bool
}

func (s *State) subquerySourceMode() SourceMode {
	if s.SourceMode == SourceOwned {
		return SourceOwned
	}
	return SourceBorrowed
}

// Physical child stages borrow the actual execution owner. Rescanning a parent
// does not change an uncorrelated child's inputs or its membership lifetime.
func (s *State) membershipOwner() *State {
	if s.hashOwner == nil {
		s.hashOwner = s
	}
	return s.hashOwner
}

type nestedKind uint8

const (
	nestedSubquery nestedKind = iota // expression subquery or UPDATE tuple source (A1–A3)
	nestedSetArm                     // set-operation arm (B)
	nestedDerived                    // FROM subquery (C)
	nestedView                       // view body (D)
)

// nestedQuery is how a nested query's State differs from its parent's.
type nestedQuery struct {
	kind      nestedKind
	frame     *Context // nestedSubquery: the evaluation that runs it
	lateral   bool     // nestedDerived: n.Lateral
	sharedCTE bool     // nestedDerived: n.CTE != nil && n.CTE.References > 1
	view      *Source  // nestedView: the view source whose Nested body runs
	whole     bool     // nestedDerived, nestedView: the reader demand passed to enclose
}

// nested returns the State of a query nested in s's query: an expression
// subquery or UPDATE tuple source evaluated in q.frame over s's captured
// source (nestedSubquery); a set-operation arm over s (nestedSetArm); a FROM
// subquery over s, optionally with the lateral outer frame (nestedDerived); or
// a view body over q.view's nested inputs (nestedView).
func (s *State) nested(q nestedQuery) *State {
	inner := &State{
		Source:     s.Source,
		SourceMode: s.subquerySourceMode(),
		Parameters: s.Parameters,
		Input:      s.Input,
		Output:     s.Output,
		Locking:    s.Locking,
		Outer:      s.Outer,
		Ctes:       s.Ctes,
		hashOwner:  s.membershipOwner(),
	}
	switch q.kind {
	case nestedSubquery:
		inner.Parameters = q.frame.Parameters
		inner.Input = q.frame.Input
		inner.Output = q.frame.Output
		inner.Outer = q.frame
	case nestedSetArm:
		inner.foreignOwner = s.foreignOwner
	case nestedDerived:
		inner.IdentityReads = s.IdentityReads
		if q.lateral && s.Invocation != nil {
			// The borrowed caller frame already links to its lexical ancestors.
			// Keep it outside the child's distinct frame, without duplicating it.
			inner.Outer = s.Invocation
		}
		inner.Invocation = s.Invocation
		inner.foreignOwner = s.foreignOwner
		inner.Retain = s.Retain
	case nestedView:
		inner.Source = q.view.Nested.Inputs
		inner.SourceMode = s.SourceMode
		inner.Parameters = nil
		inner.Locking = q.view.Locks.RowMarked()
		inner.IdentityReads = s.IdentityReads
		inner.Outer = nil
		inner.Ctes = nil
		inner.inherited = q.view.Nested.Inherited
		inner.Retain = s.Retain || s.SourceMode == SourceBorrowed
	}
	inner.inheritAsyncAdmission(s)
	if q.kind == nestedDerived || q.kind == nestedView {
		s.enclose(inner, q.whole)
	}
	inner.sharedReads = s.sharedReads || q.sharedCTE
	return inner
}

func (s *State) ReleaseMemberships() {
	if s.hashOwner != nil && s.hashOwner != s {
		return
	}
	for _, membership := range s.Memberships {
		*membership = subqueryMembership{}
	}
	s.Memberships = nil
	s.InitPlans = nil
	s.hashOwner = nil
}

type Stage struct {
	Source             *Source
	Selection          []int
	HashCandidates     *candidateSelection
	Permutation        []int
	OrderValues        []sqltype.Value
	CacheOccurrences   []int
	CacheWidth         int
	Pending            []queryPendingMark
	Columns            []catalog.Column
	Expressions        []expr.Expr
	Evaluation         Context
	Position           int
	Terminal           error
	Closed             bool
	observations       []*stageObservation
	projection         *stageObservation
	projectionOutput   *Source       // Only the actual retained projection owner.
	readSegments       []bool        // Per-opened-stage activation, unchanged by rewind.
	readSource         bool          // Pending ordinary read, or reached-segment tracking for a hierarchy.
	scan               *RelationScan // Shared physical invocation; copied wrappers never own another.
	Produce            func(context.Context, *Stage) (bool, error)
	Finish             func() error
	onFailure          func(error) error // Shared producers retain failures even before a reader pull.
	Done               bool
	Retain             bool
	Reset              func(context.Context, *Stage) (bool, error)
	scanRange          bool
	scanStart, scanEnd int
	physicalScan       bool
	statsFrontier      int
	KeepDeferred       bool // The reader resolves unevaluated fields itself.
}

func (s Stage) Count() int {
	if s.Selection != nil {
		return len(s.Selection)
	}
	if s.scanRange {
		return s.scanEnd - s.scanStart
	}
	return s.Source.Count()
}

func (s Stage) Index(i int) int {
	if s.Permutation != nil {
		i = s.Permutation[i]
	}
	if s.Selection != nil {
		return s.Selection[i]
	}
	if s.scanRange {
		return s.scanStart + i
	}
	return i
}

func (s *Stage) Schema() []catalog.Column { return s.Columns }

func (s *Stage) Next(ctx context.Context, dst []sqltype.Value) (bool, error) {
	if s.Terminal != nil {
		return false, s.Terminal
	}
	if s.Closed {
		return false, nil
	}
	if len(dst) != len(s.Columns) {
		return false, s.fail(fmt.Errorf("stuntgres: invalid stage destination width"))
	}
	return s.NextProjected(ctx, dst)
}

// A nil destination discards values, not projection demand. Retained EXISTS
// shares this evaluator/validation seam without allocating an output tuple.
func (s *Stage) NextProjected(ctx context.Context, dst []sqltype.Value) (bool, error) {
	if s.Terminal != nil {
		return false, s.Terminal
	}
	if s.Closed {
		return false, nil
	}
	if s.projection != nil {
		s.projection.start()
		defer s.projection.end()
	}
	fail := func(err error) (bool, error) { return false, s.fail(err) }
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	present, err := s.ProjectOrdinal(ctx, s.Position, dst)
	if err != nil {
		return fail(err)
	}
	if !present && !s.Retain {
		if err := s.Close(); err != nil {
			return fail(err)
		}
	}
	if present {
		s.Position++
		s.observeOutput(s.Position - 1)
	}
	return present, nil
}

func (s *Stage) Rewind(ctx context.Context) (bool, error) {
	if s.physicalScan {
		s.statsFrontier = 0
	}
	s.Position = 0
	for _, record := range s.observations {
		record.entered, record.frontier = false, 0
	}
	if s.projection != nil {
		s.projection.entered, s.projection.frontier = false, 0
	}
	if s.Reset != nil {
		changed, err := s.Reset(ctx, s)
		if err != nil {
			return false, s.fail(err)
		}
		return changed, nil
	}
	return false, nil
}

func (s *Stage) ProjectOrdinal(ctx context.Context, ordinal int, dst []sqltype.Value) (bool, error) {
	if s.projection != nil && !s.Closed && s.Terminal == nil {
		s.projection.start()
		defer s.projection.end()
	}
	present, err := s.observedEnsure(ctx, ordinal)
	if err != nil || !present {
		return present, err
	}
	s.databaseOutput(ordinal)
	row := s.Source.Row(s.Index(ordinal))
	if s.Expressions == nil {
		if dst != nil {
			copy(dst, row)
			if !s.KeepDeferred {
				if err := settleRow(ctx, dst); err != nil {
					return false, s.fail(err)
				}
			}
		}
	} else {
		s.Evaluation.setContext(ctx)
		defer func() { s.Evaluation.Context = nil }()
		s.Evaluation.Row = row
		s.Evaluation.BindQueryIdentity(s.Source, s.Index(ordinal))
		if s.CacheWidth != 0 {
			s.Evaluation.OrderValues = s.OrderRow(ordinal)
		}
		for i, expr := range s.Expressions {
			value, err := expr.Eval(&s.Evaluation)
			if err != nil {
				return false, s.fail(err)
			}
			if !value.ValidResult(s.Columns[i].Usage) {
				return false, s.fail(fmt.Errorf("stuntgres: invalid finalized query value"))
			}
			if err := sampleCheckpoint(ctx); err != nil {
				return false, s.fail(err)
			}
			if dst != nil {
				dst[i] = value
			}
		}
	}
	return true, nil
}

func (s *Stage) release() {
	// The query execution owner, not this borrowed stage, owns the view pin.
	if s.projectionOutput != nil {
		s.projectionOutput.discardProjection()
		s.projectionOutput = nil
	}
	s.Source = nil
	s.Selection = nil
	s.HashCandidates = nil
	s.Expressions = nil
	s.Permutation = nil
	s.OrderValues = nil
	s.CacheOccurrences = nil
	s.readSegments = nil
	s.scan = nil
	s.Pending = nil
	s.Evaluation = Context{}
}

func (s *Stage) Close() error {
	if s.Closed {
		s.Terminal = nil
		return nil
	}
	var err error
	if s.Finish != nil {
		finish := s.Finish
		s.Finish = nil
		err = finish()
	}
	s.Produce = nil
	s.Reset = nil
	s.onFailure = nil
	s.release()
	s.Closed = true
	s.Terminal = nil
	return err
}

func (s *Stage) fail(err error) error {
	if err == errForeignPending {
		return err
	}
	if _, exhausted := err.(*sampleBudget); exhausted {
		// Cooperative unwind must not release previously retained occurrences.
		// Only the sampler owning this budget converts it to successful EOF.
		return err
	}
	if s.onFailure != nil {
		err = s.onFailure(err)
	}
	_ = s.Close()
	s.Terminal = err
	return err
}

// FinalRows contains only finalized output, never expressions or parameters.
// self prevents forged or copied handles from releasing another cursor's pins.
type FinalRows struct {
	Self               *FinalRows
	Columns            []catalog.Column
	Source             *Source
	owner              *Source // Capture tree when projection retains a non-root occurrence.
	Selection, Slots   []int
	Values             []sqltype.Value
	RegclassOutput     map[string]string
	RegtypeOutput      map[uint32]string
	RegprocOutput      map[uint32]string
	RegprocedureOutput map[uint32]string
	RegroleOutput      map[uint32]string
	OperatorOutput     map[OperatorOutputKey]string
	OperatorGroups     OperatorGroups
	RegobjectOutput    map[ids.ObjectAddress]string
	RegTSOutput        map[RegTSOutputKey]string
	ACLAuthority       *sqltype.ACLAuthority
	AclitemOutput      map[uint32]string
	Anonymous          [][]sqltype.Value
	Count, Position    int
	terminal           error
	exhausted, Closed  bool
	Output             sqltype.OutputEnvironment
}

func NewFinalRows(schema []catalog.Column, count int) *FinalRows {
	r := &FinalRows{Columns: schema, Count: count}
	r.Self = r
	return r
}

func (r *FinalRows) Schema() []catalog.Column { return r.Columns }

func (r *FinalRows) OutputEnvironment() sqltype.OutputEnvironment { return r.Output }

func (r *FinalRows) RegclassText(v sqltype.Value) (string, error) {
	key, err := v.Text()
	if err != nil {
		return "", err
	}
	text, ok := r.RegclassOutput[key]
	if !ok {
		return "", fmt.Errorf("stuntgres: missing regclass output snapshot")
	}
	return text, nil
}

func (r *FinalRows) FormatRegclass(id uint32) (string, error) {
	text, ok := r.RegclassOutput[strconv.FormatUint(uint64(id), 10)]
	if !ok {
		return "", fmt.Errorf("stuntgres: missing regclass output snapshot")
	}
	return text, nil
}

func (r *FinalRows) release() {
	if r.owner != nil {
		r.owner.Close()
		r.owner = nil
	} else if r.Source != nil {
		r.Source.Close()
	}
	r.Source = nil
	r.Selection, r.Slots, r.Values = nil, nil, nil
	r.Anonymous = nil
	r.RegclassOutput = nil
	r.RegtypeOutput = nil
	r.RegprocOutput = nil
	r.RegroleOutput = nil
	r.OperatorOutput = nil
	r.OperatorGroups = nil
	r.RegprocedureOutput = nil
	r.RegobjectOutput = nil
	r.RegTSOutput = nil
	r.AclitemOutput = nil
	r.ACLAuthority = nil
}

func (r *FinalRows) fail(err error) (bool, error) {
	r.terminal = err
	r.release()
	return false, err
}

func (r *FinalRows) Next(ctx context.Context, dst []sqltype.Value) (bool, error) {
	if r == nil || r.Self != r {
		return false, fmt.Errorf("stuntgres: invalid result owner")
	}
	if r.Closed || r.exhausted {
		return false, nil
	}
	if r.terminal != nil {
		return false, r.terminal
	}
	if err := ctx.Err(); err != nil {
		return r.fail(err)
	}
	if len(dst) != len(r.Columns) {
		return r.fail(fmt.Errorf("stuntgres: invalid result destination width"))
	}
	if r.Position == r.Count {
		r.exhausted = true
		r.release()
		return false, nil
	}
	if r.Source != nil {
		index := r.Position
		if r.Selection != nil {
			index = r.Selection[index]
		}
		row := r.Source.Row(index)
		for i, slot := range r.Slots {
			dst[i] = row[slot]
		}
	} else {
		if r.Anonymous != nil {
			copy(dst, r.Anonymous[r.Position])
		} else {
			copy(dst, r.Values[r.Position*len(dst):(r.Position+1)*len(dst)])
		}
	}
	r.Position++
	return true, nil
}

func (r *FinalRows) Close() error {
	if r != nil && r.Self == r && !r.Closed {
		r.release()
		r.terminal = nil
		r.Closed = true
	}
	return nil
}

// A command sink takes already-finalized values, never evaluating expressions
// again. Owned flat values transfer directly; a borrowed projection is copied
// once to sever its source lifetime and slot mapping before catalog publication.
func (r *FinalRows) TakeTableRows(ctx context.Context) (rows [][]sqltype.Value, err error) {
	if r == nil || r.Self != r || r.Closed || r.Position != 0 {
		return nil, fmt.Errorf("stuntgres: invalid query table result owner")
	}
	defer func() {
		closeErr := r.Close()
		if err == nil {
			err = closeErr
		}
	}()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if r.Anonymous != nil {
		rows = r.Anonymous
		r.Anonymous = nil
		return rows, nil
	}
	rows = make([][]sqltype.Value, r.Count)
	width := len(r.Columns)
	values := r.Values
	if r.Source != nil {
		values = make([]sqltype.Value, r.Count*width)
		for i := range rows {
			row := values[i*width : (i+1)*width]
			ok, nextErr := r.Next(ctx, row)
			if nextErr != nil {
				return nil, nextErr
			}
			if !ok {
				return nil, fmt.Errorf("stuntgres: truncated query table result")
			}
		}
	} else {
		r.Values = nil
	}
	for i := range rows {
		rows[i] = values[i*width : (i+1)*width]
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
