package exec

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

var _ functions.InputValidityRuntime = (*Context)(nil)

func (c *Context) CheckTypeInput(value, typeName string) (*sqlstate.Error, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: missing type-input authority")
	}
	return host.CheckTypeInput(c, value, typeName)
}

// Imported parameters remain Execute-owned. This predicate inspects structure
// and availability only, never evaluates a child again or freezes its value.
func OverlapsExecutionConstant(node expr.Expr, c *Context) bool {
	switch n := node.(type) {
	case plan.LiteralExpr:
		return true
	case plan.ParameterExpr:
		return n.Number > 0 && n.Number <= len(c.Parameters)
	case plan.ColumnExpr, plan.GroupExpr, plan.AggregateExpr, plan.GroupingExpr, plan.SubqueryExpr:
		return false
	}
	if PlannedVolatility(node) != expr.Immutable {
		return false
	}
	found, constant := false, true
	plan.ExpressionChildren(node, func(child expr.Expr) { found = true; constant = constant && OverlapsExecutionConstant(child, c) })
	return found && constant
}

// FunctionJSONPathNotice borrows the current execution, not a prepared owner.
func (c *Context) FunctionJSONPathNotice(notice sqlstate.Error) {
	if host, ok := c.LiveHost().(interface{ JSONPathNotice(sqlstate.Error) }); ok {
		host.JSONPathNotice(notice)
	}
}

// FunctionRegexExecution is the expr.Context capability that lends regex
// nodes the statement's physical regex executor.
func (c *Context) FunctionRegexExecution() *sqltype.PGRegexExecution {
	if host := c.LiveHost(); host != nil {
		return host.FunctionRegexExecution()
	}
	return &c.PGRegex
}

var _ functions.SequenceRuntime = (*Context)(nil)

// SequenceAuthority installs the evaluation frame (cancellation and any
// active domain-check input) and requires the current statement's authority
// before a sequence call demands its arguments.
func (c *Context) SequenceAuthority() error {
	if err := EvaluationContext(c); err != nil {
		return err
	}
	if c.LiveHost() == nil {
		return fmt.Errorf("stuntgres: sequence call lacks statement authority")
	}
	return nil
}

// Sequence resolves the current statement owner, never a prepared owner. The
// provider is fenced against catalog replacement before and after its
// RowExclusive lock; ACL, read-only admission, the generator and the
// physical-session memory are read under Engine.mu after the lock is held.
func (c *Context) Sequence(request functions.SequenceRequest) (int64, error) {
	if InParallelOperation(c.Context) && (request.Name == "nextval" || request.Name == "setval") {
		return 0, sqlstate.New("25000", "cannot execute "+request.Name+"() during a parallel operation")
	}
	host := c.LiveHost()
	if host == nil {
		return 0, fmt.Errorf("stuntgres: sequence call lacks statement authority")
	}
	return host.Sequence(request)
}

var _ functions.XMLMappingRuntime = (*Context)(nil)

func (c *Context) MapXMLRows(op functions.XMLMappingOperation, args [5]sqltype.Value, result *sqltype.Descriptor, output sqltype.OutputEnvironment) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: XML row mapping lacks statement authority")
	}
	return host.MapXMLRows(c, op, args, result, output)
}
