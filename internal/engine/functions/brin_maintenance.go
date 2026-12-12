package functions

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// BrinMaintenanceKind selects one strict, volatile BRIN control operation.
type BrinMaintenanceKind uint8

const (
	BrinSummarizeNew BrinMaintenanceKind = iota
	BrinSummarizeRange
	BrinDesummarizeRange
)

var brinMaintenanceNames = [...]string{"brin_summarize_new_values", "brin_summarize_range", "brin_desummarize_range"}

// BrinMaintenanceRequest contains evaluated inputs, never captured authority.
type BrinMaintenanceRequest struct {
	Kind  BrinMaintenanceKind
	OID   ids.OID
	Block int64
}

type BrinMaintenanceRuntime interface {
	BrinMaintenance(BrinMaintenanceRequest) (int64, error)
}

// BrinMaintenance retains only typed children and the fixed routine identity.
type BrinMaintenance struct {
	expr.Info
	Kind  BrinMaintenanceKind
	Index expr.Expr
	Block expr.Expr
}

func bindBrinMaintenance(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var operands [2]Argument
	names := make([]string, min(len(raw.Args), 100))
	for i, child := range raw.Args {
		arg, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: ComparisonArgument})
		if err != nil {
			return nil, err
		}
		if i < len(operands) {
			operands[i] = arg
		}
		if i < len(names) {
			name := "unknown"
			if arg.Usage.Type != nil {
				name = b.DiagnosticTypeName(arg.Usage.Type)
			}
			names[i] = NamedArgumentType(raw, i, name)
		}
	}
	if len(raw.Args) > 100 {
		return nil, expr.ErrorAt("54023", "cannot pass more than 100 arguments to a function", raw.Pos)
	}
	if err := ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	kind := BrinMaintenanceKind(len(brinMaintenanceNames))
	for i, candidate := range brinMaintenanceNames {
		if name == candidate {
			kind = BrinMaintenanceKind(i)
			break
		}
	}
	count := 2
	if kind == BrinSummarizeNew {
		count = 1
	}
	// Released pg_proc declarations have no argument names.
	if !visible || int(kind) >= len(brinMaintenanceNames) || len(raw.Args) != count || len(raw.ArgNames) != 0 || raw.Variadic || raw.ResolutionOnly {
		return nil, b.SignatureError(raw.Name, raw.Pos, names)
	}
	formals := [2]sqltype.ID{sqltype.Regclass, sqltype.Int8}
	var children [2]expr.Expr
	properties := expr.Properties{Volatility: expr.Volatile}
	for i := range raw.Args {
		target := b.Type(formals[i]).Usage()
		if operands[i].Usage.Type != nil && !b.CanCoerce(operands[i].Usage, target, sqltype.Implicit) {
			return nil, b.SignatureError(raw.Name, raw.Pos, names)
		}
		if err := b.CaptureTypeInput(target.Type); err != nil {
			return nil, err
		}
		child, err := b.CoerceArgument(operands[i], CoercionRequest{Intent: FinalizeArgument, Target: target})
		if err != nil {
			return nil, err
		}
		if child.ResultUsage() != target {
			plan, err := sqltype.PlanCoercion(child.ResultUsage(), target, sqltype.Implicit)
			if err != nil {
				return nil, err
			}
			child, err = b.CoerceArgument(Argument{Expression: child, Raw: raw.Args[i], Usage: child.ResultUsage()}, CoercionRequest{Intent: BareFormalArgument, Target: target, Plan: plan, Planned: true})
			if err != nil {
				return nil, err
			}
		}
		children[i] = child
		properties = expr.MergeProperties(properties, child.Properties())
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	result := sqltype.Int4
	if kind == BrinDesummarizeRange {
		result = sqltype.Void
	}
	info, err := b.BuiltinRoutineInfo(b.Info(b.Type(result).Usage(), raw.Pos, properties), CatalogRoutineProvider, name, formals[:count]...)
	if err != nil {
		return nil, err
	}
	b.NoteCatalogSnapshot()
	return BrinMaintenance{Info: info, Kind: kind, Index: children[0], Block: children[1]}, nil
}

func (n BrinMaintenance) Validate() error {
	result := sqltype.Int4
	if n.Kind == BrinDesummarizeRange {
		result = sqltype.Void
	}
	if int(n.Kind) >= len(brinMaintenanceNames) || n.Index == nil || n.Index.ResultUsage().Type == nil || n.Index.ResultUsage().Type.ID() != sqltype.Regclass || n.Usage.Type == nil || n.Usage.Type.ID() != result {
		return fmt.Errorf("stuntgres: invalid BRIN maintenance signature")
	}
	if n.Kind == BrinSummarizeNew {
		if n.Block != nil {
			return fmt.Errorf("stuntgres: invalid BRIN maintenance block")
		}
	} else if n.Block == nil || n.Block.ResultUsage().Type == nil || n.Block.ResultUsage().Type.ID() != sqltype.Int8 {
		return fmt.Errorf("stuntgres: invalid BRIN maintenance block")
	}
	return nil
}

func (n BrinMaintenance) Eval(ctx expr.Context) (sqltype.Value, error) {
	if _, err := evaluationContext(ctx); err != nil {
		return sqltype.Value{}, err
	}
	index, err := n.Index.Eval(ctx)
	if err != nil {
		return sqltype.Value{}, err
	}
	var block sqltype.Value
	if n.Block != nil {
		block, err = n.Block.Eval(ctx)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if index.IsNull() || n.Block != nil && block.IsNull() {
		return sqltype.Null(n.Usage.Type), nil
	}
	text, err := index.Text()
	if err != nil {
		return sqltype.Value{}, err
	}
	oid, err := strconv.ParseUint(text, 10, 32)
	if err != nil {
		return sqltype.Value{}, err
	}
	request := BrinMaintenanceRequest{Kind: n.Kind, OID: ids.OID(oid)}
	if n.Block != nil {
		request.Block, err = block.Integer()
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	runtime, ok := ctx.FunctionHost().(BrinMaintenanceRuntime)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: BRIN maintenance lacks statement authority")
	}
	changed, err := runtime.BrinMaintenance(request)
	if err != nil {
		return sqltype.Value{}, err
	}
	if n.Kind == BrinDesummarizeRange {
		return sqltype.VoidValue(n.Usage.Type), nil
	}
	return sqltype.Integer(n.Usage.Type, changed)
}

func (n BrinMaintenance) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	value, err := n.Eval(ctx)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	return expr.ScalarSource(value), nil
}
