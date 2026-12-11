package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type dblinkConnectionOperation uint8

const (
	DblinkConnect dblinkConnectionOperation = iota
	DblinkConnectU
	DblinkDisconnect
	DblinkConnections
	DblinkExec
)

func (op dblinkConnectionOperation) Name() string {
	switch op {
	case DblinkConnect:
		return "dblink_connect"
	case DblinkConnectU:
		return "dblink_connect_u"
	case DblinkDisconnect:
		return "dblink_disconnect"
	case DblinkConnections:
		return "dblink_get_connections"
	case DblinkExec:
		return "dblink_exec"
	}
	return ""
}

// DblinkConnection retains an operation and at most three typed operands, never
// a provider, owner, connection, conninfo value or caller authority.
type DblinkConnection struct {
	expr.Info
	Operation   dblinkConnectionOperation
	Args        [3]expr.Expr
	Count       int
	ExecHasFlag bool // The selected declaration ends in BOOL, regardless of its value.
}

func (n DblinkConnection) validShape() bool {
	if n.ExecHasFlag && n.Operation != DblinkExec {
		return false
	}
	switch n.Operation {
	case DblinkConnect, DblinkConnectU:
		return n.Count == 1 || n.Count == 2
	case DblinkDisconnect:
		return n.Count == 0 || n.Count == 1
	case DblinkConnections:
		return n.Count == 0
	case DblinkExec:
		if n.ExecHasFlag {
			return n.Count == 2 || n.Count == 3
		}
		return n.Count == 1 || n.Count == 2
	}
	return false
}

func (n DblinkConnection) argumentType(i int) sqltype.ID {
	if n.ExecHasFlag && i == n.Count-1 {
		return sqltype.Bool
	}
	return sqltype.Text
}

func (n DblinkConnection) Signature() string {
	if !n.validShape() {
		return "invalid"
	}
	switch n.Count {
	case 0:
		return ""
	case 1:
		return "25"
	case 2:
		if n.ExecHasFlag {
			return "25,16"
		}
		return "25,25"
	case 3:
		return "25,25,16"
	}
	return "invalid"
}
func (n DblinkConnection) ResultOID() uint32 {
	if n.Operation == DblinkConnections {
		return 1009
	}
	return 25
}
func bindDblinkConnection(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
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
	var call DblinkConnection
	call.Count = len(operands)
	switch raw.Name.Parts[len(raw.Name.Parts)-1].Text {
	case "dblink_connect":
		call.Operation = DblinkConnect
	case "dblink_connect_u":
		call.Operation = DblinkConnectU
	case "dblink_disconnect":
		call.Operation = DblinkDisconnect
	case "dblink_get_connections":
		call.Operation = DblinkConnections
	case "dblink_exec":
		call.Operation = DblinkExec
	default:
		return nil, fmt.Errorf("stuntgres: invalid dblink connection binding")
	}
	signature := ""
	if call.Operation != DblinkExec {
		signature = call.Signature()
	}
	routine, err := b.InstalledRoutine(raw.Name, DblinkExtension, signature)
	if err != nil {
		return nil, err
	}
	valid := routine != nil && !raw.ResolutionOnly && !raw.Variadic && !raw.Star && len(raw.ArgNames) == 0
	if valid && call.Operation == DblinkExec {
		declaration, ok := routine.(interface{ DblinkExecSignature() string })
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing dblink_exec declaration")
		}
		selectedSignature := declaration.DblinkExecSignature()
		call.ExecHasFlag = selectedSignature == "25,16" || selectedSignature == "25,25,16"
		signature = call.Signature()
		valid = signature == selectedSignature
	}
	var formals [3]sqltype.Usage
	if valid && signature != "invalid" {
		for i, arg := range operands {
			formal := b.Type(call.argumentType(i)).Usage()
			formals[i] = formal
			if arg.Usage.Type != nil {
				if _, err := sqltype.PlanCoercion(arg.Usage, formal, sqltype.Implicit); err != nil {
					valid = false
					break
				}
			}
		}
	} else {
		valid = false
	}
	if !valid {
		return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
	}
	if err := routine.Validate(); err != nil {
		return nil, err
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	properties := expr.Properties{Volatility: expr.Volatile, StageDependent: true}
	for i, arg := range operands {
		call.Args[i], err = b.CoerceArgument(arg, CoercionRequest{Intent: DirectFormalArgument, Target: formals[i]})
		if err != nil {
			return nil, err
		}
		properties = expr.MergeProperties(properties, call.Args[i].Properties())
	}
	call.Info = b.Info(b.Type(sqltype.ID(call.ResultOID())).Usage(), raw.Pos, properties)
	return routine.Attach(call)
}
func (DblinkConnection) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, fmt.Errorf("stuntgres: dblink connection requires installed invocation authority")
}
func (n DblinkConnection) Children() []expr.Expr {
	if n.Count < 0 || n.Count > len(n.Args) {
		return nil
	}
	return n.Args[:n.Count:n.Count]
}
func (n DblinkConnection) ValidateArguments(children []expr.Expr) error {
	if !n.validShape() || len(children) != n.Count {
		return fmt.Errorf("stuntgres: invalid dblink connection arity")
	}
	for i, child := range children {
		if child == nil || child.ResultUsage().Type == nil || child.ResultUsage().Type.BaseType().ID() != n.argumentType(i) {
			return fmt.Errorf("stuntgres: invalid dblink connection argument")
		}
	}
	return nil
}
func (n DblinkConnection) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := n.ValidateArguments(children); err != nil {
		return nil, err
	}
	n.Info = info
	copy(n.Args[:], children)
	clear(n.Args[n.Count:])
	return n, nil
}
func (DblinkConnection) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (DblinkConnection) PlanningFold() expr.Fold              { return expr.FoldNever }
func (DblinkConnection) SourceAllowed() (bool, bool)          { return true, false }
func (n DblinkConnection) StrictNull() expr.Strict {
	if n.Operation == DblinkConnections {
		return expr.StrictNone
	}
	return expr.StrictAfterBare
}
func (DblinkConnection) PreflightFold() expr.Preflight { return expr.PreflightChildren }
func (n DblinkConnection) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return expr.WrittenOperands{Args: n.Children(), Count: n.Count}, kind == expr.WrittenFunction, nil
}
func (n DblinkConnection) JumbleFields(s expr.StatementFields) {
	s.JumbleText("functions.DblinkConnection")
	s.JumbleText(n.Operation.Name())
	s.JumbleText(n.Signature())
}
