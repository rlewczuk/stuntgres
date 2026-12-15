package plan

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Node is a closed, immutable bound tree. Execution never resolves catalog names;
// named relation leaves resolve only their checked invocation-local shape.
type Node interface {
	logicalNode()
	Schema() []catalog.Column
}

type Query struct {
	// ReleaseTree is the immutable analyzed PostgreSQL Query, captured before
	// executable lowering. It is not reconstructed from Root.
	ReleaseTree    *sqltype.NodeTreePayload
	Root           Node
	RegclassOutput bool
	// Local expression demand only; inherited view demand uses the current catalog.
	VisibilitySnapshot bool
	ExportRoots        bool
}

type QuerySchema []catalog.Column

func (QuerySchema) logicalNode() {}

func (s QuerySchema) Schema() []catalog.Column { return s }

type SourceNode struct {
	QuerySchema
	Ref           ids.ObjectRef
	Occurrence    int
	PresenceSlot  int
	RangeName     string
	ColumnAliases []string
	Sample        *TableSample
}

// TableSample is immutable selected handler authority and its typed argument.
// Selection, clocks, cursors and randomness belong exclusively to execution.
type TableSample struct {
	Handler      ids.ObjectRef
	Procedure    *catalog.Procedure
	Argument     expr.Expr
	Seed         expr.Expr
	Correlations []FunctionCorrelation
}

type SingletonNode struct{ QuerySchema }

type ValuesNode struct {
	QuerySchema
	ViewOrdinal         int
	PresenceSlot        int
	Rows                [][]expr.Expr
	IdentityOrderDemand []bool // Only singleton USER identity VALUES need pruning.
}

type FilterNode struct {
	QuerySchema
	Child             Node
	Predicate         expr.Expr
	NoJoinAssociation bool // Execution-private synthetic filters cannot mint a new proof.
}

type SortKey struct {
	Expression        expr.Expr
	Comparison        sqltype.Comparison
	Ordering          *catalog.CapturedIndexOrdering // Immutable original installed class/support/declaration authority.
	EqualityRoutine   ids.ObjectRef                  // Caller-checked window peers only; ordinary ordering uses support functions.
	EqualityProcedure *catalog.Procedure
	EqualityRecipe    expr.RoutineRecipeReference // Original peer-equality occurrence, not the key expression's ancestry.
	Position          int                         // Original ORDER reference character position, not reused output syntax.
	OutputOrdinal     int                         // One-based resolved output occurrence; zero is a SQL expression.
	TargetIdentity    int                         // Resolved ON/ORDER target, independent of physical cache sharing.
	Slot, Cache       int
	Desc, NullsFirst  bool
	Output            bool // This cache slot supplies a visible projection.
	PeerDemand        bool // WITH TIES needs this cache identity after locked replacement.
}

type SortNode struct {
	QuerySchema
	Child        Node
	Keys         []SortKey
	CacheWidth   int
	Outputs      []expr.Expr // Nonvolatile targets required by the sort input.
	PresenceOnly bool        // Ignored EXISTS order graphs remain available to capture.
}

type ProjectNode struct {
	QuerySchema
	Child               Node
	Expressions         []expr.Expr
	AnalysisExpressions []expr.Expr // Unused named definitions remain analyzed, not executed.
	FrozenValues        bool        // Synthetic FROM VALUES slots are already produced.
	Frame               uint32
	Syntax              *parser.Select
	CTEOwner            bool // An invocation boundary, not statement-global producer state.
	HasTargetSet        bool // Analyzed query flag, independent of constant folding.
	RuleInvocation      bool // A transplanted input reads the existing lateral invocation.
	// Owned presentation metadata for an aliased VALUES source. It never
	// changes the source schema, frame authority, or executable expressions.
	RangeName     string
	ColumnAliases []string
}

// Only a physical literal or this execution's imported parameter is row-free.
// Never evaluate arbitrary expressions, rows, stages or subqueries as a proof.
func QueryPredicateProofValue(ctx expr.Context, expr expr.Expr) (sqltype.Value, bool, error) {
	switch expression := expr.(type) {
	case LiteralExpr:
		return expression.Value, true, nil
	case ParameterExpr:
		value, err := expression.Eval(ctx)
		return value, true, err
	default:
		return sqltype.Value{}, false, nil
	}
}
