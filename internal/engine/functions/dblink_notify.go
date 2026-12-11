package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

const DblinkNotifyName = "dblink_get_notify"

// DblinkNotify carries the bound overload, not a connection or drain authority.
type DblinkNotify struct {
	expr.Info
	Arg   expr.Expr
	Named bool
}

func (n DblinkNotify) Signature() string {
	if n.Named {
		return "25"
	}
	return ""
}

func bindDblinkNotify(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var single [1]Argument
	operands := single[:0]
	if len(raw.Args) > len(single) {
		operands = make([]Argument, len(raw.Args))
	} else {
		operands = operands[:len(raw.Args)]
	}
	for i, child := range raw.Args {
		arg, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: ComparisonArgument})
		if err != nil {
			return nil, err
		}
		operands[i] = arg
	}
	if err := ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	call := DblinkNotify{Named: len(operands) == 1}
	routine, err := b.InstalledRoutine(raw.Name, DblinkExtension, call.Signature())
	if err != nil {
		return nil, err
	}
	valid := routine != nil && !raw.ResolutionOnly && !raw.Variadic && len(operands) <= 1 &&
		(len(raw.ArgNames) == 0 || call.Named && len(raw.ArgNames) == 1 && raw.ArgNames[0].Text == "conname")
	formal := b.Type(sqltype.Text).Usage()
	if valid && call.Named && operands[0].Usage.Type != nil {
		_, err = sqltype.PlanCoercion(operands[0].Usage, formal, sqltype.Implicit)
		valid = err == nil
	}
	if !valid {
		return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
	}
	if err := routine.Validate(); err != nil {
		return nil, err
	}
	if raw.Star {
		name := qualifiedName(raw.Name)
		return nil, expr.ErrorAt("42809", name+"(*) specified, but "+name+" is not an aggregate function", raw.Pos)
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	properties := expr.Properties{Volatility: expr.Volatile, StageDependent: true}
	if call.Named {
		call.Arg, err = b.CoerceArgument(operands[0], CoercionRequest{Intent: DirectFormalArgument, Target: formal})
		if err != nil {
			return nil, err
		}
		properties = expr.MergeProperties(properties, call.Arg.Properties())
	}
	// Attachment completes the shape from the installed OUT declaration.
	call.Info = b.Info(b.Type(2249).Usage(), raw.Pos, properties)
	return routine.Attach(call)
}

func (DblinkNotify) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, fmt.Errorf("stuntgres: dblink_get_notify requires a source invocation")
}

func (n DblinkNotify) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	if !n.Named {
		return expr.WrittenOperands{}, true, nil
	}
	return expr.WrittenOperands{Inline: [2]expr.Expr{n.Arg}, Count: 1, SelectedImplicit: true}, true, nil
}

func (n DblinkNotify) Children() []expr.Expr {
	if !n.Named {
		return nil
	}
	return []expr.Expr{n.Arg}
}

func (n DblinkNotify) ValidateArguments(children []expr.Expr) error {
	if !n.Named && n.Arg == nil && len(children) == 0 {
		return nil
	}
	if n.Named && len(children) == 1 && children[0] != nil {
		if t := children[0].ResultUsage().Type; t != nil && t.BaseType().ID() == sqltype.Text {
			return nil
		}
	}
	return fmt.Errorf("stuntgres: invalid dblink_get_notify arguments")
}

func (n DblinkNotify) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := n.ValidateArguments(children); err != nil {
		return nil, err
	}
	if !sqltype.SameRecordUsage(n.Usage, info.Usage) {
		return nil, fmt.Errorf("stuntgres: dblink_get_notify lost installed result shape")
	}
	n.Info = info
	if n.Named {
		n.Arg = children[0]
	}
	return n, nil
}

func (DblinkNotify) SourceAllowed() (bool, bool)          { return true, true }
func (DblinkNotify) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (DblinkNotify) PlanningFold() expr.Fold              { return expr.FoldNever }
func (DblinkNotify) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
