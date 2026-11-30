package plan

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// PostgresFDWConnectionExpr owns the selected installed declaration and typed
// operands. It retains no statement authority or physical connection state.
type PostgresFDWConnectionExpr struct {
	expr.Info
	Ref       ids.ObjectRef
	Operation catalog.PostgresFDWConnectionOperation
	Args      []expr.Expr
	Defaulted bool
}

func (n PostgresFDWConnectionExpr) ValidateStoredProvider() error {
	p, ok := n.RoutineReference.(*catalog.Procedure)
	if !ok || p == nil || !p.Origin.Valid(p.Address()) || p.Origin.Installation.Provider != "postgres_fdw" ||
		p.Foreign != nil || !p.Strict || p.Volatility != expr.Volatile || n.Properties().Volatility != expr.Volatile ||
		n.Ref == (ids.ObjectRef{}) || n.Ref.Address != p.Address() || n.Usage.Type == nil || ids.OID(n.Usage.Type.ID()) != p.Result ||
		p.Installed.ReturnsSet != (n.Operation == catalog.PostgresFDWList) {
		return fmt.Errorf("stuntgres: invalid installed postgres_fdw connection call")
	}
	if n.Defaulted && n.Operation != catalog.PostgresFDWList {
		return fmt.Errorf("stuntgres: invalid postgres_fdw connection default")
	}
	switch n.Operation {
	case catalog.PostgresFDWList:
		outputs := p.OutputDeclaration()
		if p.Signature != "16" || p.Result != 2249 || outputs == nil || outputs.Inputs() != 1 ||
			!n.argType(sqltype.Bool) || !n.Usage.Type.IsComposite() || n.Usage.Type.CompositeLen() != outputs.Len() {
			break
		}
		for i := range outputs.Len() {
			member := n.Usage.Type.CompositeMember(i)
			if member.Attribute != int32(i+1) || member.Name != outputs.Name(i+outputs.Inputs()) ||
				member.Usage.Type == nil || ids.OID(member.Usage.Type.ID()) != outputs.Type(i) || member.Usage != member.Usage.Type.Usage() {
				return fmt.Errorf("stuntgres: invalid postgres_fdw connection record shape")
			}
		}
		if n.Defaulted {
			literal, ok := n.Args[0].(LiteralExpr)
			if !ok || literal.Value.Type() != literal.Usage.Type || literal.Value.IsNull() {
				return fmt.Errorf("stuntgres: invalid postgres_fdw connection default")
			}
			if value, err := literal.Value.Boolean(); err != nil || value {
				return fmt.Errorf("stuntgres: invalid postgres_fdw connection default")
			}
		}
		return nil
	case catalog.PostgresFDWDisconnect:
		if p.Signature == "25" && p.Result == ids.OID(sqltype.Bool) && n.argType(sqltype.Text) {
			return nil
		}
	case catalog.PostgresFDWDisconnectAll:
		if p.Signature == "" && p.Result == ids.OID(sqltype.Bool) && len(n.Args) == 0 {
			return nil
		}
	}
	return fmt.Errorf("stuntgres: invalid postgres_fdw connection call shape")
}

func (n PostgresFDWConnectionExpr) argType(id sqltype.ID) bool {
	return len(n.Args) == 1 && n.Args[0] != nil && n.Args[0].ResultUsage().Type != nil && n.Args[0].ResultUsage().Type.ID() == id
}

func (n PostgresFDWConnectionExpr) ObjectReference() ids.ObjectRef { return n.Ref }
func (n PostgresFDWConnectionExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}
func (n PostgresFDWConnectionExpr) Rereference(operands expr.ReferenceOperands, ref ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args, n.Ref = operands.Args, ref
	return n, err
}

func (n PostgresFDWConnectionExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, ok := ctx.(interface {
		EvalPostgresFDWConnection(PostgresFDWConnectionExpr) (sqltype.Value, error)
	})
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing postgres_fdw connection runtime")
	}
	return runtime.EvalPostgresFDWConnection(n)
}
func (n PostgresFDWConnectionExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	if n.Operation != catalog.PostgresFDWList {
		return expr.EvaluatedSource(n.Eval(ctx))
	}
	runtime, ok := ctx.(interface {
		OpenPostgresFDWConnections(PostgresFDWConnectionExpr) (expr.SourceCursor, error)
	})
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing postgres_fdw connection source runtime")
	}
	return runtime.OpenPostgresFDWConnections(n)
}
func (PostgresFDWConnectionExpr) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (PostgresFDWConnectionExpr) PlanningFold() expr.Fold              { return expr.FoldNever }
func (PostgresFDWConnectionExpr) PreflightFold() expr.Preflight        { return expr.PreflightKeep }

// Strictness is handled at invocation, not by StrictFolding: that shortcut
// can erase the set occurrence or skip current routine admission for a scalar.
func (n PostgresFDWConnectionExpr) SourceAllowed() (bool, bool) {
	switch n.Operation {
	case catalog.PostgresFDWList:
		return true, true
	case catalog.PostgresFDWDisconnect, catalog.PostgresFDWDisconnectAll:
		return true, false
	default:
		return false, false
	}
}
func (n PostgresFDWConnectionExpr) Children() []expr.Expr { return n.Args }
func (n PostgresFDWConnectionExpr) sameCall(other PostgresFDWConnectionExpr) bool {
	return n.Ref == other.Ref && n.Operation == other.Operation && n.RoutineReference == other.RoutineReference &&
		len(n.Args) == len(other.Args) && sqltype.SameRecordUsage(n.Usage, other.Usage)
}
func (n PostgresFDWConnectionExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(PostgresFDWConnectionExpr)
	return ok && n.sameCall(o) && n.Occurrence == o.Occurrence && n.Source == o.Source
}
func (n PostgresFDWConnectionExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(PostgresFDWConnectionExpr)
	if !ok || !n.sameCall(o) {
		return false
	}
	for i, arg := range n.Args {
		if !same(arg, o.Args[i]) {
			return false
		}
	}
	return true
}
func (n PostgresFDWConnectionExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if info.RoutineReference != n.RoutineReference {
		return nil, fmt.Errorf("stuntgres: postgres_fdw connection call lost installed identity")
	}
	n.Info, n.Args = info, children
	return n, n.ValidateStoredProvider()
}
func (n PostgresFDWConnectionExpr) Render() (expr.Rendering, error) {
	if err := n.ValidateStoredProvider(); err != nil {
		return expr.Rendering{}, err
	}
	name := n.RoutineReference.(*catalog.Procedure).Name()
	var args []expr.RenderArg
	if len(n.Args) != 0 && !n.Defaulted {
		args = []expr.RenderArg{{Expr: n.Args[0]}}
	}
	return expr.Rendering{Tree: "PostgresFDW " + name, Inputs: n.Args, Form: expr.FormCall, Name: name, Quote: expr.QuoteIdentifier, Args: args}, nil
}
func (n PostgresFDWConnectionExpr) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	args := n.Args
	if n.Defaulted {
		args = nil
	}
	return expr.WrittenOperands{Args: args, Count: len(args), SelectedImplicit: true}, true, n.ValidateStoredProvider()
}
func (n PostgresFDWConnectionExpr) JumbleFields(s expr.StatementFields) {
	s.JumbleText("plan.PostgresFDWConnectionExpr")
	s.JumbleUint64(uint64(n.Operation))
}
