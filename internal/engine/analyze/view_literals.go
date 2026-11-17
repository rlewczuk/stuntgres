package analyze

import (
	"fmt"
	"reflect"
	"stuntgres/internal/engine/catalog"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) CaptureViewLiterals(raw parser.Expr, bound expr.Expr, clause ViewLiteralClause, target int) error {
	path := ViewLiteralPath{Query: b.Query.FrameID(), Clause: clause, Target: target}
	ordinal := 0
	return b.CaptureViewLiteralTree(raw, bound, path, &ordinal)
}

func (b *Binder) CaptureViewLiteralTree(raw parser.Expr, bound expr.Expr, path ViewLiteralPath, ordinal *int) error {
	return b.captureNormalizedViewLiteralTree(b.NormalizeStoredExpression(raw), bound, path, ordinal)
}

func (b *Binder) captureNormalizedViewLiteralTree(raw parser.Expr, bound expr.Expr, path ViewLiteralPath, ordinal *int) error {
	if raw == nil {
		return nil
	}
	path.Node = *ordinal
	(*ordinal)++
	// Contextual ARRAY/ROW member casts have an executable plan but no raw
	// member CastExpr. Their enclosing constructor owns the annotation.
	for {
		coercion, ok := bound.(plan.CoercionExpr)
		if !ok || coercion.Mode == sqltype.Explicit && !coercion.SyntheticConstructorElement {
			break
		}
		if _, xml := raw.(parser.XMLSerializeExpr); xml && coercion.XMLSerializeResult {
			break
		}
		if constructor, ok := raw.(parser.SQLJSONExpr); ok && constructor.Returning != nil && coercion.Mode == sqltype.Assignment {
			break
		}
		if aggregate, ok := raw.(parser.AggregateExpr); ok && aggregate.JSON != nil && aggregate.JSON.Returning != nil && coercion.Mode == sqltype.Assignment {
			break // RETURNING owns this assignment conversion in the raw syntax.
		}
		bound = coercion.Child
	}
	child := func(raw parser.Expr, bound expr.Expr) error {
		childPath := path
		childPath.Argument = 0
		return b.captureNormalizedViewLiteralTree(raw, bound, childPath, ordinal)
	}
	children := func(raw []parser.Expr, bound []expr.Expr) error {
		if len(raw) != len(bound) {
			return fmt.Errorf("stuntgres: mismatched view literal arguments")
		}
		for i := range raw {
			if err := child(raw[i], bound[i]); err != nil {
				return err
			}
		}
		return nil
	}
	protocol := func(kind expr.WrittenKind, raw []parser.Expr) error {
		hook, ok := bound.(expr.WrittenSyntax)
		if !ok {
			return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, bound)
		}
		operands, admitted, err := hook.Written(kind)
		if err != nil {
			return err
		}
		if !admitted {
			return fmt.Errorf("stuntgres: mismatched view literal capture kind %d / %T", kind, bound)
		}
		if err := operands.Check(hook, len(raw)); err != nil {
			return err
		}
		if operands.PosixSubstring {
			if b.Capture.PosixSubstrings == nil {
				b.Capture.PosixSubstrings = make(map[ViewLiteralPath]bool)
			}
			b.Capture.PosixSubstrings[path] = true
		}
		if operands.SimilarSubstring {
			if b.Capture.SimilarSubstrings == nil {
				b.Capture.SimilarSubstrings = make(map[ViewLiteralPath]bool)
			}
			b.Capture.SimilarSubstrings[path] = true
		}
		if operands.DotBuiltin != "" {
			base, _ := operands.At(hook, 0)
			b.Capture.CaptureViewComposite(path, CompositeDotBuiltin, base, nil)
			captured := b.Capture.Composites[path]
			captured.Function = functions.NullCountFunctionKind(operands.DotBuiltin)
			b.Capture.Composites[path] = captured
		}
		for i, written := range raw {
			arg, _ := operands.At(hook, i) // Check validated every slot before any map write.
			if operands.SelectedImplicit || operands.CallImplicit {
				if coercion, ok := arg.(plan.CoercionExpr); ok && coercion.Mode == sqltype.Implicit {
					if b.Capture.CastUsages == nil {
						b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
					}
					key := path
					if operands.SelectedImplicit {
						key.Argument = i + 1
					}
					b.Capture.CastUsages[key] = coercion.Usage
				}
			}
			if operands.JSONSources {
				arg = plan.SQLJSONSource(arg)
			}
			if operands.XMLSources {
				var err error
				arg, err = plan.XMLSourceOperand(arg, bound.SourcePosition())
				if err != nil {
					return err
				}
			}
			if err := child(written, arg); err != nil {
				return err
			}
		}
		return nil
	}
	switch r := raw.(type) {
	case parser.XMLConstructExpr:
		n, ok := bound.(functions.XMLConstruct)
		if !ok || !n.MatchesSyntax(r) {
			return fmt.Errorf("stuntgres: mismatched XML constructor occurrence")
		}
		return protocol(expr.WrittenXMLConstruct, r.Children())
	case parser.XMLDocumentPredicateExpr:
		n, ok := bound.(functions.XMLDocumentPredicate)
		if !ok || n.Negated != r.Negated {
			return fmt.Errorf("stuntgres: mismatched IS DOCUMENT occurrence")
		}
		return protocol(expr.WrittenXMLDocument, []parser.Expr{r.Child})
	case parser.XMLParseExpr:
		n, ok := bound.(functions.XMLParse)
		if !ok || n.Document != r.Document || n.Whitespace != r.Whitespace {
			return fmt.Errorf("stuntgres: mismatched XMLPARSE occurrence")
		}
		return protocol(expr.WrittenXMLParse, []parser.Expr{r.Child})
	case parser.XMLSerializeExpr:
		result, ok := bound.(plan.CoercionExpr)
		if !ok || !result.XMLSerializeResult {
			return fmt.Errorf("stuntgres: mismatched XMLSERIALIZE occurrence")
		}
		n, target, err := plan.XMLSerialization(result)
		if err != nil {
			return err
		}
		if n.Document != r.Document || n.Indent != r.Indent {
			return fmt.Errorf("stuntgres: mismatched XMLSERIALIZE options")
		}
		if b.Capture.CastUsages == nil {
			b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
		}
		b.Capture.CastUsages[path] = target
		written, err := plan.XMLSourceOperand(n.Child, n.Pos)
		if err != nil {
			return err
		}
		return child(r.Child, written)
	case parser.ParameterExpr:
		// MV parameter admission follows complete typed analysis. No such
		// definition can publish; leave this occurrence to the later 0A000.
		if parameter, ok := bound.(plan.ParameterExpr); b.Consumer.frozenDefinition && ok && parameter.Number == r.Number {
			return nil
		}
	case parser.InListExpr:
		if n, ok := bound.(plan.ScalarArrayComparisonExpr); ok && n.Array == nil {
			if err := child(r.Left, n.Left); err != nil {
				return err
			}
			return children(r.Items, n.Items)
		}
	case parser.ArrayComparisonExpr:
		if n, ok := bound.(plan.ScalarArrayComparisonExpr); ok {
			if err := child(r.Left, n.Left); err != nil {
				return err
			}
			if n.Array == nil {
				// A homogeneous IN batch has synthetic frozen ARRAY syntax,
				// but no array construction in its executable representation.
				return child(r.Right, plan.ArrayExpr{Elements: n.Items})
			}
			return child(r.Right, n.Array)
		}
	case parser.SQLJSONQueryExpr:
		if r.Returning != nil {
			if b.Capture.CastUsages == nil {
				b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
			}
			b.Capture.CastUsages[path] = bound.ResultUsage()
		}
		return protocol(expr.WrittenSQLJSON, r.Children())
	case parser.SQLJSONExpr:
		if r.Returning != nil {
			if b.Capture.CastUsages == nil {
				b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
			}
			b.Capture.CastUsages[path] = bound.ResultUsage()
			if c, ok := bound.(plan.CoercionExpr); ok {
				bound = c.Child
			}
		}
		if r.Query != nil {
			if n, ok := bound.(plan.SubqueryExpr); ok {
				return b.captureSubqueryLeft(nil, n, path, ordinal)
			}
		} else {
			return protocol(expr.WrittenSQLJSON, r.Args)
		}
	case parser.JSONPredicateExpr:
		return protocol(expr.WrittenJSONPredicate, []parser.Expr{r.Child})
	case parser.SubqueryExpr:
		if n, ok := bound.(plan.SubqueryExpr); ok {
			return b.captureSubqueryLeft(r.Left, n, path, ordinal)
		}
	case parser.IdentityExpr:
		return protocol(expr.WrittenIdentity, nil)
	case parser.CurrentDateTimeExpr:
		return protocol(expr.WrittenCurrentDateTime, nil)
	case parser.LiteralExpr, parser.TypedLiteralExpr:
		if _, typed := r.(parser.TypedLiteralExpr); typed {
			if coercion, ok := bound.(plan.CoercionExpr); ok && coercion.Mode == sqltype.Explicit {
				if literal, ok := coercion.Child.(plan.LiteralExpr); ok && literal.Usage.Type == coercion.Usage.Type {
					// The stored query retains the executable typmod coercion.
					// Literal replay writes its raw value with the typed occurrence's
					// annotation, so ordinary binding reconstructs that same coercion.
					literal.Usage = coercion.Usage
					bound = literal
				}
			}
		}
		if _, plain := r.(parser.LiteralExpr); plain {
			// Explicit constructor-member coercions have no raw CastExpr.
			// Capture the literal input, retaining the executable domain/typmod
			// conversion on the stored tree and reconstructing it on replay.
			for {
				coercion, ok := bound.(plan.CoercionExpr)
				if !ok {
					break
				}
				bound = coercion.Child
			}
		}
		if literal, ok := bound.(plan.LiteralExpr); ok {
			if err := literal.UnknownInput.Validate(literal.Usage, literal.Value); err != nil {
				return err
			}
			if literal.UnknownInput != nil && !literal.UnknownInput.MatchesLiteral(raw) {
				return fmt.Errorf("stuntgres: mismatched unknown input literal source")
			}
			if err := ValidateRegroleStoredLiteral(literal.Value); err != nil {
				return err
			}
			if b.Capture.Literals == nil {
				b.Capture.Literals = make(map[ViewLiteralPath]plan.LiteralExpr)
			}
			b.Capture.Literals[path] = literal
			return nil
		}
	case parser.ColumnExpr, parser.StarExpr:
		if column, ok := bound.(plan.SystemAttributeExpr); ok && column.Scope != 0 {
			if b.Capture.Columns == nil {
				b.Capture.Columns = make(map[ViewLiteralPath]ViewColumn)
			}
			b.Capture.Columns[path] = ViewColumn{
				SystemAttribute: column.SubID,
				SystemOld:       column.Old,
				SystemAbsent:    column.Absent,
				SystemMerge:     column.Merge,
				SystemSide:      column.Side,
				Owner:           column.Owner,
				Scope:           column.Scope,
				Frame:           column.Frame,
				Occurrence:      column.QueryOccurrence,
			}
			return nil
		}
		if column, ok := bound.(plan.ColumnExpr); ok {
			if b.Capture.Columns == nil {
				b.Capture.Columns = make(map[ViewLiteralPath]ViewColumn)
			}
			captured := ViewColumn{Frame: column.Frame, Slot: column.Slot}
			if column.Scope == RulePseudoScope {
				captured.RuleRef = column.Origin
				captured.RuleSide = column.Frame
			}
			b.Capture.Columns[path] = captured
			return nil
		}
		if row, ok := bound.(plan.RowExpr); ok && (row.WholeNames != nil || row.RuleSide != 0) {
			b.Capture.CaptureViewComposite(path, CompositeWholeRow, row, nil)
			return nil
		}
	case parser.GroupingExpr:
		if n, ok := bound.(plan.GroupingExpr); ok {
			return children(r.Args, n.Args)
		}
	case parser.AggregateExpr:
		if r.JSON != nil && r.JSON.Returning != nil {
			if b.Capture.CastUsages == nil {
				b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
			}
			b.Capture.CastUsages[path] = bound.ResultUsage()
			if conversion, ok := bound.(plan.CoercionExpr); ok {
				bound = conversion.Child
			}
		}
		if n, ok := bound.(*plan.WindowExpr); ok && r.Window != nil {
			if n.Call < 0 || n.Call >= len(b.Grouping.WindowCalls) {
				return fmt.Errorf("stuntgres: invalid stored window occurrence")
			}
			call := b.Grouping.WindowCalls[n.Call]
			if call.Procedure == nil {
				return fmt.Errorf("stuntgres: missing captured window declaration")
			}
			if call.Procedure.DynamicCallable() && call.Procedure.Aggregate != nil {
				if err := b.captureOwnedAggregateReference(path, r, call.Procedure, call.Routine); err != nil {
					return err
				}
			} else if err := b.captureProviderReference(path, r, call.Procedure, call.Routine); err != nil {
				return err
			}
			for i, argument := range call.Arguments {
				if err := child(r.Args[i], argument); err != nil {
					return err
				}
			}
			if call := b.Grouping.WindowCalls[n.Call]; call.Argument != nil {
				if err := child(r.Args[0], call.Argument); err != nil {
					return err
				}
			}
			if call := b.Grouping.WindowCalls[n.Call]; call.Ordinal != nil {
				if err := child(r.Args[1], call.Ordinal); err != nil {
					return err
				}
			}
			if call := b.Grouping.WindowCalls[n.Call]; call.DefaultValue != nil {
				if err := child(r.Args[2], call.DefaultValue); err != nil {
					return err
				}
			}
			spec := b.Grouping.WindowCalls[n.Call].Spec
			for i, key := range r.Window.Partition {
				if err := child(key, spec.Partition[i]); err != nil {
					return err
				}
			}
			for i, key := range r.Window.Order {
				if err := child(key.Expr, spec.Order[spec.OrderMap[i]].Expression); err != nil {
					return err
				}
			}
			if r.Window.Frame != nil {
				if err := child(r.Window.Frame.Start.Offset, spec.Frame.Start.Offset); err != nil {
					return err
				}
				if err := child(r.Window.Frame.End.Offset, spec.Frame.End.Offset); err != nil {
					return err
				}
			}
			return nil
		}
		if n, ok := bound.(plan.AggregateExpr); ok {
			if call, ok := b.aggregateCallAt(n); ok {
				if call.Procedure != nil && call.Procedure.Builtin == nil {
					if call.Procedure.DynamicCallable() && call.Procedure.Aggregate != nil {
						if err := b.captureOwnedAggregateReference(path, r, call.Procedure, call.Ref); err != nil {
							return err
						}
					} else if extension.IntaggProviderOf(call.Procedure) != nil {
						if err := b.captureIntaggReference(path, call.Procedure, call.Ref, "int_array_aggregate"); err != nil {
							return err
						}
						if err := b.captureProviderReference(path, r, call.Procedure, call.Ref); err != nil {
							return err
						}
					} else if err := b.captureProviderReference(path, r, call.Procedure, call.Ref); err != nil {
						return err
					}
				}
				if call.Procedure != nil && call.Procedure.Builtin != nil {
					if err := b.captureProviderReference(path, r, call.Procedure, call.Routine); err != nil {
						return err
					}
				}
				for i, arg := range r.Args {
					var expression expr.Expr
					if r.Within {
						if i >= len(call.Direct) {
							return fmt.Errorf("stuntgres: invalid stored direct arguments")
						}
						expression = call.Direct[i]
					} else {
						if i >= len(call.Arguments) {
							return fmt.Errorf("stuntgres: invalid stored aggregate arguments")
						}
						expression = call.Arguments[i]
					}
					if call.Operation.Hypothetical() {
						expression = expression.(plan.CollationExpr).Child
					}
					if conversion, ok := expression.(plan.CoercionExpr); ok && conversion.Plan.IsJSONFormattedInput() {
						expression = conversion.Child
					}
					if expression == nil {
						return fmt.Errorf("stuntgres: invalid stored aggregate arguments")
					}
					if err := child(arg, expression); err != nil {
						return err
					}
				}
				if len(r.Order) != len(call.Order) {
					return fmt.Errorf("stuntgres: invalid stored aggregate ordering")
				}
				for i, key := range r.Order {
					expression := call.Order[i].Expression
					if call.Operation.Hypothetical() {
						expression = expression.(plan.CollationExpr).Child
					}
					if err := child(key.Expr, expression); err != nil {
						return err
					}
				}
				if r.Filter != nil {
					if err := child(r.Filter, call.Filter); err != nil {
						return err
					}
				}
				return nil
			}
		}
	case parser.TimeZoneExpr:
		if r.Local {
			return protocol(expr.WrittenLocal, []parser.Expr{r.Value})
		}
		return protocol(expr.WrittenTimeZone, []parser.Expr{r.Value, r.Zone})
	case parser.RowExpr:
		if n, ok := bound.(plan.RowExpr); ok {
			slot := 0
			for target, field := range r.Fields {
				if expansion, expanded := n.Expansions[target]; expanded {
					if err := b.captureCompositeExpansion(field, expansion, path, ordinal); err != nil {
						return err
					}
					slot += len(expansion.Fields)
				} else {
					if slot >= len(n.Fields) {
						return fmt.Errorf("stuntgres: missing row source association")
					}
					if err := child(field, n.Fields[slot]); err != nil {
						return err
					}
					slot++
				}
			}
			if slot != len(n.Fields) {
				return fmt.Errorf("stuntgres: invalid row source association")
			}
			return nil
		}
	case parser.FieldExpr:
		if n, ok := bound.(plan.FieldExpr); ok {
			b.Capture.CaptureViewComposite(path, CompositeSelection, n.Base, []int32{n.Attribute})
			return child(r.Base, n.Base)
		}
		return protocol(expr.WrittenField, []parser.Expr{r.Base})
	case parser.ArrayExpr:
		if n, ok := bound.(plan.ArrayExpr); ok {
			return children(r.Elements, n.Elements)
		}
	case parser.SubscriptExpr:
		if n, ok := bound.(plan.SubscriptExpr); ok && len(r.Subscripts) == len(n.Subscripts) {
			if err := child(r.Base, n.Base); err != nil {
				return err
			}
			for i, s := range r.Subscripts {
				if s.Lower != nil {
					if err := child(s.Lower, n.Subscripts[i].Lower); err != nil {
						return err
					}
				}
				if s.Upper != nil {
					if err := child(s.Upper, n.Subscripts[i].Upper); err != nil {
						return err
					}
				}
			}
			return nil
		}
	case parser.CollateExpr:
		if n, ok := bound.(plan.CollationExpr); ok {
			if b.Capture.Collations == nil {
				b.Capture.Collations = make(map[ViewLiteralPath]uint32)
			}
			b.Capture.Collations[path] = n.Usage.Collation.ID
			return child(r.Child, n.Child)
		}
	case parser.CastExpr:
		if caster, ok := bound.(expr.InputCaster); ok {
			logical, err := caster.LogicalInputCast()
			if err != nil {
				return err
			}
			if target := expr.TransparentInputCastTarget(logical.Transparent, r); target != nil {
				if b.Capture.CastUsages == nil {
					b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
				}
				b.Capture.CastUsages[path] = target.Usage()
				return child(r.Child, bound)
			}
			if logical.Target.Type != nil {
				if !reflect.DeepEqual(logical.Syntax, r) {
					return fmt.Errorf("stuntgres: mismatched logical input cast source")
				}
				if b.Capture.CastUsages == nil {
					b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
				}
				b.Capture.CastUsages[path] = logical.Target
				return child(r.Child, logical.Source)
			}
		}
		_, typeNameShortcut := b.Prepared.Types[PreparedTypeKey{Offset: r.Pos.Offset, Kind: TypeNameCast}]
		if r.Syntax == parser.FunctionCast && !typeNameShortcut {
			procedure, err := routine.ExpressionRoutineDescriptor(bound)
			if err != nil {
				return err
			}
			if procedure != nil {
				parts := []parser.Identifier{{Text: r.Callee, Pos: r.Pos}}
				if r.TypeName.Schema != nil {
					parts = []parser.Identifier{*r.TypeName.Schema, parts[0]}
				}
				call := parser.FunctionExpr{Name: parser.ObjectName{Parts: parts}, Args: []parser.Expr{r.Child}, Pos: r.Pos}
				ref := b.Host.CatalogOwner().Domain.Ref(b.BindingCatalog().Epoch(), procedure.Address())
				if err := b.captureProviderReference(path, call, procedure, ref); err != nil {
					return err
				}
				return protocol(expr.WrittenFunction, call.Args)
			}
		}
		// Domain casts retain top annotations outside their executable coercion.
		// Capture their original syntactic paths by mirroring them around the
		// coercion input, without changing the executable or frozen AST.
		var annotations expr.Expr
		if _, annotated := r.Child.(parser.CollateExpr); annotated && bound.ResultUsage().Type.IsDomain() {
			annotations = bound
			for {
				annotation, ok := bound.(plan.CollationExpr)
				if !ok {
					break
				}
				bound = annotation.Child
			}
		}
		if b.Capture.CastUsages == nil {
			b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
		}
		b.Capture.CastUsages[path] = bound.ResultUsage()
		if literal, ok := bound.(plan.LiteralExpr); ok && literal.UnknownInput != nil && literal.UnknownInput.MatchesCast(r) {
			if err := literal.UnknownInput.Validate(literal.Usage, literal.Value); err != nil {
				return err
			}
			b.Capture.CastUsages[path] = literal.UnknownInput.CastTarget(r).Usage()
		}
		if coercion, ok := bound.(plan.CoercionExpr); ok && coercion.Mode == sqltype.Explicit {
			bound = coercion.Child
		}
		if coercion, ok := bound.(plan.DatumCastExpr); ok {
			bound = coercion.Child
		}
		if coercion, ok := bound.(plan.ArrayCastExpr); ok {
			bound = coercion.Child
		}
		bound = RestoreDomainCastCollations(annotations, bound)
		return child(r.Child, bound)
	case parser.RegclassExpr:
		if coercion, ok := bound.(plan.CoercionExpr); ok && coercion.Mode == sqltype.Explicit {
			bound = coercion.Child
		}
		return child(r.Child, bound)
	case parser.OperatorExpr:
		switch n := bound.(type) {
		case plan.RowComparisonExpr:
			return b.captureRowComparison(r.Args, n, path, ordinal)
		case plan.SubqueryExpr:
			if len(r.Args) != 2 {
				return fmt.Errorf("stuntgres: mismatched row subquery syntax")
			}
			if err := b.captureSubqueryLeft(r.Args[0], n, path, ordinal); err != nil {
				return err
			}
			return child(r.Args[1], n)
		case plan.LiteralExpr:
			// Unary plus over a checked integer or numeric literal is identity.
			// Keep the captured value at the operand occurrence, matching the
			// syntax traversal used by validation and reconstruction.
			if len(r.Name.Parts) == 1 && r.Name.Parts[0].Text == "+" && len(r.Args) == 1 {
				if operand, ok := r.Args[0].(parser.LiteralExpr); ok && (operand.Value.Kind == parser.NumericValue || operand.Value.Kind == parser.IntegerValue) {
					return child(operand, n)
				}
			}
		case plan.BitwiseExpr:
			if err := child(r.Args[0], n.Left); err != nil {
				return err
			}
			if len(r.Args) == 2 {
				return child(r.Args[1], n.Right)
			}
			return nil
		case plan.SelectedOperatorExpr:
			if b.Capture.OperatorRefs == nil {
				b.Capture.OperatorRefs = make(map[ViewLiteralPath]ids.ObjectRef)
			}
			b.Capture.OperatorRefs[path] = n.Ref
			var operands []expr.Expr
			plan.ExpressionChildren(n.Provider, func(arg expr.Expr) {
				if arg != nil {
					operands = append(operands, arg)
				}
			})
			return children(r.Args, operands)
		case plan.ArithmeticExpr:
			if err := child(r.Args[0], n.Left); err != nil {
				return err
			}
			if len(r.Args) == 2 {
				return child(r.Args[1], n.Right)
			}
			return nil
		case plan.LikeExpr:
			if err := child(r.Args[0], n.Left); err != nil {
				return err
			}
			return child(r.Args[1], n.Right)
		case plan.ComparisonExpr:
			if err := child(r.Args[0], n.Left); err != nil {
				return err
			}
			return child(r.Args[1], n.Right)
		}
		return protocol(expr.WrittenOperator, r.Args)
	case parser.LogicalExpr:
		if n, ok := bound.(plan.LogicalExpr); ok {
			if err := child(r.Left, n.Left); err != nil {
				return err
			}
			return child(r.Right, n.Right)
		}
	case parser.PredicateExpr:
		switch n := bound.(type) {
		case plan.RowComparisonExpr:
			return b.captureRowComparison([]parser.Expr{r.Left, r.Right}, n, path, ordinal)
		case plan.NullTestExpr:
			if (r.Kind == parser.IsDistinct || r.Kind == parser.IsNotDistinct) && rawNull(r.Left) {
				return child(r.Right, n.Child)
			}
			return child(r.Left, n.Child)
		case plan.TruthTestExpr:
			return child(r.Left, n.Child)
		case plan.DistinctExpr:
			if err := child(r.Left, n.Left); err != nil {
				return err
			}
			return child(r.Right, n.Right)
		}
	case parser.ConditionalExpr:
		if n, ok := bound.(plan.ConditionalExpr); ok {
			return children(r.Args, n.Args)
		}
	case parser.CaseExpr:
		if n, ok := bound.(plan.CaseExpr); ok && len(r.Arms) == len(n.Arms) {
			if err := child(r.Test, n.Test); err != nil {
				return err
			}
			for i, arm := range r.Arms {
				if err := child(arm.Condition, n.Arms[i].Condition); err != nil {
					return err
				}
				if err := child(arm.Result, n.Arms[i].Result); err != nil {
					return err
				}
			}
			return child(r.Else, n.Otherwise)
		}
	case parser.FunctionExpr:
		if n, ok := bound.(plan.RangeConstructorExpr); ok {
			if !r.StoredSQLRoutine {
				return fmt.Errorf("missing normalized constructor syntax")
			}
			if err := n.ValidateStoredProvider(); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return protocol(expr.WrittenFunction, r.Args)
		}
		if n, ok := bound.(plan.SQLRoutineExpr); ok {
			if !r.StoredSQLRoutine {
				return fmt.Errorf("stuntgres: missing normalized SQL routine syntax")
			}
			if err := b.captureSQLRoutineReference(path, n); err != nil {
				return err
			}
			return protocol(expr.WrittenFunction, r.Args)
		}
		if p, err := routine.ExpressionRoutineDescriptor(bound); err != nil {
			return err
		} else if p != nil {
			ref := b.Host.CatalogOwner().Domain.Ref(b.BindingCatalog().Epoch(), p.Address())
			if err := b.captureProviderReference(path, r, p, ref); err != nil {
				return err
			}
		}
		if n, ok := bound.(plan.SeriesExpr); ok {
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.SubscriptsExpr); ok {
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.UnnestExpr); ok {
			if n.Procedure != nil {
				if err := b.captureIntaggReference(path, n.Procedure, n.Ref, "int_array_enum"); err != nil {
					return err
				}
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledVerifyHeapamExpr); ok {
			if err := extension.ValidateVerifyHeapamIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			args, err := n.WrittenArguments(r)
			if err != nil {
				return err
			}
			return children(r.Args, args)
		}
		if n, ok := bound.(plan.InstalledConnectbyExpr); ok {
			if err := extension.ValidateTablefuncIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledTablefuncNormalExpr); ok {
			if err := extension.ValidateTablefuncIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args[:])
		}
		if n, ok := bound.(plan.InstalledPgPrewarmExpr); ok {
			if err := extension.ValidatePgPrewarmIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args[:len(r.Args)])
		}
		if n, ok := bound.(plan.InstalledPgFreespaceExpr); ok {
			if err := extension.ValidatePgFreespaceIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledPgBuffercacheEvictionExpr); ok {
			if err := extension.ValidatePgBuffercacheIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledPgBuffercacheAggregateExpr); ok {
			if err := extension.ValidatePgBuffercacheIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, nil)
		}
		if n, ok := bound.(plan.InstalledPgvisibilityExpr); ok {
			if err := extension.ValidatePgvisibilityIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledPgsurgeryExpr); ok {
			if err := extension.ValidatePgsurgeryIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledDblinkConnectionExpr); ok {
			if err := extension.ValidateDblinkIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Children())
		}
		if n, ok := bound.(plan.InstalledDblinkBuildSQLDeleteExpr); ok {
			if err := extension.ValidateDblinkIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args[:])
		}
		if n, ok := bound.(plan.InstalledDblinkBuildSQLInsertExpr); ok {
			if err := extension.ValidateDblinkIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args[:])
		}
		if n, ok := bound.(plan.InstalledDblinkBuildSQLUpdateExpr); ok {
			if err := extension.ValidateDblinkIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args[:])
		}
		if n, ok := bound.(plan.InstalledPgstattupleExpr); ok {
			if err := extension.ValidatePgstattupleIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledPgstattupleStatsExpr); ok {
			if err := extension.ValidatePgstattupleIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledPageinspectExpr); ok {
			if err := extension.ValidatePageinspectIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledPgrowlocksExpr); ok {
			if err := extension.ValidatePgrowlocksIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, []expr.Expr{n.Arg})
		}
		if n, ok := bound.(plan.InstalledDblinkGetPkeyExpr); ok {
			if err := extension.ValidateDblinkIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, []expr.Expr{n.Arg})
		}
		if n, ok := bound.(plan.InstalledPgStatStatementsExpr); ok {
			if err := extension.StockPgStatStatements.ValidateProcedure(b.BindingCatalog(), n.Procedure); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Children())
		}
		if n, ok := bound.(plan.InstalledPgStatStatementsResetExpr); ok {
			if err := extension.StockPgStatStatements.ValidateProcedure(b.BindingCatalog(), n.Procedure); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			written, err := n.WrittenArguments(r)
			if err != nil {
				return err
			}
			return children(r.Args, written)
		}
		if n, ok := bound.(plan.InstalledPgpArmorHeadersExpr); ok {
			if err := extension.ValidatePgpArmorHeadersIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, []expr.Expr{n.Arg})
		}
		if n, ok := bound.(plan.InstalledTablefuncCrosstabExpr); ok {
			if err := extension.ValidateTablefuncIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledXML2XPathTableExpr); ok {
			if err := extension.ValidateXML2XPathTableIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledPgBuffercacheExpr); ok {
			if err := extension.ValidatePgBuffercacheIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			if err := extension.ValidatePgBuffercacheCall(b.BindingCatalog(), n.Procedure, n.PgBuffercache); err != nil {
				return err
			}
			if err := b.Capture.CaptureRoutineReference(path, n.Ref); err != nil {
				return err
			}
			return children(r.Args, nil)
		}
		if n, ok := bound.(plan.InstalledAmcheckExpr); ok {
			if err := extension.ValidateAmcheckIdentity(b.BindingCatalog(), n.Procedure, n.Ref); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledEarthPointExpr); ok {
			return children(r.Args, n.Args[:])
		}
		if n, ok := bound.(plan.InstalledEarthExpr); ok {
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledCubeExpr); ok {
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledSoundexExpr); ok {
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledMetaphoneExpr); ok {
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledLevenshteinExpr); ok {
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledXML2Expr); ok {
			if !ValidInstalledXML2Shape(n) || n.Ref.Domain() != b.BindingCatalog().Domain() || n.Ref.Epoch != b.BindingCatalog().Epoch() {
				return fmt.Errorf("stuntgres: invalid captured xml2 identity")
			}
			if err := extension.StockXML2.ValidateProcedure(b.BindingCatalog(), n.Procedure); err != nil {
				return err
			}
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledSSLInfoExpr); ok {
			if !ValidInstalledSSLInfoShape(n) || n.Ref.Domain() != b.BindingCatalog().Domain() || n.Ref.Epoch != b.BindingCatalog().Epoch() {
				return fmt.Errorf("stuntgres: invalid captured sslinfo identity")
			}
			if err := extension.StockSSLInfo.ValidateProcedure(b.BindingCatalog(), n.Procedure); err != nil {
				return err
			}
			return children(r.Args, n.Children())
		}
		if n, ok := bound.(plan.InstalledUUIDOsspExpr); ok {
			if len(r.ArgNames) == 0 {
				return children(r.Args, n.Args)
			}
			member, ok := functions.UUIDOsspLookupSelector(n.Name)
			if !ok || len(r.Args) != 2 || len(n.Args) != 2 {
				return fmt.Errorf("stuntgres: mismatched named UUID arguments")
			}
			var lexical [2]expr.Expr
			for i := range r.Args {
				slot := i
				if i < len(r.ArgNames) && r.ArgNames[i].Text != "" {
					for j, name := range member.ArgumentNames {
						if name == r.ArgNames[i].Text {
							slot = j
							break
						}
					}
				}
				lexical[i] = n.Args[slot]
			}
			return children(r.Args, lexical[:])
		}
		if n, ok := bound.(plan.InstalledCryptoExpr); ok {
			return children(r.Args, n.Args)
		}
		if n, ok := bound.(plan.InstalledTextExpr); ok {
			if n.Dictionary != nil {
				return children(r.Args, []expr.Expr{n.Dictionary, n.Arg})
			}
			return children(r.Args, []expr.Expr{n.Arg})
		}
		if n, ok := bound.(plan.FieldExpr); ok && len(r.Args) == 1 {
			b.Capture.CaptureViewComposite(path, CompositeSelection, n.Base, []int32{n.Attribute})
			return child(r.Args[0], n.Base)
		}
		if n, ok := bound.(plan.LiteralExpr); ok && n.Value.IsNull() {
			switch r.Name.Parts[len(r.Name.Parts)-1].Text {
			case "pg_indexam_has_property", "pg_index_has_property", "pg_index_column_has_property":
				node, err := functions.BindIndexPropertyStructure(b, r, false)
				if err != nil {
					return err
				}
				return children(r.Args, node.(expr.Composite).Children())
			case "pg_table_is_visible",
				"pg_type_is_visible",
				"pg_collation_is_visible",
				"pg_conversion_is_visible",
				"pg_ts_config_is_visible",
				"pg_ts_dict_is_visible",
				"pg_ts_parser_is_visible",
				"pg_ts_template_is_visible",
				"pg_statistics_obj_is_visible",
				"pg_collation_actual_version",
				"pg_database_collation_actual_version",
				"pg_import_system_collations",
				"pg_function_is_visible",
				"pg_operator_is_visible",
				"pg_opclass_is_visible",
				"pg_opfamily_is_visible":
				structure, err := functions.BindVisibilityInquiryStructure(b, r)
				if err != nil {
					return err
				}
				return children(r.Args, structure.Children())
			}
		}
		if n, ok := bound.(plan.LiteralExpr); ok && n.Value.IsNull() && n.Value.Type().ID() == sqltype.Text {
			switch r.Name.Parts[len(r.Name.Parts)-1].Text {
			case "col_description", "obj_description", "shobj_description":
				visible, err := b.builtinVisible(r.Name, FunctionLookup)
				if err != nil {
					return err
				}
				// Reconstruct only for typed literal/column capture. Keep the
				// executable NULL fold, with no child evaluation or preflight.
				structure, err := functions.BindCommentInquiryStructure(b, r, visible)
				if err != nil {
					return err
				}
				return children(r.Args, structure.Children())
			}
		}
		if n, ok := bound.(plan.ExtensionPathsExpr); ok && len(r.Args) == 1 {
			return child(r.Args[0], n.Arg)
		}
		return protocol(expr.WrittenFunction, r.Args)
	case parser.CallExpr:
		// A strict NULL fold leaves no written-syntax call: keep the mismatch.
		if _, ok := bound.(expr.WrittenSyntax); ok {
			return protocol(expr.WrittenFunction, r.Args)
		}
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, bound)
}

func (b *Binder) captureSubqueryLeft(raw parser.Expr, n plan.SubqueryExpr, path ViewLiteralPath, ordinal *int) error {
	if raw == nil {
		return nil
	}
	if constructor, ok := n.LeftConstructor.(plan.RowExpr); ok {
		row, ok := raw.(parser.RowExpr)
		if !ok {
			return fmt.Errorf("stuntgres: mismatched normalized quantified constructor")
		}
		path.Node = *ordinal
		(*ordinal)++
		return b.captureConstructorFields(
			row,
			len(constructor.Fields),
			func(i int) expr.Expr { return constructor.Fields[i] },
			constructor.Expansions,
			true,
			path,
			ordinal,
		)
	}
	if row, ok := raw.(parser.RowExpr); ok {
		(*ordinal)++
		return b.captureRowComparisonFields(row, n.Comparisons, 0, n.LeftExpansions, false, path, ordinal)
	}
	if len(n.Comparisons) != 1 {
		return fmt.Errorf("stuntgres: mismatched frozen scalar comparison")
	}
	return b.CaptureViewLiteralTree(raw, n.Comparisons[0].Left, path, ordinal)
}

func (b *Binder) captureRowComparison(raw []parser.Expr, n plan.RowComparisonExpr, path ViewLiteralPath, ordinal *int) error {
	if len(raw) != 2 {
		return fmt.Errorf("stuntgres: mismatched row comparison syntax")
	}
	for side, arg := range raw {
		row, ok := arg.(parser.RowExpr)
		if !ok {
			return fmt.Errorf("stuntgres: mismatched row comparison syntax")
		}
		path.Node = *ordinal
		(*ordinal)++ // The structural constructor has no scalar datum.
		if err := b.captureRowComparisonFields(row, n.Comparisons, side, n.Expansions[side], n.MemberCasts[side], path, ordinal); err != nil {
			return err
		}
	}
	return nil
}

func (b *Binder) captureRowComparisonFields(
	row parser.RowExpr,
	pairs []plan.ComparisonExpr,
	side int,
	expansions map[int]plan.CompositeExpansionBinding,
	memberCasts bool,
	path ViewLiteralPath,
	ordinal *int,
) error {
	path.Argument = 0
	return b.captureConstructorFields(row, len(pairs), func(i int) expr.Expr {
		if side == 1 {
			return pairs[i].Right
		}
		return pairs[i].Left
	}, expansions, memberCasts, path, ordinal)
}

// Provider occurrences reuse the existing checked routine-ref map and syntax
// normalization. A separate immutable symbol checks capture substitution;
// written names and syntax stay intact, while relabels follow the captured address.
func (b *Binder) captureProviderReference(path ViewLiteralPath, raw parser.Expr, p *catalog.Procedure, ref ids.ObjectRef) error {
	if p.Builtin == nil && (p.Implementation == nil || !p.Origin.Valid(p.Address())) {
		return nil
	}
	read := b.BindingCatalog()
	if ref != b.Host.CatalogOwner().Domain.Ref(read.Epoch(), p.Address()) {
		return fmt.Errorf("stuntgres: invalid frozen provider reference")
	}
	if _, err := routine.ValidateStoredRoutineDescriptor(read, p); err != nil {
		return err
	}
	symbol := ""
	if p.Builtin != nil {
		if routine.BuiltinRoutine(p.Address().ObjectID) != p.Builtin {
			return fmt.Errorf("stuntgres: invalid frozen builtin association")
		}
		symbol = p.Builtin.Identity.Name
	} else {
		var err error
		symbol, err = extension.ProcedureSymbol(read, p)
		if err != nil {
			return err
		}
	}
	var normalized parser.Expr
	switch call := raw.(type) {
	case parser.FunctionExpr:
		call.StoredProviderRoutine, call.StoredProviderSymbol = true, symbol
		normalized = call
	case parser.AggregateExpr:
		call.StoredProviderRoutine, call.StoredProviderSymbol = true, symbol
		normalized = call
	default:
		return fmt.Errorf("stuntgres: invalid frozen provider syntax")
	}
	if err := b.Capture.CaptureRoutineReference(path, ref); err != nil {
		return err
	}
	if b.Stored.Syntax == nil {
		b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
	}
	b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = normalized
	return nil
}

func (b *Binder) captureOwnedAggregateReference(path ViewLiteralPath, raw parser.AggregateExpr, procedure *catalog.Procedure, ref ids.ObjectRef) error {
	if !raw.StoredAggregate {
		return fmt.Errorf("stuntgres: missing normalized aggregate syntax")
	}
	read := b.BindingCatalog()
	if ref != b.Host.CatalogOwner().Domain.Ref(read.Epoch(), procedure.Address()) {
		return fmt.Errorf("stuntgres: invalid frozen aggregate reference")
	}
	if _, err := routine.ValidateStoredRoutineDescriptor(read, procedure); err != nil {
		return err
	}
	return b.Capture.CaptureRoutineReference(path, ref)
}
