package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// bindUUIDSend binds pg_catalog.uuid_send(uuid). The shared call envelope
// precedes visibility; resolution failures report labelled argument types
// before decoration errors.
func bindUUIDSend(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var small [1]Argument
	var operands []Argument
	if len(raw.Args) <= 1 {
		operands = small[:len(raw.Args)]
	} else if len(raw.Args) <= 100 {
		operands = make([]Argument, len(raw.Args))
	}
	for i, child := range raw.Args {
		arg, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: ComparisonArgument})
		if err != nil {
			return nil, err
		}
		if operands != nil {
			operands[i] = arg
		}
	}
	// The existing scalar syntax envelope owns child/FILTER/count/label order.
	if err := ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	valid := visible && name == "uuid_send" && len(operands) == 1 && len(raw.ArgNames) == 0
	if valid && operands[0].Usage.Type != nil {
		valid = operands[0].Usage.Type.BaseType() == b.Type(sqltype.UUID)
	}
	if !valid {
		names := make([]string, len(operands))
		for i, arg := range operands {
			names[i] = "unknown"
			if arg.Usage.Type != nil {
				names[i] = b.DiagnosticTypeName(arg.Usage.Type)
			}
			names[i] = NamedArgumentType(raw, i, names[i])
		}
		return nil, b.SignatureError(raw.Name, raw.Pos, names)
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	arg, err := b.CoerceArgument(operands[0], CoercionRequest{Intent: ConditionalArgument, Target: b.Type(sqltype.UUID).Usage(), Label: name})
	if err != nil {
		return nil, err
	}
	properties := expr.MergeProperties(expr.IntrinsicProperties(expr.ExactImmutable), arg.Properties())
	info, err := b.BuiltinRoutineInfo(b.Info(b.Type(sqltype.Bytea).Usage(), raw.Pos, properties), UUIDRoutineProvider, "uuid_send", sqltype.UUID)
	if err != nil {
		return nil, err
	}
	return NewUUIDSend(info, arg)
}
