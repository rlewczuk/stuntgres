package viewcmds

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// ViewHost is the family host of the view, rule, policy and trigger
// decisions: it implements view.Host and view.CreateHost, with
// BindPolicyExpression in policy_expression.go. The decisions made before a
// stage exists get a host with no stage: none of the view.Host methods reads
// it. StageRowType, DisplaceAssociatedArray, TemporaryOwner and
// ReownDisplacedTypes come from TableHost;
// ResolveRelation and SelectFunction from DDLHost.
type ViewHost struct {
	tablecmds.TableHost
}

// newViewHost returns the view family host of one statement; see
// tablecmds.NewTableHost.
func newViewHost(e *core.Engine, op *session.Operation, stage *core.CatalogStage) ViewHost {
	return ViewHost{tablecmds.NewTableHost(e, op, stage)}
}

var (
	_ view.Host       = ViewHost{}
	_ view.CreateHost = ViewHost{}
)

func (h ViewHost) DescribeRule(
	a ddl.Authority,
	stmt parser.Statement,
	target ids.ObjectRef,
	input sqltype.InputEnvironment,
	ns *analyze.RuleNamespace,
) (analyze.Binding, error) {
	return core.DescribeWithRule(h.Op.Context(), h.E.AnalysisHost(h.Op), stmt, core.DDLAuthorityOf(a), target, input, nil, nil, ns)
}

func (h ViewHost) BindRuleCondition(
	a ddl.Authority,
	ns *analyze.RuleNamespace,
	raw parser.Expr,
	input sqltype.InputEnvironment,
) (expr.Expr, *parser.Select, analyze.Binding, error) {
	return h.bindPseudoRowCondition(a, ns, raw, input, "WHERE")
}

// BindTriggerWhen shares scalar capture/freeze inputs with rule conditions, but
// owns an explicit trigger namespace and WHEN diagnostic context.
func (h ViewHost) BindTriggerWhen(
	a ddl.Authority,
	ns *analyze.RuleNamespace,
	raw parser.Expr,
	input sqltype.InputEnvironment,
) (expr.Expr, *parser.Select, analyze.Binding, error) {
	return h.bindPseudoRowCondition(a, ns, raw, input, "trigger WHEN condition")
}

func (h ViewHost) bindPseudoRowCondition(
	a ddl.Authority,
	ns *analyze.RuleNamespace,
	raw parser.Expr,
	input sqltype.InputEnvironment,
	clause string,
) (expr.Expr, *parser.Select, analyze.Binding, error) {
	auth := core.DDLAuthorityOf(a)
	binder := core.NewExpressionBinder(h.Op.Context(), h.E, input, h.Op, nil)
	return core.BindPseudoRowCondition(binder, &auth, ns, raw, clause)
}
