package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type DblinkCursorOperation uint8

const (
	DblinkOpen DblinkCursorOperation = iota
	DblinkClose
)

func (op DblinkCursorOperation) Name() string {
	switch op {
	case DblinkOpen:
		return "dblink_open"
	case DblinkClose:
		return "dblink_close"
	}
	return ""
}

// DblinkCursor retains a scalar cursor operation (dblink_open or dblink_close)
// and its typed operands, never a provider, owner, connection or authority.
type DblinkCursor struct {
	expr.Info
	Operation DblinkCursorOperation
	Args      [4]expr.Expr
	Count     int
	HasFlag   bool
}

func (n DblinkCursor) Signature() string {
	switch n.Operation {
	case DblinkOpen:
		switch n.Count {
		case 2:
			if !n.HasFlag {
				return "25,25"
			}
		case 3:
			if n.HasFlag {
				return "25,25,16"
			}
			return "25,25,25"
		case 4:
			if n.HasFlag {
				return "25,25,25,16"
			}
		}
	case DblinkClose:
		switch n.Count {
		case 1:
			if !n.HasFlag {
				return "25"
			}
		case 2:
			if n.HasFlag {
				return "25,16"
			}
			return "25,25"
		case 3:
			if n.HasFlag {
				return "25,25,16"
			}
		}
	}
	return "invalid"
}

func (n DblinkCursor) Named() bool {
	switch n.Operation {
	case DblinkOpen:
		return (n.Count == 3 && !n.HasFlag) || (n.Count == 4 && n.HasFlag)
	case DblinkClose:
		return (n.Count == 2 && !n.HasFlag) || (n.Count == 3 && n.HasFlag)
	}
	return false
}

func (n DblinkCursor) ArgumentType(i int) sqltype.ID {
	if n.HasFlag && i == n.Count-1 {
		return sqltype.Bool
	}
	return sqltype.Text
}

func bindDblinkCursor(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var small [4]Argument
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
	declaration, ok := routine.(interface{ DblinkCursorDeclaration() (string, string) })
	if !ok || raw.ResolutionOnly || raw.Variadic || raw.Star || len(raw.ArgNames) != 0 {
		return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
	}
	symbol, signature := declaration.DblinkCursorDeclaration()
	var call DblinkCursor
	call.Count = len(operands)
	switch symbol {
	case "dblink_open":
		call.Operation = DblinkOpen
		call.HasFlag = signature == "25,25,16" || signature == "25,25,25,16"
	case "dblink_close":
		call.Operation = DblinkClose
		call.HasFlag = signature == "25,16" || signature == "25,25,16"
	default:
		return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
	}
	if signature != call.Signature() || signature == "invalid" {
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
		call.Args[i], err = b.CoerceArgument(arg, CoercionRequest{Intent: DirectFormalArgument, Target: b.Type(call.ArgumentType(i)).Usage()})
		if err != nil {
			return nil, err
		}
		properties = expr.MergeProperties(properties, call.Args[i].Properties())
	}
	call.Info = b.Info(b.Type(sqltype.Text).Usage(), raw.Pos, properties)
	return routine.Attach(call)
}

func (DblinkCursor) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, fmt.Errorf("stuntgres: dblink cursor requires installed invocation authority")
}

func (n DblinkCursor) Children() []expr.Expr {
	if n.Count < 1 || n.Count > len(n.Args) {
		return nil
	}
	return n.Args[:n.Count:n.Count]
}

func (n DblinkCursor) ValidateArguments(children []expr.Expr) error {
	if n.Signature() == "invalid" || len(children) != n.Count {
		return fmt.Errorf("stuntgres: invalid dblink cursor arity")
	}
	for i, child := range children {
		if child == nil || child.ResultUsage().Type == nil || child.ResultUsage().Type.BaseType().ID() != n.ArgumentType(i) {
			return fmt.Errorf("stuntgres: invalid dblink cursor argument")
		}
	}
	return nil
}

func (n DblinkCursor) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := n.ValidateArguments(children); err != nil {
		return nil, err
	}
	n.Info = info
	copy(n.Args[:], children)
	return n, nil
}

func (DblinkCursor) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (DblinkCursor) PlanningFold() expr.Fold              { return expr.FoldNever }
func (DblinkCursor) SourceAllowed() (bool, bool)          { return true, false }
func (DblinkCursor) StrictNull() expr.Strict              { return expr.StrictAfterBare }
func (DblinkCursor) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (n DblinkCursor) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return expr.WrittenOperands{Args: n.Children(), Count: n.Count}, kind == expr.WrittenFunction, nil
}
func (n DblinkCursor) JumbleFields(s expr.StatementFields) {
	s.JumbleText("functions.DblinkCursor")
	s.JumbleText(n.Operation.Name())
	s.JumbleText(n.Signature())
}

// DblinkFetch retains the selected dblink_fetch overload and its typed operands.
type DblinkFetch struct {
	expr.Info
	Args    [4]expr.Expr
	Count   int
	HasFlag bool
}

func (n DblinkFetch) Signature() string {
	switch n.Count {
	case 2:
		if !n.HasFlag {
			return "25,23"
		}
	case 3:
		if n.HasFlag {
			return "25,23,16"
		}
		return "25,25,23"
	case 4:
		if n.HasFlag {
			return "25,25,23,16"
		}
	}
	return "invalid"
}

func (n DblinkFetch) Named() bool {
	return (n.Count == 3 && !n.HasFlag) || (n.Count == 4 && n.HasFlag)
}

func (n DblinkFetch) ArgumentType(i int) sqltype.ID {
	if n.HasFlag && i == n.Count-1 {
		return sqltype.Bool
	}
	countIndex := n.Count - 1
	if n.HasFlag {
		countIndex--
	}
	if i == countIndex {
		return sqltype.Int4
	}
	return sqltype.Text
}

func bindDblinkFetch(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var small [4]Argument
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
	declaration, ok := routine.(interface{ DblinkCursorDeclaration() (string, string) })
	if !ok || raw.ResolutionOnly || raw.Variadic || raw.Star || len(raw.ArgNames) != 0 {
		return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
	}
	symbol, signature := declaration.DblinkCursorDeclaration()
	if symbol != "dblink_fetch" {
		return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
	}
	call := DblinkFetch{
		Count:   len(operands),
		HasFlag: signature == "25,23,16" || signature == "25,25,23,16",
	}
	if signature != call.Signature() || signature == "invalid" {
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
		call.Args[i], err = b.CoerceArgument(arg, CoercionRequest{Intent: DirectFormalArgument, Target: b.Type(call.ArgumentType(i)).Usage()})
		if err != nil {
			return nil, err
		}
		properties = expr.MergeProperties(properties, call.Args[i].Properties())
	}
	call.Info = b.Info(sqltype.DeferredRecord().Usage(), raw.Pos, properties)
	return routine.Attach(call)
}

func (DblinkFetch) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, sqlstate.New("0A000", "set-valued function called in context that cannot accept a set")
}

func (n DblinkFetch) Children() []expr.Expr {
	if n.Count < 2 || n.Count > len(n.Args) {
		return nil
	}
	return n.Args[:n.Count:n.Count]
}

func (n DblinkFetch) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Signature() == "invalid" || len(children) != n.Count {
		return nil, fmt.Errorf("stuntgres: invalid dblink_fetch arity")
	}
	for i, child := range children {
		if child == nil || child.ResultUsage().Type == nil || child.ResultUsage().Type.ID() != n.ArgumentType(i) {
			return nil, fmt.Errorf("stuntgres: invalid dblink_fetch argument")
		}
	}
	n.Info = info
	copy(n.Args[:], children)
	return n, nil
}

func (DblinkFetch) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (DblinkFetch) PlanningFold() expr.Fold              { return expr.FoldNever }
func (DblinkFetch) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (DblinkFetch) SourceAllowed() (bool, bool)          { return true, true }
