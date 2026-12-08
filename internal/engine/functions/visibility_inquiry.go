package functions

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type VisibilityInquiryKind uint8

const (
	TableVisibility VisibilityInquiryKind = iota
	TypeVisibility
	CollationVisibility
	conversionVisibility
	CollationVersionInquiry
	DatabaseCollationVersionInquiry
	ImportSystemCollationsInquiry
	TSConfigVisibility
	TSDictionaryVisibility
	TSParserVisibility
	TSTemplateVisibility
	StatisticsObjectVisibility
	FunctionVisibility
	OperatorVisibility
	OpclassVisibility
	OpfamilyVisibility
)

func (k VisibilityInquiryKind) name() string {
	switch k {
	case TableVisibility:
		return "pg_table_is_visible"
	case TypeVisibility:
		return "pg_type_is_visible"
	case CollationVisibility:
		return "pg_collation_is_visible"
	case conversionVisibility:
		return "pg_conversion_is_visible"
	case CollationVersionInquiry:
		return "pg_collation_actual_version"
	case DatabaseCollationVersionInquiry:
		return "pg_database_collation_actual_version"
	case ImportSystemCollationsInquiry:
		return "pg_import_system_collations"
	case TSConfigVisibility:
		return "pg_ts_config_is_visible"
	case TSDictionaryVisibility:
		return "pg_ts_dict_is_visible"
	case TSParserVisibility:
		return "pg_ts_parser_is_visible"
	case TSTemplateVisibility:
		return "pg_ts_template_is_visible"
	case StatisticsObjectVisibility:
		return "pg_statistics_obj_is_visible"
	case FunctionVisibility:
		return "pg_function_is_visible"
	case OperatorVisibility:
		return "pg_operator_is_visible"
	case OpclassVisibility:
		return "pg_opclass_is_visible"
	case OpfamilyVisibility:
		return "pg_opfamily_is_visible"
	}
	return ""
}
func (k VisibilityInquiryKind) Class() ids.OID {
	switch k {
	case TableVisibility:
		return ids.RelationClassID
	case TypeVisibility:
		return ids.TypeClassID
	case CollationVisibility, CollationVersionInquiry:
		return ids.CollationClassID
	case conversionVisibility:
		return ids.ConversionClassID
	case DatabaseCollationVersionInquiry:
		return ids.DatabaseClassID
	case ImportSystemCollationsInquiry:
		return ids.NamespaceClassID
	case TSConfigVisibility:
		return ids.TSConfigurationClassID
	case TSDictionaryVisibility:
		return ids.TSDictionaryClassID
	case TSParserVisibility:
		return ids.TSParserClassID
	case TSTemplateVisibility:
		return ids.TSTemplateClassID
	case StatisticsObjectVisibility:
		return ids.StatisticExtClassID
	case FunctionVisibility:
		return ids.ProcedureClassID
	case OperatorVisibility:
		return ids.OperatorClassID
	case OpclassVisibility:
		return ids.OperatorClassCatalogID
	case OpfamilyVisibility:
		return ids.OperatorFamilyClassID
	}
	return 0
}

func (k VisibilityInquiryKind) formal() sqltype.ID {
	if k == ImportSystemCollationsInquiry {
		return sqltype.Regnamespace
	}
	return sqltype.Oid
}

func (k VisibilityInquiryKind) result() sqltype.ID {
	switch k {
	case CollationVersionInquiry, DatabaseCollationVersionInquiry:
		return sqltype.Text
	case ImportSystemCollationsInquiry:
		return sqltype.Int4
	}
	return sqltype.Bool
}

func (k VisibilityInquiryKind) volatility() expr.Volatility {
	if k == CollationVersionInquiry || k == DatabaseCollationVersionInquiry || k == ImportSystemCollationsInquiry {
		return expr.Volatile
	}
	return expr.Stable
}

type VisibilityInquiry struct {
	expr.Info
	Kind VisibilityInquiryKind
	Arg  expr.Expr
}

func bindVisibilityInquiry(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	n, err := BindVisibilityInquiryStructure(b, raw)
	if err != nil {
		return nil, err
	}
	if literal, ok := b.ConstantValue(n.Arg); ok && literal.IsNull() {
		typ := n.Usage.Type
		root, err := releaseCall(n.Info, 0, 0, n.Arg)
		if err != nil {
			return nil, err
		}
		return b.Literal(sqltype.Null(typ), raw.Pos, root), nil
	}
	b.NoteVisibilitySnapshot()
	return n, nil
}
func BindVisibilityInquiryStructure(b Binder, raw parser.FunctionExpr) (VisibilityInquiry, error) {
	if b.DefaultConsumer() {
		return VisibilityInquiry{}, expr.ErrorAt("0A000", "functions are unsupported", raw.Pos)
	}
	// Transform children before either the argument guard or namespace lookup.
	// Unknown literals/parameters retain the existing operand inference seam;
	// only the resolved signature supplies their OID input contract.
	var operand Argument
	var singleName [1]string
	names := singleName[:]
	if len(raw.Args) != 1 && len(raw.Args) <= 100 {
		names = make([]string, len(raw.Args))
	}
	for i, child := range raw.Args {
		arg, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: ComparisonArgument})
		if err != nil {
			return VisibilityInquiry{}, err
		}
		if len(raw.Args) == 1 {
			operand = arg
		}
		if len(raw.Args) <= 100 {
			names[i] = "unknown"
			if typ := arg.Usage.Type; typ != nil {
				names[i] = typ.DiagnosticName()
			}
		}
	}
	if err := ValidateCallSyntax(b, raw); err != nil {
		return VisibilityInquiry{}, err
	}
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return VisibilityInquiry{}, err
	}
	if !visible || len(raw.Args) != 1 {
		return VisibilityInquiry{}, b.SignatureError(raw.Name, raw.Pos, names)
	}
	var kind VisibilityInquiryKind
	switch raw.Name.Parts[len(raw.Name.Parts)-1].Text {
	case "pg_table_is_visible":
		kind = TableVisibility
	case "pg_type_is_visible":
		kind = TypeVisibility
	case "pg_collation_is_visible":
		kind = CollationVisibility
	case "pg_conversion_is_visible":
		kind = conversionVisibility
	case "pg_collation_actual_version":
		kind = CollationVersionInquiry
	case "pg_database_collation_actual_version":
		kind = DatabaseCollationVersionInquiry
	case "pg_import_system_collations":
		kind = ImportSystemCollationsInquiry
	case "pg_ts_config_is_visible":
		kind = TSConfigVisibility
	case "pg_ts_dict_is_visible":
		kind = TSDictionaryVisibility
	case "pg_ts_parser_is_visible":
		kind = TSParserVisibility
	case "pg_ts_template_is_visible":
		kind = TSTemplateVisibility
	case "pg_statistics_obj_is_visible":
		kind = StatisticsObjectVisibility
	case "pg_function_is_visible":
		kind = FunctionVisibility
	case "pg_operator_is_visible":
		kind = OperatorVisibility
	case "pg_opclass_is_visible":
		kind = OpclassVisibility
	case "pg_opfamily_is_visible":
		kind = OpfamilyVisibility
	default:
		return VisibilityInquiry{}, fmt.Errorf("stuntgres: invalid visibility inquiry")
	}
	target := b.Type(kind.formal()).Usage()
	arg, err := b.CoerceArgument(operand, CoercionRequest{Intent: FinalizeArgument, Target: target})
	if err != nil {
		return VisibilityInquiry{}, err
	}
	if arg.ResultUsage() != target {
		plan, err := sqltype.PlanCoercion(arg.ResultUsage(), target, sqltype.Implicit)
		if err != nil {
			if diagnostic, ok := err.(*sqlstate.Error); ok && (diagnostic.Code == "42804" || diagnostic.Code == "42846") {
				return VisibilityInquiry{}, b.SignatureError(raw.Name, raw.Pos, names)
			}
			return VisibilityInquiry{}, err
		}
		arg, err = b.CoerceArgument(
			Argument{Expression: arg, Raw: raw.Args[0], Usage: arg.ResultUsage()},
			CoercionRequest{Intent: BareFormalArgument, Target: target, Plan: plan, Planned: true},
		)
		if err != nil {
			return VisibilityInquiry{}, err
		}
	}
	if err := CallDecorationError(raw); err != nil {
		return VisibilityInquiry{}, err
	}
	properties := arg.Properties()
	properties.Volatility = max(kind.volatility(), properties.Volatility)
	result := b.Type(kind.result()).Usage()
	info, err := b.BuiltinRoutineInfo(b.Info(result, raw.Pos, properties), CatalogRoutineProvider, kind.name(), kind.formal())
	if err != nil {
		return VisibilityInquiry{}, err
	}
	return VisibilityInquiry{info, kind, arg}, nil
}
func (e VisibilityInquiry) Eval(ctx expr.Context) (sqltype.Value, error) {
	c := ctx
	if _, err := evaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	if e.Kind.Class() == 0 || e.Arg == nil || e.Usage.Type == nil || e.Usage.Type.ID() != e.Kind.result() {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid visibility inquiry")
	}
	value, err := e.Arg.Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if value.IsNull() {
		return sqltype.Null(e.Usage.Type), nil
	}
	runtime, ok := catalogInquiryRuntime(c)
	if !ok {
		return sqltype.Value{}, errors.New("stuntgres: missing statement authority")
	}
	return runtime.VisibilityInquiry(e.Kind, value, e.Usage.Type)
}
