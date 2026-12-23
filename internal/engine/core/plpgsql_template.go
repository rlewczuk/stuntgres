package core

import (
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/sqltype"
)

// plTemplate is the retained analysis of one simple PL expression: the bound
// tree before preflight, in which every lexical input is a source reference
// without its value, and the evidence that validates it. It holds no value,
// frame, resolver, authority or snapshot, and is immutable once built.
type plTemplate struct {
	binding    analyze.Binding // Query.Root projects expression.
	expression expr.Expr
	assignment sqltype.Usage // Usage of the assigned datum, zero without a target.
	analysis   *Analysis
	sequences  *sequence.Analysis
	regtypes   *regobj.Analysis
	generation uint64 // Session.DiscardPlansGeneration of the analysis.
	inputs     plTemplateInputs
	direct     bool // Needs no statement; see plDirectExpression.
}

// plTemplateInputs records which input resolvers the analysis captured. Every
// use captures them again from its own authority.
type plTemplateInputs struct {
	element, textSearch, textSearchNotices, acl, typeName bool
}

// errPLTemplateMiss reports an input whose shape needs a new analysis.
var errPLTemplateMiss = errors.New("stuntgres: PL expression input changed shape")

// newPLTemplate strips the values from a fresh binding. It returns nil for a
// query that is not a simple expression or holds an input it cannot refer to.
func newPLTemplate(binding analyze.Binding, assignment *analyze.PLAssignment) *plTemplate {
	if binding.Query == nil || len(binding.CTEs) != 0 || len(binding.QuerySources) != 0 || !plan.PLSimpleExpression(binding.Query.Root) {
		return nil
	}
	project := *binding.Query.Root.(*plan.ProjectNode)
	if len(project.AnalysisExpressions) != 0 {
		return nil
	}
	expression, _, err := stripPLInputs(project.Expressions[0])
	if err != nil || holdsPLInput(expression) {
		return nil
	}
	project.Expressions = []expr.Expr{expression}
	query := *binding.Query
	query.Root = &project
	resolvers := binding.Resolvers
	t := &plTemplate{
		binding:    binding,
		expression: expression,
		inputs: plTemplateInputs{
			element:           resolvers.Regclass != nil || resolvers.Regtype != nil || resolvers.Regproc != nil,
			textSearch:        resolvers.RegTS != nil,
			textSearchNotices: resolvers.FTS != nil,
			acl:               resolvers.ACLItem != nil,
			typeName:          resolvers.TypeDiagnosticName != nil,
		},
	}
	t.binding.Query, t.binding.Resolvers = &query, analyze.ResolverInputs{}
	if assignment != nil {
		t.assignment = assignment.Usage
	} else {
		t.direct = plDirectExpression(expression)
	}
	return t
}

// stripPLInputs replaces every lexical input by its source reference. A record
// field named as r.x becomes one reference, because PostgreSQL passes it as one
// parameter, looked up by name in the record's current shape. The selections
// (r).x and (r).* read the whole record.
func stripPLInputs(node expr.Expr) (expr.Expr, bool, error) {
	switch n := node.(type) {
	case plan.PLLocalExpr:
		if n.Source.Kind == plan.PLDetachedSource {
			return nil, false, errPLTemplateMiss
		}
		n.Value = sqltype.Value{}
		return n, true, nil
	case plan.FieldExpr:
		if record, ok := n.Base.(plan.PLLocalExpr); ok && record.Source.Kind == plan.PLRecordFieldSource {
			return plan.PLLocalExpr{Info: n.Info, Source: record.Source}, true, nil
		}
	case plan.RowComparisonExpr:
		// Its expansions are not lexical children, so they would keep values.
		if len(n.Expansions[0]) != 0 || len(n.Expansions[1]) != 0 {
			return nil, false, errPLTemplateMiss
		}
	}
	return mapPLExpression(node, stripPLInputs)
}

// holdsPLInput finds an input below a node that mapPLExpression does not map.
func holdsPLInput(node expr.Expr) bool {
	found := false
	plan.WalkExpression(node, func(child expr.Expr) {
		if local, ok := child.(plan.PLLocalExpr); ok && local.Value.Type() != nil {
			found = true
		}
	})
	return found
}

// mapPLExpression replaces the lexical children of node and keeps its selected
// providers. It returns a node it cannot map unchanged.
func mapPLExpression(node expr.Expr, child func(expr.Expr) (expr.Expr, bool, error)) (expr.Expr, bool, error) {
	switch n := node.(type) {
	case nil:
		return nil, false, nil
	case plan.CaseExpr:
		return plan.MapCase(n, child)
	case expr.Composite:
		return expr.MapSubstituted(n, child)
	case plan.RowExpr:
		// Its expansions are not lexical children, but hold the same inputs.
		return plan.MapRowAnalysis(n, child)
	}
	return plan.MapLexicalChildren(node, nil, child)
}

// plTemplateFill reads the current inputs of one evaluation.
type plTemplateFill struct {
	frame      *proc.PLFrame
	assignment *analyze.PLAssignment
	child      func(expr.Expr) (expr.Expr, bool, error)
}

// fill returns the template's expression over the frame's current values. It
// returns errPLTemplateMiss when an input needs a new analysis, which then
// reports any failure to read it.
func (t *plTemplate) fill(frame *proc.PLFrame, assignment *analyze.PLAssignment) (expr.Expr, error) {
	if assignment != nil && assignment.Usage != t.assignment || assignment == nil && t.assignment != (sqltype.Usage{}) {
		return nil, errPLTemplateMiss
	}
	f := plTemplateFill{frame: frame, assignment: assignment}
	f.child = f.node
	node, _, err := f.node(t.expression)
	return node, err
}

func (f *plTemplateFill) node(node expr.Expr) (expr.Expr, bool, error) {
	local, ok := node.(plan.PLLocalExpr)
	if !ok {
		return mapPLExpression(node, f.child)
	}
	slot := local.Source.Slot
	switch local.Source.Kind {
	case plan.PLVariableSource:
		local.Value = f.frame.Values[slot]
	case plan.PLSearchSource:
		if slot >= len(f.frame.Searches) || f.frame.Searches[slot].Usage != local.Usage {
			return nil, false, errPLTemplateMiss
		}
		local.Value = f.frame.Searches[slot].Value
	case plan.PLAssignmentSource:
		if f.assignment == nil {
			return nil, false, errPLTemplateMiss
		}
		local.Value = f.assignment.Current
	case plan.PLRecordFieldSource:
		value, err := f.recordField(local)
		if err != nil {
			return nil, false, err
		}
		local.Value = value
	}
	if local.Value.Type() != local.Usage.Type {
		return nil, false, errPLTemplateMiss
	}
	return local, true, nil
}

// recordField reads a field by name from the record's current value. A record
// that is unassigned, lacks the field or has it in another type is a miss.
func (f *plTemplateFill) recordField(local plan.PLLocalExpr) (sqltype.Value, error) {
	record := f.frame.Values[local.Source.Slot]
	if record.Type() == nil {
		return sqltype.Value{}, errPLTemplateMiss
	}
	shape := record.Type().BaseType()
	for i := range shape.CompositeLen() {
		member := shape.CompositeMember(i)
		if member.Name != local.Source.Field {
			continue
		}
		if member.Usage.Type != local.Usage.Type {
			break
		}
		if record.IsNull() {
			return sqltype.ResultNull(local.Usage), nil
		}
		return record.CompositeField(i), nil
	}
	return sqltype.Value{}, errPLTemplateMiss
}

// bind returns the analyzed query over the filled expression.
func (t *plTemplate) bind(expression expr.Expr, input sqltype.InputEnvironment) analyze.Binding {
	binding := t.binding
	query, project := *binding.Query, *binding.Query.Root.(*plan.ProjectNode)
	project.Expressions = []expr.Expr{expression}
	query.Root = &project
	binding.Query, binding.Resolvers = &query, analyze.NewResolverInputs(input)
	return binding
}

// firstUserOID is PostgreSQL's FirstNormalObjectId.
const firstUserOID = 16384

// plDirectExpression reports whether an expression can run in the caller's
// scope without a statement: it is immutable, calls builtin functions only and
// converts to no domain, so it needs no snapshot, volatility policy or nested
// activation. Types whose codecs read the catalog also keep the statement.
func plDirectExpression(root expr.Expr) bool {
	direct := true
	var visit func(node expr.Expr, base bool)
	visit = func(node expr.Expr, base bool) {
		if node == nil || !direct {
			return
		}
		direct = plDirectNode(node, base)
		_, field := node.(plan.FieldExpr)
		plan.ExpressionChildren(node, func(child expr.Expr) { visit(child, field) })
	}
	visit(root, false)
	return direct
}

func plDirectNode(node expr.Expr, base bool) bool {
	p := node.Properties()
	if p.Volatility != expr.Immutable || p.RowDependent || p.StageDependent || p.DomainDependent || p.RuntimeDomainConversion {
		return false
	}
	_, local := node.(plan.PLLocalExpr)
	if base {
		return local // The whole composite is only a field's container.
	}
	if !plDirectType(node.ResultUsage().Type) {
		return false
	}
	reference := expr.InfoOf(node).RoutineReference
	if reference != nil && reference.RoutineOID() >= firstUserOID {
		return false
	}
	switch node.(type) {
	case plan.PLLocalExpr, plan.LiteralExpr, plan.CaseExpr, plan.CaseTestExpr, plan.ConditionalExpr,
		plan.LogicalExpr, plan.ComparisonExpr, plan.RowComparisonExpr,
		plan.DistinctExpr, plan.NullTestExpr, plan.TruthTestExpr, plan.ArithmeticExpr, plan.BitwiseExpr, plan.LikeExpr,
		plan.CoercionExpr, plan.CollationExpr, plan.ArrayExpr, plan.SubscriptExpr, plan.ScalarArrayComparisonExpr,
		plan.SelectedOperatorExpr, plan.FieldExpr, functions.Timezone:
		return true
	case expr.Composite:
		return reference != nil
	}
	return false
}

func plDirectType(typ *sqltype.Descriptor) bool {
	return typ.Concrete() && typ.IsBuiltin() && !typ.IsDomain() && !typ.IsComposite() &&
		typ.ID() != sqltype.Record && typ.ID() != sqltype.XML &&
		!sqltype.IsFTS(typ.ID()) && !typ.ContainsCatalogIdentifier()
}
