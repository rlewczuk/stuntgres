package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type dblinkAsyncOperation uint8

const (
	DblinkSendQuery dblinkAsyncOperation = iota
	DblinkIsBusy
	DblinkCancelQuery
	DblinkErrorMessage
)

func (op dblinkAsyncOperation) Name() string {
	switch op {
	case DblinkSendQuery:
		return "dblink_send_query"
	case DblinkIsBusy:
		return "dblink_is_busy"
	case DblinkCancelQuery:
		return "dblink_cancel_query"
	case DblinkErrorMessage:
		return "dblink_error_message"
	}
	return ""
}

// DblinkAsync retains a scalar async operation and at most two typed operands,
// never a provider, owner, connection or caller authority.
type DblinkAsync struct {
	expr.Info
	Operation dblinkAsyncOperation
	Args      [2]expr.Expr
	Count     int
}

func (n DblinkAsync) Signature() string {
	switch n.Count {
	case 1:
		return "25"
	case 2:
		return "25,25"
	}
	return "invalid"
}

func (n DblinkAsync) ResultOID() uint32 {
	if n.Operation == DblinkCancelQuery || n.Operation == DblinkErrorMessage {
		return 25
	}
	return 23
}

func bindDblinkAsync(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var small [2]Argument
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
	var call DblinkAsync
	call.Count = len(operands)
	switch raw.Name.Parts[len(raw.Name.Parts)-1].Text {
	case "dblink_send_query":
		call.Operation = DblinkSendQuery
	case "dblink_is_busy":
		call.Operation = DblinkIsBusy
	case "dblink_cancel_query":
		call.Operation = DblinkCancelQuery
	case "dblink_error_message":
		call.Operation = DblinkErrorMessage
	default:
		return nil, fmt.Errorf("stuntgres: invalid dblink async binding")
	}
	routine, err := b.InstalledRoutine(raw.Name, DblinkExtension, call.Signature())
	if err != nil {
		return nil, err
	}
	valid := routine != nil && !raw.ResolutionOnly && !raw.Variadic && !raw.Star && len(raw.ArgNames) == 0
	switch call.Operation {
	case DblinkSendQuery:
		valid = valid && call.Count == 2
	case DblinkIsBusy, DblinkCancelQuery, DblinkErrorMessage:
		valid = valid && call.Count == 1
	}
	if valid {
		for _, arg := range operands {
			if arg.Usage.Type != nil {
				if _, err := sqltype.PlanCoercion(arg.Usage, b.Type(sqltype.Text).Usage(), sqltype.Implicit); err != nil {
					valid = false
					break
				}
			}
		}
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
		call.Args[i], err = b.CoerceArgument(arg, CoercionRequest{Intent: DirectFormalArgument, Target: b.Type(sqltype.Text).Usage()})
		if err != nil {
			return nil, err
		}
		properties = expr.MergeProperties(properties, call.Args[i].Properties())
	}
	call.Info = b.Info(b.Type(sqltype.ID(call.ResultOID())).Usage(), raw.Pos, properties)
	return routine.Attach(call)
}

func (DblinkAsync) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, fmt.Errorf("stuntgres: dblink async requires installed invocation authority")
}

func (n DblinkAsync) Children() []expr.Expr {
	if n.Count < 0 || n.Count > len(n.Args) {
		return nil
	}
	return n.Args[:n.Count:n.Count]
}

func (n DblinkAsync) ValidateArguments(children []expr.Expr) error {
	valid := n.Count >= 1 && n.Count <= 2 && n.Operation <= DblinkErrorMessage
	switch n.Operation {
	case DblinkSendQuery:
		valid = valid && n.Count == 2
	case DblinkIsBusy, DblinkCancelQuery, DblinkErrorMessage:
		valid = valid && n.Count == 1
	}
	if !valid || len(children) != n.Count {
		return fmt.Errorf("stuntgres: invalid dblink async arity")
	}
	for _, child := range children {
		if child == nil || child.ResultUsage().Type == nil || child.ResultUsage().Type.BaseType().ID() != sqltype.Text {
			return fmt.Errorf("stuntgres: invalid dblink async argument")
		}
	}
	return nil
}

func (n DblinkAsync) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := n.ValidateArguments(children); err != nil {
		return nil, err
	}
	n.Info = info
	copy(n.Args[:], children)
	return n, nil
}

func (DblinkAsync) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (DblinkAsync) PlanningFold() expr.Fold              { return expr.FoldNever }
func (DblinkAsync) SourceAllowed() (bool, bool)          { return true, false }
func (DblinkAsync) StrictNull() expr.Strict              { return expr.StrictAfterBare }
func (DblinkAsync) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (n DblinkAsync) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return expr.WrittenOperands{Args: n.Children(), Count: n.Count}, kind == expr.WrittenFunction, nil
}
func (n DblinkAsync) JumbleFields(s expr.StatementFields) {
	s.JumbleText("functions.DblinkAsync")
	s.JumbleText(n.Operation.Name())
	s.JumbleText(n.Signature())
}

// DblinkGetResult retains only the selected overload and its typed operands.
type DblinkGetResult struct {
	expr.Info
	Args        [2]expr.Expr
	Count       int
	failureFlag bool
}

func (n DblinkGetResult) Signature() string {
	switch n.Count {
	case 1:
		if !n.failureFlag {
			return "25"
		}
	case 2:
		if n.failureFlag {
			return "25,16"
		}
	}
	return "invalid"
}

func (n DblinkGetResult) argumentType(i int) sqltype.ID {
	if n.failureFlag && i == n.Count-1 {
		return sqltype.Bool
	}
	return sqltype.Text
}

func bindDblinkGetResult(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var small [2]Argument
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
	call := DblinkGetResult{Count: len(operands), failureFlag: signature == "25,16"}
	if signature != call.Signature() || signature == "invalid" {
		return nil, fmt.Errorf("stuntgres: invalid selected dblink_get_result signature")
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

func (DblinkGetResult) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, sqlstate.New("0A000", "set-valued function called in context that cannot accept a set")
}

func (n DblinkGetResult) Children() []expr.Expr {
	if n.Count < 1 || n.Count > len(n.Args) {
		return nil
	}
	return n.Args[:n.Count:n.Count]
}

func (n DblinkGetResult) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Signature() == "invalid" || len(children) != n.Count {
		return nil, fmt.Errorf("stuntgres: invalid dblink_get_result arity")
	}
	for i, child := range children {
		if child == nil || child.ResultUsage().Type == nil || child.ResultUsage().Type.ID() != n.argumentType(i) {
			return nil, fmt.Errorf("stuntgres: invalid dblink_get_result argument")
		}
	}
	n.Info = info
	copy(n.Args[:], children)
	return n, nil
}

func (DblinkGetResult) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (DblinkGetResult) PlanningFold() expr.Fold              { return expr.FoldNever }
func (DblinkGetResult) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (DblinkGetResult) SourceAllowed() (bool, bool)          { return true, true }
