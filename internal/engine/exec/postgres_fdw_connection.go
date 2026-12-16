package exec

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// PostgresFDWRuntime is the live statement host's postgres_fdw connection
// service; core's statementHost implements it.
type PostgresFDWRuntime interface {
	// PostgresFDWConnections transfers a row-major snapshot using the call's
	// fixed record member descriptors.
	PostgresFDWConnections(n plan.PostgresFDWConnectionExpr, check bool) ([]sqltype.Value, error)
	PostgresFDWDisconnect(n plan.PostgresFDWConnectionExpr, name string) (bool, error)
}

// Argument evaluation is shared by scalar and set calls. A strict NULL leaves
// the typed invocation intact for admission but never enters a provider body.
func (r installedRuntime) postgresFDWConnectionArgument(n *plan.PostgresFDWConnectionExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	if err := n.ValidateStoredProvider(); err != nil {
		return sqltype.Value{}, err
	}
	captured := n.RoutineReference.(*catalog.Procedure)
	auth, current, err := admitInstalledCall(c, captured, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed postgres_fdw connection reference",
		func(view catalog.Read, current *catalog.Procedure) error {
			operation, err := extension.StockPostgresFDW.ConnectionOperation(view, current)
			if err != nil {
				return err
			}
			if operation != n.Operation {
				return fmt.Errorf("stuntgres: mismatched installed postgres_fdw connection operation")
			}
			return nil
		})
	if err != nil {
		return sqltype.Value{}, err
	}
	// The body still consumes the original selected descriptor and its recipe;
	// only the host callback takes this statement's current authority.
	var value sqltype.Value
	if len(n.Args) != 0 {
		value, err = n.Args[0].Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
		if value.Type() != n.Args[0].ResultUsage().Type {
			return sqltype.Value{}, fmt.Errorf("stuntgres: invalid postgres_fdw connection argument generation")
		}
	}
	n.Ref.Epoch = auth.Catalog.Epoch()
	n.RoutineReference = current
	return value, nil
}

func (r installedRuntime) EvalPostgresFDWConnection(n plan.PostgresFDWConnectionExpr) (sqltype.Value, error) {
	c := r.c
	if n.Operation == catalog.PostgresFDWList {
		return sqltype.Value{}, fmt.Errorf("stuntgres: postgres_fdw connection list requires source invocation")
	}
	bound := n.Info
	value, err := r.postgresFDWConnectionArgument(&n)
	if err != nil {
		return sqltype.Value{}, err
	}
	var args []sqltype.Value
	var name string
	if n.Operation == catalog.PostgresFDWDisconnect {
		if value.IsNull() {
			return sqltype.Null(n.Usage.Type), nil
		}
		name, err = value.Text()
		if err != nil {
			return sqltype.Value{}, err
		}
		args = []sqltype.Value{value}
	}
	body, err := bound.EnterRoutine(c, args)
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	host, ok := c.LiveHost().(PostgresFDWRuntime)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing postgres_fdw connection statement runtime")
	}
	closed, err := host.PostgresFDWDisconnect(n, name)
	if err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Boolean(n.Usage.Type, closed), nil
}

func (r installedRuntime) OpenPostgresFDWConnections(n plan.PostgresFDWConnectionExpr) (expr.SourceCursor, error) {
	c := r.c
	if n.Operation != catalog.PostgresFDWList {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: invalid postgres_fdw connection list operation")
	}
	bound := n.Info
	value, err := r.postgresFDWConnectionArgument(&n)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if value.IsNull() {
		return expr.OwnedSource(n.Usage.Type, nil), nil
	}
	check, err := value.Boolean()
	if err != nil {
		return expr.SourceCursor{}, err
	}
	body, err := bound.EnterRoutine(c, []sqltype.Value{value})
	if err != nil {
		return expr.SourceCursor{}, err
	}
	defer body.Leave()
	host, ok := c.LiveHost().(PostgresFDWRuntime)
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing postgres_fdw connection statement runtime")
	}
	fields, err := host.PostgresFDWConnections(n, check)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if len(fields)%n.Usage.Type.CompositeLen() != 0 {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: invalid postgres_fdw connection snapshot width")
	}
	return expr.NewSourceCursor(expr.SourceCursor{Type: n.Usage.Type, Values: fields, Advance: nextPostgresFDWConnection}), nil
}

func nextPostgresFDWConnection(_ context.Context, cursor *expr.SourceCursor) (sqltype.Value, bool, error) {
	if cursor.Position == len(cursor.Values) {
		return sqltype.Value{}, false, nil
	}
	start := cursor.Position
	cursor.Position += cursor.Type.CompositeLen()
	value, err := sqltype.OwnedCompositeValue(cursor.Type, cursor.Values[start:cursor.Position:cursor.Position])
	return value, err == nil, err
}
