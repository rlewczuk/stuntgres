package analyze

import (
	"fmt"
	"reflect"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Unknown state exists only during analysis. It never becomes an executable Value.
type ComparisonOperand struct {
	Node                expr.Expr
	raw                 parser.Expr
	typeInquiryUnknown  functions.TypeInquiryUnknownArgument
	typeInquiryStringIO *sqltype.Descriptor
	// lookupUsage describes a checked ARRAY constructor whose companion is
	// definition-only. It participates in callable lookup, never execution.
	lookupUsage sqltype.Usage
}

func (o ComparisonOperand) descriptor() *sqltype.Descriptor {
	if o.typeInquiryStringIO != nil || o.typeInquiryUnknown.CastType != nil {
		return nil // Logical UNKNOWN participates in applicability, not TEXT.
	}
	return o.usage().Type
}

func (o ComparisonOperand) usage() sqltype.Usage {
	if o.Node != nil {
		return o.Node.ResultUsage()
	}
	return o.lookupUsage
}

// operandArgument hands an analyzed comparison operand to functions bind
// code; CoerceArgument rebuilds the operand from Expression and Raw.
func operandArgument(o ComparisonOperand) functions.Argument {
	argument := functions.Argument{Expression: o.Node, Raw: o.raw, Usage: o.usage()}
	return argument
}

func (b *Binder) comparisonOperand(raw parser.Expr) (ComparisonOperand, error) {
	return b.comparisonOperandPolicy(raw, ExpressionPolicy{Context: ProjectionContext})
}

// AnalyzeArgument retains generic binding and occurrence-owned unknown inference.
// The request is closed: children cannot invoke catalog or parameter services.
func (b *Binder) AnalyzeArgument(raw parser.Expr, request functions.AnalysisRequest) (functions.Argument, error) {
	var operand ComparisonOperand
	var err error
	var typeInquiryUnknown *functions.TypeInquiryUnknownArgument
	var typeInquiryStringIO *sqltype.Descriptor
	if request.Intent == functions.TypeInquiryArgument && b.Clause.selectedTypeInquiryStringIO != nil {
		procedure := b.Clause.selectedProcedure
		slot, ok := raw.(parser.ParameterExpr)
		if procedure == nil ||
			procedure.Builtin == nil ||
			procedure.Builtin.Identity.ID != 1619 ||
			procedure.Builtin.Providers&functions.CatalogRoutineProvider == 0 ||
			!ok ||
			slot.Number != -1 ||
			len(b.Clause.SelectedOperatorArgs) != 1 {
			return functions.Argument{}, fmt.Errorf("stuntgres: invalid selected unknown IO authority")
		}
		operand.Node, err = b.Bind(raw, ExpressionPolicy{Context: ProjectionContext})
		if err != nil {
			return functions.Argument{}, err
		}
		original, private := b.OriginalArgument(raw)
		carrier, ok := operand.Node.(expr.InputCaster)
		if !private || !ok {
			return functions.Argument{}, fmt.Errorf("stuntgres: invalid selected unknown IO source")
		}
		cast, err := carrier.LogicalInputCast()
		if err != nil {
			return functions.Argument{}, err
		}
		occurrence := parser.Expr(cast.Syntax)
		if len(cast.Transparent) != 0 {
			occurrence = cast.Transparent[len(cast.Transparent)-1].Syntax
		}
		if cast.Target.Type != b.Clause.selectedTypeInquiryStringIO || !reflect.DeepEqual(occurrence, original) {
			return functions.Argument{}, fmt.Errorf("stuntgres: mismatched selected unknown IO occurrence")
		}
		operand.raw = original
		typeInquiryStringIO = b.Clause.selectedTypeInquiryStringIO
	} else if request.Intent == functions.TypeInquiryArgument && b.Clause.selectedTypeInquiryUnknown != nil {
		witness := b.Clause.selectedTypeInquiryUnknown
		procedure := b.Clause.selectedProcedure
		original, private := b.OriginalArgument(raw)
		if procedure == nil ||
			procedure.Builtin == nil ||
			procedure.Builtin.Identity.ID != 1619 ||
			procedure.Builtin.Providers&functions.CatalogRoutineProvider == 0 ||
			!reflect.DeepEqual(original, witness.Raw) {
			return functions.Argument{}, fmt.Errorf("stuntgres: invalid selected unknown input authority")
		}
		if private {
			slot, ok := raw.(parser.ParameterExpr)
			if !ok || slot.Number != -1 || len(b.Clause.SelectedOperatorArgs) != 1 {
				return functions.Argument{}, fmt.Errorf("stuntgres: invalid selected unknown input slot")
			}
			operand.Node, err = b.Bind(raw, ExpressionPolicy{Context: ProjectionContext})
		}
		operand.raw, typeInquiryUnknown = witness.Literal, witness
	} else {
		switch request.Intent {
		case functions.TypeInquiryArgument:
			operand.raw = raw
			switch input := raw.(type) {
			case parser.LiteralExpr:
				if input.Value.Kind == parser.StringValue || input.Value.Kind == parser.NullValue {
					typeInquiryUnknown = &functions.TypeInquiryUnknownArgument{Literal: input, Raw: raw}
				} else {
					operand.Node, err = b.Bind(raw, ExpressionPolicy{Context: ProjectionContext})
				}
			case parser.CastExpr:
				operand.Node, err = b.cast(input, ExpressionPolicy{Context: ProjectionContext}, &typeInquiryUnknown, &typeInquiryStringIO)
			default:
				operand.Node, err = b.Bind(raw, ExpressionPolicy{Context: ProjectionContext})
			}
		case functions.ComparisonArgument:
			operand, err = b.comparisonOperand(raw)
		case functions.CallableArgument:
			operand, err = b.callableOperand(raw)
		case functions.ZoneArgument:
			// Only explicit casts read the flag; restoring it keeps nested and
			// adjacent calls unaffected.
			previous := b.Consumer.DatetimeZoneOperands
			b.Consumer.DatetimeZoneOperands = true
			operand, err = b.comparisonOperand(raw)
			b.Consumer.DatetimeZoneOperands = previous
		case functions.StringTextArgument, functions.StringOtherArgument:
			operand, err = b.StringOperand(raw, request.Intent == functions.StringTextArgument)
		case functions.RecordBaseArgument:
			previous := b.Clause.JSONBRecordBase
			b.Clause.JSONBRecordBase = true
			operand, err = b.StringOperand(raw, false)
			b.Clause.JSONBRecordBase = previous
		case functions.StringProjectionArgument, functions.ProjectionArgument:
			operand.Node, err = b.Bind(raw, ExpressionPolicy{Context: ProjectionContext})
			operand.raw = raw
			if err == nil && unknownNullSyntax(raw) {
				if literal, ok := operand.Node.(plan.LiteralExpr); ok {
					literal.UnknownNull = true
					operand.Node = literal
				}
			}
		case functions.BareProjectionArgument:
			operand.Node, err = b.Bind(raw, ExpressionPolicy{Context: ProjectionContext})
			operand.raw = raw
		case functions.DirectDeferredArgument:
			if literal, ok := raw.(parser.LiteralExpr); ok && (literal.Value.Kind == parser.StringValue || literal.Value.Kind == parser.NullValue) {
				operand.raw = raw
			} else {
				operand.Node, err = b.Bind(raw, ExpressionPolicy{Context: ProjectionContext})
				operand.raw = raw
			}
		default:
			return functions.Argument{}, fmt.Errorf("stuntgres: invalid function argument analysis")
		}
	}
	if err == nil && typeInquiryUnknown != nil && operand.Node != nil {
		operand.Node, err = typeInquiryUnknownTransport(operand.Node, typeInquiryUnknown)
	}
	original, _ := b.OriginalArgument(operand.raw)
	argument := functions.Argument{Expression: operand.Node, Raw: original, TypeInquiryUnknown: typeInquiryUnknown, TypeInquiryStringIO: typeInquiryStringIO}
	if operand.lookupUsage.Type != nil {
		argument.Usage = operand.lookupUsage
		argument.Kind = functions.LookupOnlyArgument
	} else if operand.Node != nil {
		argument.Usage = operand.Node.ResultUsage()
		if argument.Usage.Type == nil {
			argument.Kind = functions.UnresolvedParameterArgument
		}
	} else if literal, ok := operand.raw.(parser.LiteralExpr); ok && literal.Value.Kind == parser.NullValue {
		argument.Kind = functions.DeferredNullArgument
	} else {
		argument.Kind = functions.DeferredStringArgument
	}
	return argument, err
}

func typeInquiryUnknownTransport(node expr.Expr, source *functions.TypeInquiryUnknownArgument) (expr.Expr, error) {
	if source == nil {
		return node, nil
	}
	literal, ok := node.(plan.LiteralExpr)
	if !ok {
		return nil, fmt.Errorf("stuntgres: unknown input lacks literal transport")
	}
	literal.UnknownInput = &expr.UnknownInput{Literal: source.Literal, Source: source.Raw, CastType: source.CastType, Chain: source.Chain}
	if err := literal.UnknownInput.Validate(literal.Usage, literal.Value); err != nil {
		return nil, err
	}
	return literal, nil
}

func (b *Binder) CoerceArgument(argument functions.Argument, request functions.CoercionRequest) (expr.Expr, error) {
	operand := ComparisonOperand{Node: argument.Expression, raw: argument.Raw}
	if argument.Kind == functions.LookupOnlyArgument {
		if argument.Expression != nil || argument.Raw == nil || argument.Usage.Type == nil || !argument.Usage.Type.IsArray() || argument.Usage.Type.Concrete() {
			return nil, fmt.Errorf("stuntgres: invalid lookup-only callable argument")
		}
		operand.lookupUsage = argument.Usage
	}
	// Already-bound operands need not have syntax (for example, an operator
	// supplied through a private slot). Retain their own source position.
	var pos parser.Position
	if argument.Expression != nil {
		pos = argument.Expression.SourcePosition()
	}
	if argument.Raw != nil {
		pos = argument.Raw.SourcePosition()
	}
	switch request.Intent {
	case functions.FinalizeArgument:
		node, err := b.finalizeOperand(operand, request.Target.Type)
		if err != nil {
			return nil, err
		}
		return typeInquiryUnknownTransport(node, argument.TypeInquiryUnknown)
	case functions.LikeArgument:
		return b.likeOperand(operand, request.Target.Type)
	case functions.RecordFormalArgument:
		var record *sqltype.Descriptor
		if parameter, ok := argument.Expression.(plan.ParameterExpr); ok {
			record = b.Params.Parameters[parameter.Number].Type
		}
		if record == nil {
			var err error
			record, err = sqltype.RecordShape(nil)
			if err != nil {
				return nil, err
			}
		}
		return b.finalizeOperand(operand, record)
	case functions.SizeFormalArgument:
		node, err := b.finalizeOperand(operand, request.Target.Type)
		if err != nil {
			return nil, err
		}
		if node.ResultUsage() == request.Target {
			return node, nil
		}
		info, err := b.coercionInfo(b.Info(request.Target, node.SourcePosition(), node.Properties()), node)
		if err != nil {
			return nil, err
		}
		if selected, handled, selectionErr := b.declaredCoercion(node, info.Usage, sqltype.Implicit, pos, argument.Raw); handled {
			return selected, selectionErr
		}
		coercionPlan, err := sqltype.PlanCoercion(node.ResultUsage(), info.Usage, sqltype.Implicit)
		if err != nil {
			return nil, err
		}
		info.Property = CoercionProperties(node, coercionPlan)
		info, err = b.releaseCoercion(info, node, coercionPlan, sqltype.Implicit)
		if err != nil {
			return nil, err
		}
		return plan.CoercionExpr{Info: info, Child: node, Plan: coercionPlan, Mode: sqltype.Implicit}, nil
	case functions.ConditionalArgument:
		return b.CoerceConditional(operand, request.Target, request.Label)
	case functions.JSONFormattedArgument, functions.TypeNameCastArgument:
		if err := b.CaptureTypeDiagnosticInput(request.Target.Type); err != nil {
			return nil, err
		}
		if request.Target.Type.ContainsCatalogIdentifier() {
			if err := b.captureElementInput(); err != nil {
				return nil, err
			}
		}
		if request.Plan.RequiresCatalogOutput() {
			b.Prepared.RegclassConcat = true
		}
		node := argument.Expression
		var err error
		if request.Intent == functions.TypeNameCastArgument && argument.Usage.Type == nil {
			node, err = b.finalizeOperand(operand, request.Target.Type)
		} else if request.Intent != functions.TypeNameCastArgument || argument.Usage != request.Target {
			if request.Intent == functions.TypeNameCastArgument && argument.Usage.Type.BaseType() != request.Target.Type.BaseType() {
				node, err = b.CoerceSelected(node, request.Target, sqltype.Explicit, node.SourcePosition(), argument.Raw)
			} else {
				var info expr.Info
				info, err = b.coercionInfo(b.Info(request.Target, node.SourcePosition(), CoercionProperties(node, request.Plan)), node)
				if err == nil {
					info, err = b.releaseCoercion(info, node, request.Plan, sqltype.Explicit)
				}
				if err == nil {
					node = plan.CoercionExpr{Info: info, Child: node, Plan: request.Plan, Mode: sqltype.Explicit}
				}
			}
		}
		if err != nil {
			return nil, err
		}
		if request.Intent == functions.TypeNameCastArgument && argument.Usage.Type != nil {
			root, err := b.CaptureReleaseCoercion(argument.Expression, node.ResultUsage(), sqltype.Explicit, 0)
			if err != nil {
				return nil, err
			}
			node, err = attachReleaseTree(node, root)
			if err != nil {
				return nil, err
			}
		}
		if request.Intent == functions.TypeNameCastArgument {
			b.Prepared.CaptureComposite(PreparedTypeKey{Offset: request.TypeNameCallPosition.Offset, Kind: TypeNameCast}, request.Target, nil)
		}
		if request.Intent == functions.TypeNameCastArgument && (b.Params.NoParameters || b.Consumer.frozenDefinition) {
			// Resolution selected a cast, not an executable routine. Synchronize
			// the frozen recipe with that selection while retaining the written
			// child; later overloads must not reinterpret the call on replay.
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			target := request.Target.Type
			schema, err := b.typeNameCallSchema(target)
			if err != nil {
				return nil, err
			}
			frozen := parser.CastExpr{
				Child: argument.Raw,
				TypeName: parser.TypeName{
					Name: target.Name(), Schema: &parser.Identifier{Text: schema}, Pos: request.TypeNameCallPosition,
				},
				Syntax: parser.StandardCast, Pos: request.TypeNameCallPosition,
			}
			if selected, ok := node.(plan.DatumCastExpr); ok {
				frozen.FrozenMethod, frozen.FrozenContext = selected.Method, selected.Context
			}
			b.Stored.Syntax[storedExpressionSyntaxKey{Frame: b.Query.FrameID(), Position: request.TypeNameCallPosition, Input: argument.Raw.SourcePosition()}] = frozen
		}
		return node, nil
	case functions.BareFormalArgument:
		node := argument.Expression
		if node == nil || !request.Planned {
			return nil, fmt.Errorf("stuntgres: invalid bare function argument coercion")
		}
		properties := CoercionProperties(node, request.Plan)
		if request.PreserveProperties {
			properties = node.Properties()
		}
		info, err := b.releaseCoercion(b.Info(request.Target, pos, properties), node, request.Plan, sqltype.Implicit)
		if err != nil {
			return nil, err
		}
		return plan.CoercionExpr{Info: info, Child: node, Plan: request.Plan, Mode: sqltype.Implicit}, nil
	case functions.AssignmentFormalArgument:
		if !b.Clause.SelectedCallArguments || argument.Expression == nil || argument.Usage.Type == nil {
			return b.Bind(argument.Raw, ExpressionPolicy{Context: AssignmentContext, Expected: request.Target, Mode: sqltype.Implicit})
		}
	case functions.DirectFormalArgument:
		if argument.Usage.Type == nil {
			return b.Bind(argument.Raw, ExpressionPolicy{Context: FunctionArgumentContext, Expected: request.Target, Mode: sqltype.Implicit})
		}
	case functions.ExactFormalArgument, functions.TextFormalArgument, functions.CollatedTextFormalArgument:
		node, err := b.finalizeOperand(operand, request.Target.Type)
		if err != nil {
			return nil, err
		}
		argument.Expression, argument.Usage = node, node.ResultUsage()
		if request.Intent == functions.TextFormalArgument && request.Target.Type.ID() == sqltype.Text && argument.Usage.Collation.ID != 0 {
			request.Target.Collation = argument.Usage.Collation
		}
	default:
		return nil, fmt.Errorf("stuntgres: invalid function argument coercion")
	}
	node := argument.Expression
	if argument.Usage == request.Target {
		return node, nil
	}
	if request.Target.Type.ContainsCatalogIdentifier() {
		if err := b.captureElementInput(); err != nil {
			return nil, err
		}
	}
	if selected, handled, selectionErr := b.declaredCoercion(node, request.Target, sqltype.Implicit, pos, argument.Raw); handled {
		return selected, selectionErr
	}
	coercionPlan := request.Plan
	var err error
	if !request.Planned {
		coercionPlan, err = sqltype.PlanCoercion(argument.Usage, request.Target, sqltype.Implicit)
		if err != nil {
			return nil, err
		}
	}
	properties := node.Properties()
	if !request.PreserveProperties {
		properties = CoercionProperties(node, coercionPlan)
	}
	if !request.AtRaw {
		pos = node.SourcePosition()
	}
	info := b.Info(request.Target, pos, properties)
	switch {
	case request.Intent == functions.CollatedTextFormalArgument:
		info, err = b.CollatedInfo(info, node)
	case request.Intent == functions.TextFormalArgument && request.Target.Type.ID() == sqltype.Text:
		info, err = b.coercionInfo(info, node)
	}
	if err == nil && info.RoutineReference == nil {
		info, err = b.coercionRoutineInfo(info, node)
	}
	if err != nil {
		return nil, err
	}
	info, err = b.releaseCoercion(info, node, coercionPlan, sqltype.Implicit)
	if err != nil {
		return nil, err
	}
	return plan.CoercionExpr{Info: info, Child: node, Plan: coercionPlan, Mode: sqltype.Implicit}, nil
}

// Candidate inspection retains semantic UNKNOWN separately from its concrete
// transport. Only an actual selected inquiry consumes this optional evidence.
func (b *Binder) comparisonTypeInquiryOperand(raw parser.Expr) (ComparisonOperand, error) {
	if cast, ok := raw.(parser.CastExpr); ok {
		var noop *functions.TypeInquiryUnknownArgument
		var io *sqltype.Descriptor
		node, err := b.cast(cast, ExpressionPolicy{Context: ProjectionContext}, &noop, &io)
		operand := ComparisonOperand{Node: node, raw: raw, typeInquiryStringIO: io}
		if noop != nil {
			operand.typeInquiryUnknown = *noop
		}
		return operand, err
	}
	return b.callableOperand(raw)
}

func (b *Binder) comparisonOperandPolicy(raw parser.Expr, policy ExpressionPolicy) (ComparisonOperand, error) {
	if literal, ok := raw.(parser.LiteralExpr); ok && (literal.Value.Kind == parser.StringValue || literal.Value.Kind == parser.NullValue) {
		return ComparisonOperand{raw: raw}, nil
	}
	if annotation, ok := raw.(parser.CastExpr); ok {
		literal, unknownLiteral := annotation.Child.(parser.LiteralExpr)
		if unknownLiteral && (literal.Value.Kind == parser.NullValue || literal.Value.Kind == parser.StringValue) {
			var target sqltype.Usage
			typeName, err := b.castAnnotation(annotation)
			if err != nil {
				return ComparisonOperand{}, err
			}
			null := literal.Value.Kind == parser.NullValue
			target, err = b.Host.ResolveAnnotationType(typeName, null)
			if err != nil {
				return ComparisonOperand{}, err
			}
			switch target.Type.ID() {
			case sqltype.Unknown, sqltype.Any, sqltype.AnyElement, sqltype.AnyNonArray, sqltype.AnyCompatible, sqltype.AnyCompatibleNonArray:
				return ComparisonOperand{
					raw:                annotation.Child,
					typeInquiryUnknown: functions.TypeInquiryUnknownArgument{Literal: literal, CastType: target.Type, Raw: annotation},
				}, nil
			}
		}
	}
	switch raw.(type) {
	case parser.InListExpr, parser.ArrayComparisonExpr:
	case parser.RowExpr,
		parser.FieldExpr,
		parser.StarExpr,
		parser.CurrentDateTimeExpr,
		parser.IdentityExpr,
		parser.ColumnExpr,
		parser.ParameterExpr,
		parser.LiteralExpr,
		parser.TypedLiteralExpr,
		parser.CastExpr,
		parser.CollateExpr,
		parser.TimeZoneExpr,
		parser.OperatorExpr,
		parser.CallExpr,
		parser.RegclassExpr,
		parser.ArrayExpr,
		parser.SubscriptExpr,
		parser.FunctionExpr,
		parser.AggregateExpr,
		parser.GroupingExpr,
		parser.CaseExpr,
		parser.ConditionalExpr,
		parser.LogicalExpr,
		parser.PredicateExpr,
		parser.IndexSubqueryExpr,
		parser.SubqueryExpr:
	case parser.SQLJSONExpr, parser.SQLJSONQueryExpr, parser.JSONPredicateExpr:
	case parser.XMLParseExpr, parser.XMLSerializeExpr, parser.XMLDocumentPredicateExpr, parser.XMLConstructExpr:
	case parser.MergeActionExpr:
	default:
		return ComparisonOperand{}, fmt.Errorf("stuntgres: invalid comparison operand")
	}
	node, err := b.Bind(raw, policy)
	return ComparisonOperand{Node: node, raw: raw}, err
}

func (b *Binder) CoerceParameter(p plan.ParameterExpr, u sqltype.Usage) (expr.Expr, error) {
	if existing := b.Params.Parameters[p.Number]; existing.Type != nil && existing.Type != u.Type {
		d := expr.ErrorAt("42P08", fmt.Sprintf("inconsistent types deduced for parameter $%d", p.Number), p.Pos).(*sqlstate.Error)
		d.Detail = fmt.Sprintf("%s versus %s", existing.Type.DiagnosticName(), u.Type.DiagnosticName())
		return nil, d
	}
	b.Params.Parameters[p.Number] = u.Type.Usage()
	info := b.Info(u.Type.Usage(), p.Pos, p.Property)
	var err error
	info.ReleaseTree, err = b.releaseParam(info.Usage, p.Number)
	return plan.ParameterExpr{Info: info, Number: p.Number}, err
}

func (b *Binder) finalizeOperand(o ComparisonOperand, typ *sqltype.Descriptor) (expr.Expr, error) {
	if o.lookupUsage.Type != nil {
		return nil, expr.ErrorAt("0A000", "unsupported array element type", o.raw.SourcePosition())
	}
	if o.Node != nil && (o.typeInquiryStringIO != nil || o.typeInquiryUnknown.CastType != nil) {
		return o.Node, nil
	}
	if o.descriptor() != nil {
		return o.Node, nil
	}
	if p, ok := o.Node.(plan.ParameterExpr); ok {
		return b.CoerceParameter(p, typ.Usage())
	}
	if o.raw == nil {
		return nil, fmt.Errorf("stuntgres: missing unknown comparison operand")
	}
	return b.Bind(o.raw, ExpressionPolicy{Context: ProjectionContext, Expected: typ.Usage()})
}
