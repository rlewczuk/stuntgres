package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// DblinkQuery retains only the selected overload and its typed operands.
// The two-argument overloads differ in their final formal type.
type DblinkQuery struct {
	expr.Info
	Args        [3]expr.Expr
	Count       int
	failureFlag bool
}

func (n DblinkQuery) Signature() string {
	switch n.Count {
	case 1:
		if !n.failureFlag {
			return "25"
		}
	case 2:
		if n.failureFlag {
			return "25,16"
		}
		return "25,25"
	case 3:
		if n.failureFlag {
			return "25,25,16"
		}
	}
	return "invalid"
}

func (n DblinkQuery) argumentType(i int) sqltype.ID {
	if n.failureFlag && i == n.Count-1 {
		return sqltype.Bool
	}
	return sqltype.Text
}

func bindDblinkQuery(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var small [3]Argument
	operands := small[:]
	if len(raw.Args) > len(small) {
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
	routine, err := b.InstalledRoutine(raw.Name, DblinkExtension, "")
	if err != nil {
		return nil, err
	}
	declaration, ok := routine.(interface{ DblinkQuerySignature() string })
	if !ok || raw.ResolutionOnly || raw.Variadic || raw.Star || len(raw.ArgNames) != 0 {
		return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
	}
	signature := declaration.DblinkQuerySignature()
	call := DblinkQuery{Count: len(operands), failureFlag: signature == "25,16" || signature == "25,25,16"}
	if signature != call.Signature() || signature == "invalid" {
		return nil, fmt.Errorf("stuntgres: invalid selected dblink signature")
	}
	if err := routine.Validate(); err != nil {
		return nil, err
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	properties := expr.Properties{Volatility: expr.Volatile, StageDependent: true}
	for i, arg := range operands {
		call.Args[i], err = b.CoerceArgument(arg, CoercionRequest{Intent: DirectFormalArgument, Target: b.Type(call.argumentType(i)).Usage()})
		if err != nil {
			return nil, err
		}
		properties = expr.MergeProperties(properties, call.Args[i].Properties())
	}
	call.Info = b.Info(sqltype.DeferredRecord().Usage(), raw.Pos, properties)
	return routine.Attach(call)
}

func (DblinkQuery) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, sqlstate.New("0A000", "set-valued function called in context that cannot accept a set")
}

func (n DblinkQuery) Children() []expr.Expr {
	if n.Count < 1 || n.Count > len(n.Args) {
		return nil
	}
	return n.Args[:n.Count:n.Count]
}

func (n DblinkQuery) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Signature() == "invalid" || len(children) != n.Count {
		return nil, fmt.Errorf("stuntgres: invalid dblink query arity")
	}
	for i, child := range children {
		if child == nil || child.ResultUsage().Type == nil || child.ResultUsage().Type.ID() != n.argumentType(i) {
			return nil, fmt.Errorf("stuntgres: invalid dblink query argument")
		}
	}
	n.Info = info
	copy(n.Args[:], children)
	return n, nil
}

func (DblinkQuery) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (DblinkQuery) PlanningFold() expr.Fold              { return expr.FoldNever }
func (DblinkQuery) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (DblinkQuery) SourceAllowed() (bool, bool)          { return true, true }
