package exec

import (
	"context"
	"fmt"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/workadmission"
)

// Context is the per-evaluation state that engine expression nodes recover
// from expr.Context. It is three embedded groups, so every field is still a
// promoted selector (c.Row, c.Context, c.routineChecks). Copying an
// Context (x := *c, State.evaluation, Stage) copies all three
// groups by value, exactly as before the split.
type Context struct {
	EvalFrame
	EvalStatement
	EvalAdmission
	castElement sqltype.Value
	caseTest    sqltype.Value
	// Scoped to coercion preflight of an ordinary logical right operand.
	logicalArithmetic logicalArithmeticScope

	// Selected only on the actual native adapter's invocation-local value copy.
	declarationDemand      nativeDeclarationDemand
	nativeBody             nativeBodyLineage
	nativeAggregate        nativeAggregateSource
	nativeAggregateEntered bool                 // Completion only for this local invoke; never captured authority.
	indexPublish           catalog.Read         // Explicit guarded host-internal publication origin only.
	routineSourceError     error                // Invalid explicit source transfer; never repaired from a live host.
	routineSource          routineSourceBinding // Explicit live source attachment, never a closed proof.
	pgBuffercacheOccupied  bool                 // Admitted occupied-only scan for this pg_buffercache_pages() stage.
	xmlNoticeOwner         *Context             // Guards xmlNoticeFn against value copies of Context.
	xmlNoticeFn            func(sqlstate.Error) // Cached bound callback for presentedOutput.
}

// EvalFrame is the current row frame: scope/frame numbers, the current and old
// rows, the outer frame chain, query occurrence/provenance and presence slots,
// MERGE/RETURNING row state, the active domain value and the UPDATE output
// tuple. Query openers, row producers and DML executors write it per row or
// per nested frame; frame nodes (column, group, grouping, tableoid, RETURNING,
// MERGE action, cached ORDER BY, window, domain value, UPDATE output) and
// subqueries read it.
type EvalFrame struct {
	Scope, Frame    uint32
	Row             []sqltype.Value
	OldRow          []sqltype.Value
	OrderValues     []sqltype.Value
	Outer           *Context
	Query           *State
	PhysicalRawXmax map[ids.VersionID]uint32 // Immutable pre-mutation target capture.
	PresenceSlots   []int
	Presence        []bool
	Merge           MergeRow
	Update          UpdateRow
	QueryRow        QueryRowIdentity
	Physical        PhysicalIdentity
	OldPhysical     PhysicalIdentity
	Domain          DomainFrame
}

// MergeRow is the MERGE state of the current row: whether RETURNING runs for a
// MERGE, whether the source row is present and the action taken.
type MergeRow struct {
	Returning     bool
	SourcePresent bool
	Action        parser.MergeAction
}

// UpdateRow is the UPDATE output tuple of the current row: the scratch the
// current UPDATE execution reuses, the computed outputs and whether they are
// ready.
type UpdateRow struct {
	// Reused by the current UPDATE execution; nested owners save/restore it.
	OutputScratch []sqltype.Value
	Outputs       []sqltype.Value
	OutputsReady  bool
}

// QueryRowIdentity is the identity of the current query row that
// BindQueryIdentity binds from its source: the occurrence bundle and
// provenance, the source they were read from, the rows and versions borrowed
// while locked occurrences are rechecked, the rowmark output versions and the
// raw xmax presentation.
type QueryRowIdentity struct {
	Occurrences []int
	Provenance  []int
	source      *Source
	// Borrowed full logical tuples only while rechecking locked occurrences.
	CurrentRows       [][]sqltype.Value
	CurrentVersions   []storage.RowVersion     // Borrowed in Occurrences order during EPQ.
	ProjectedVersions []storage.RowVersion     // Borrowed exact rowmark output cache.
	RawXmax           map[ids.VersionID]uint32 // Immutable source/frame presentation only.
}

// PhysicalIdentity is the physical identity of one row version: its table, the
// version and its xmax when that is known. EvalFrame holds it twice, for the
// current row (Physical) and for the row before the change (OldPhysical).
type PhysicalIdentity struct {
	Table      ids.ObjectRef // Actual physical row; generated recipes use only its table.
	Version    storage.RowVersion
	Xmax       uint32
	XmaxValid  bool
	TIDBlock   uint32
	TIDOffset  uint16
	ForeignTID bool // True when an endpoint-supplied ctid is present for a foreign row.
}

// DomainFrame is the VALUE a domain check evaluates: the value, its usage and
// whether a domain check is active.
type DomainFrame struct {
	Value       sqltype.Value
	FrameUsage  sqltype.Usage
	ValueActive bool
}

// EvalStatement is the statement runtime: cancellation context, bound
// parameters, input/output environments, statement host and catalog
// authority, plus per-command prepared CHECK/domain/generation programs and
// preparation flags. Statement executors and preparation set it when they
// build an evaluation; nested frames inherit it by copy. Every node reads
// Context, Input and Output; functions read it through the expr.Context
// capability methods.
type EvalStatement struct {
	Context    context.Context
	Parameters []sqltype.Value
	Host       Host
	Input      sqltype.InputEnvironment
	Output     sqltype.OutputEnvironment
	// ClosedEvaluation is nonnil only for an evaluator admitted before parallel
	// fanout. Its nil capabilities are authoritative, not live-host fallbacks.
	ClosedEvaluation *EvaluationCapture
	Catalog          catalog.Read // Current imported request/view authority for local lowering.
	// Stored CHECK syntax stays immutable; command-private expressions and
	// consumed actor phases belong to the live statement, never catalog nodes.
	PreparedChecks       map[*catalog.Relation]CheckProgram
	PreparedDomainChecks map[*catalog.Type]DomainCheckProgram
	PreparedGenerations  map[*catalog.Relation][]expr.Expr // First actual tuple prepares executable recipes, not permission results.
	PGRegex              sqltype.PGRegexExecution
	FoldCaptures         *FoldCaptureCandidate
	FoldOrigin           FoldOrigin
	// Preparation admits closed immutable scalar operators for plain SELECTs
	// and rule programs, without widening parameter or row-dependent demand.
	PlanStaticOperators bool
	// Separate rule-program permission: actual supplied Param leaves may become
	// typed constants during preparation. Ordinary imported-param barriers stay.
	SpecializeRuleParameters bool
	// Generic planning cannot erase call-site demand using imported parameter
	// values. Literal NULL remains a planning constant in either mode.
	PreserveParameterDemand bool
	// Borrowed only while this evaluator computes a demanded planning value.
	// Routine invocation uses this phase, not absence of a captured query View.
	ConstantPlanning bool
	// Borrowed only while a PL assignment projection evaluates its child.
	// Domain VALUE frames suppress propagation to their SQL CHECK routines.
	PLAssignmentPlanning bool
	// Requested only by a private PL query-preflight copy for its diagnostic
	// owner. Ordinary preflight preserves the provider's original error API.
	PLPreflightOrigin bool
}

// EvalAdmission is routine admission state for local serial DDL/recipe
// preparation (CHECK, generated, index, domain and routine bodies). Admission
// copies set it on a local Context; the statement's live context leaves it
// zero. Recipe-owned manifests are borrowed only by a local admission copy and
// never replace the live scope's authority or another recipe's owner.
type EvalAdmission struct {
	RoutineAuthority        AdmissionAuthority          // Borrowed local serial DDL admission only; never retained.
	ControlLiteralAuthority ControlLiteralAuthority     // Only the private canonical statistics codec; never a client grant.
	RoutineRecipe           bool                        // Distinguishes an empty owning manifest from the statement manifest.
	RoutineGraft            bool                        // Local ancestry phase only; nil user nodes resume the statement manifest.
	RoutineGraftSource      expr.RoutineRecipeReference // Exact view or rule-action ancestry; never a permission cache.
	RoutineChecks           []catalog.ExpressionDependency
	RoutineReferences       []ids.ObjectRef
	RoutineConsumer         *catalog.Relation
	RoutineProgram          *RoutineProgram // Borrowed serial preparation footprint, never row-owned.
	RoutineBodyContext      RoutineBodyContext
	RoutineInitialization   RoutineInitialization // Actual runtime frame only; never a retained recipe grant.
	InitializationPhase     RoutineInitializationPhase
	AcceptedDefault         *AcceptedDefault // Exact default origin only; never retained authority.
	DefaultOccurrence       DefaultOccurrence
	defaultActivation       *defaultActivation
	defaultCall             *acceptedDefaultCall
	DomainPhase             ids.CommandIdentity // Existing transaction/command identity, not a permission result.
	DomainRI                bool
}

func (c *Context) FunctionContext() context.Context {
	if c == nil {
		return nil
	}
	return c.Context
}

func (c *Context) FunctionArrayRandomHolder() (expr.RandomHolder, error) {
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: missing array random session scope")
	}
	return host.FunctionArrayRandomHolder()
}

func (c *Context) FunctionInput() sqltype.InputEnvironment {
	input := c.Input
	if owner := c.Catalog.CatalogOwner(); owner != nil && owner.Sepgsql != nil {
		input.TypeIO, input.Conversion = c, c
		if c.internalIndexPublish() {
			input.IndexSupport = nil
		} else {
			input.IndexSupport = c
		}
	}
	if c.routineSourceError != nil {
		input.IndexSupport = c
		return input
	}
	if c.ClosedEvaluation != nil {
		return input
	}
	if host := c.LiveHost(); host != nil {
		current, _ := host.Environments()
		// Runtime XML/ISN character input follows the live execution owner;
		// unrelated presentation remains captured by the admitted stage.
		input.XMLMode, input.IsnWeak = current.XMLMode, current.IsnWeak
	}
	return input
}

func (c *Context) FunctionOutput() sqltype.OutputEnvironment {
	output := c.Output
	if owner := c.Catalog.CatalogOwner(); owner != nil && owner.Sepgsql != nil {
		output.TypeIO = c
		output.Conversion = c
	}
	return output
}

func (c *Context) FunctionOverlapsConstant(node expr.Expr) bool {
	return OverlapsExecutionConstant(node, c)
}

func (c *Context) FunctionLiteralNull(node expr.Expr) bool { return RandomLiteralNull(node) }

func (c *Context) WholeRowNullPresence(node expr.Expr) (handled, absent bool, err error) {
	row, ok := node.(plan.RowExpr)
	if !ok || row.WholeNames == nil {
		return false, false, nil
	}
	if row.Usage.Type == nil || !row.Usage.Type.Concrete() || !row.Usage.Type.BaseType().IsComposite() {
		return true, false, fmt.Errorf("stuntgres: invalid null-count argument type")
	}
	width := row.Usage.Type.BaseType().CompositeLen()
	if row.FieldProjection != nil {
		// A refreshed row retains its original expressions. Null counting
		// only needs presence; it never reads the live or frozen members.
		width = len(row.FieldProjection)
	}
	if len(row.Fields) != width {
		return true, false, fmt.Errorf("stuntgres: invalid null-count argument type")
	}
	absent, err = c.RowAbsent(row)
	return true, absent, err
}

func (c *Context) FunctionJSONOutput() sqltype.OutputEnvironment { return c.presentedOutput() }

func (c *Context) FunctionStringOutput() sqltype.OutputEnvironment { return c.presentedOutput() }

func (c *Context) FunctionFormatOutput() sqltype.OutputEnvironment { return c.presentedOutput() }

func (c *Context) FunctionBinaryConversion(source, destination int) (*sqltype.EncodingConversionHandler, error) {
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: missing conversion execution snapshot")
	}
	return host.FunctionBinaryConversion(source, destination)
}

func (c *Context) FunctionPropertiesMatch(properties expr.Properties, rule expr.IntrinsicPropertyRule) bool {
	return expr.PropertiesMatch(properties, rule)
}

func EvaluationContext(c *Context) error {
	if c == nil || c.Context == nil {
		return fmt.Errorf("stuntgres: missing expression context")
	}
	if c.routineSourceError != nil {
		if err := c.Context.Err(); err != nil {
			return err
		}
		return c.routineSourceError
	}
	if c.Domain.ValueActive {
		c.Input.DomainChecks = c
	}
	return sampleCheckpoint(c.Context)
}

// frameRow runs the node prologue and returns the evaluation frame that owns
// (scope, frame) and its slot's value, after checking that it is valid for usage.
func (c *Context) frameRow(scope, frame uint32, slot int, usage sqltype.Usage) (*Context, *sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, nil, err
	}
	reader := c
	for c != nil && (c.Scope != scope || c.Frame != frame) {
		c = c.Outer
	}
	if c == nil || slot < 0 || slot >= len(c.Row) {
		return nil, nil, fmt.Errorf("stuntgres: invalid expression row frame")
	}
	v := &c.Row[slot]
	if v.IsDeferred() {
		var err error
		if v, err = resolveProjected(reader, c, slot); err != nil {
			return nil, nil, err
		}
	}
	if !v.ValidResult(usage) {
		return nil, nil, fmt.Errorf("stuntgres: invalid expression column type")
	}
	return c, v, nil
}

func (c *Context) FrameValue(scope, frame uint32, slot int, usage sqltype.Usage) (sqltype.Value, error) {
	_, value, err := c.frameRow(scope, frame, slot, usage)
	if err != nil {
		return sqltype.Value{}, err
	}
	return *value, nil
}

func (c *Context) EvalColumn(e plan.ColumnExpr) (sqltype.Value, error) {
	row, value, err := c.frameRow(e.Scope, e.Frame, e.Slot, e.Usage)
	if err != nil {
		return sqltype.Value{}, err
	}
	if e.MergeSource && !row.Merge.SourcePresent {
		return sqltype.ResultNull(e.Usage), nil
	}
	if e.Virtual == nil {
		return *value, nil
	}
	if e.QueryOccurrence != 0 {
		absent, err := row.queryOperandAbsent(e.QueryOccurrence - 1)
		if err != nil {
			return sqltype.Value{}, err
		}
		if absent {
			return sqltype.ResultNull(e.Usage), nil
		}
	}
	if e.RowStart < 0 || e.RowWidth <= 0 || e.RowStart > len(row.Row)-e.RowWidth {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid virtual expression row window")
	}
	local := *row
	local.Context = c.Context
	local.Scope, local.Frame = 1, 1
	local.Row = row.Row[e.RowStart : e.RowStart+e.RowWidth]
	recipe := e.Virtual
	if e.VirtualOwner != nil {
		SelectVirtualGenerationRecipe(&local, e.VirtualOwner, e.VirtualOwner.ColumnMeta.Generations[e.VirtualAttribute])
	} else if e.Origin != (ids.ObjectRef{}) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing virtual generation owner")
	}
	if e.QueryOccurrence != 0 {
		source, index, err := row.queryOperandSource(e.QueryOccurrence - 1)
		if err != nil {
			return sqltype.Value{}, err
		}
		local.Physical.Table = source.PhysicalRef(index)
		logical := QuerySourceAt(row.Query.Source, e.QueryOccurrence-1)
		for logical.Input != nil {
			logical = logical.Input
		}
		var mapped []sqltype.Value
		if logical.Inheritance.Segments != nil && logical.Identity.Occurrences != nil {
			// The bound window already carries this candidate's effective
			// logical tuple. Only EPQ substitutes a physical replacement.
			mapped = local.Row
			if row.QueryRow.CurrentRows != nil {
				current := row.QueryRow.CurrentRows[source.Identity.Occurrence]
				for i, occurrence := range logical.Identity.Occurrences {
					if occurrence == source.Identity.Occurrence {
						mapped = logical.Inheritance.Segments[i].MapValues(current)
						break
					}
				}
			}
			source = logical
		}
		if source.View != nil && e.Origin.Address.SubID != 0 {
			current := mapped
			if row.QueryRow.CurrentRows != nil && mapped == nil {
				if source.Identity.Occurrence < 0 ||
					source.Identity.Occurrence >= len(row.QueryRow.CurrentRows) ||
					row.QueryRow.CurrentRows[source.Identity.Occurrence] == nil {
					return sqltype.Value{}, fmt.Errorf("stuntgres: missing virtual recheck occurrence")
				}
				current = row.QueryRow.CurrentRows[source.Identity.Occurrence]
			}
			recipe, local.Row, err = local.ColumnCapturedGeneration(e, source, index, current)
			if err != nil {
				return sqltype.Value{}, err
			}
		}
	}
	return recipe.Eval(&local)
}

func (c *Context) ParameterValue(number int, usage sqltype.Usage) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	if number <= 0 || number > len(c.Parameters) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid expression parameter frame")
	}
	v := c.Parameters[number-1]
	if usage.Type == nil || !usage.Type.Concrete() || v.Type() != usage.Type {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid expression parameter type")
	}
	return v, nil
}

// Authority is a borrowed, statement-admission-only slot. Captured query
// trees share it; clearing it never changes their immutable data or frames.
// Session transaction admission serializes internal access. This slot must not
// implement context.Context: callbacks may retain a context after admission ends.
type Authority struct {
	Host       Host
	Expression *CursorExpressionData
	// Immutable invocation metadata survives Host detachment and evaluator
	// reconstruction; reattaching a held source never resamples session settings.
	PreserveParameterDemand bool
	RoutineInitialization   RoutineInitialization // This actual command's borrowed source header.
	RoutineCatalog          catalog.Read          // Same source's immutable admission snapshot, including no-View sources.
}

type CursorExpressionData struct {
	Identity       IdentitySnapshot
	StatementStart time.Time
}

// LiveHost is the runtime's only route to statement, session and engine
// state. It returns an untyped nil when no statement scope is attached.
func (c *Context) LiveHost() Host {
	if c == nil {
		return nil
	}
	// Inactive aggregate supports retain their historical lexical invocation
	// gate. Active sealed workers (and missing catalog copies) never borrow it.
	if c.ClosedEvaluation != nil {
		if owner := c.Catalog.CatalogOwner(); owner == nil || owner.Sepgsql != nil {
			return nil
		}
	}
	if c.Query != nil {
		return c.Query.Source.LiveHost()
	}
	return c.Host
}

// FunctionPrologue implements expr.Context.
func (c *Context) FunctionPrologue() error { return EvaluationContext(c) }

// FunctionHost implements expr.Context. The host returns a pointer
// conversion, so the interface value never allocates.
func (c *Context) FunctionHost() any {
	if host := c.LiveHost(); host != nil {
		return host.FunctionHost()
	}
	return nil
}

func (s *Source) LiveHost() Host {
	if s == nil {
		return nil
	}
	if s.Authority != nil {
		return s.Authority.Host
	}
	return s.Host // Standalone internal query fixtures have no admission slot.
}

// Presentation formats reg* and aclitem output from the statement snapshot,
// or reports the missing snapshot when the record is detached.
func (c *Context) Presentation() PresentationFormatters {
	if c != nil && c.ClosedEvaluation != nil {
		if p := c.ClosedEvaluation.Presentation; p != nil {
			return p
		}
		return DetachedPresentation{}
	}
	if host := c.LiveHost(); host != nil {
		return host.Presentation()
	}
	return DetachedPresentation{}
}

func (c *Context) setContext(ctx context.Context) {
	if c.routineSource.authority != nil {
		if c.InitializationPhase != RetainedExpressionInitialization {
			c.routineSource = routineSourceBinding{}
		} else if c.routineSourceError == nil {
			c.routineSourceError = c.refreshRoutineSource()
		}
	}
	runtime := ctx
	if c.Query != nil && c.Query.ExecutionContext != nil {
		c.Context = c.Query.ExecutionContext
	} else if ctx == nil && c.Query != nil && c.Query.Source != nil && c.Query.Source.Authority != nil && c.Query.Source.Authority.Host != nil {
		// Initial evaluators may be constructed without a pull context. Capture
		// the admitted request itself, never the mutable authority that owns it.
		c.Context = c.Query.Source.Authority.Host.Context()
	} else {
		c.Context = ctx
	}
	if c.Context != nil {
		c.Context = workadmission.Rebase(c.Context, runtime)
		if runtime != nil {
			if budget, _ := runtime.Value(sampleBudgetKey{}).(*sampleBudget); budget != nil && c.Context.Value(sampleBudgetKey{}) != budget {
				c.Context = context.WithValue(c.Context, sampleBudgetKey{}, budget)
			}
		}
	}
}
