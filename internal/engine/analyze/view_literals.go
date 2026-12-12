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

// viewLiteralWalker is one captureNormalizedViewLiteralTree call: the binder, the occurrence path
// of its literals, and the bound expression that the cases narrow while they match it to the raw
// syntax.
type viewLiteralWalker struct {
	bound expr.Expr
	path  ViewLiteralPath
	b     *Binder
}

// viewLiteralChildren captures the children of one occurrence; its closures stay closures so that
// the caller's node ordinal stays on the stack.
type viewLiteralChildren struct {
	child    func(raw parser.Expr, bound expr.Expr) error
	protocol func(kind expr.WrittenKind, raw []parser.Expr) error
	ordinal  *int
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
	w := viewLiteralWalker{bound: bound, path: path, b: b}
	child := func(raw parser.Expr, bound expr.Expr) error {
		childPath := path
		childPath.Argument = 0
		return b.captureNormalizedViewLiteralTree(raw, bound, childPath, ordinal)
	}
	protocol := func(kind expr.WrittenKind, raw []parser.Expr) error {
		hook, ok := w.bound.(expr.WrittenSyntax)
		if !ok {
			return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
		}
		operands, admitted, err := hook.Written(kind)
		if err != nil {
			return err
		}
		if !admitted {
			return fmt.Errorf("stuntgres: mismatched view literal capture kind %d / %T", kind, w.bound)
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
				key := path
				if operands.SelectedImplicit {
					key.Argument = i + 1
				}
				if coercion, ok := arg.(plan.DatumCastExpr); ok && operands.SelectedImplicit && coercion.Mode == sqltype.Implicit {
					// The selected operand owns the explicit replay cast; the
					// written child has no syntax node for its implicit codec.
					b.captureViewOperandUsage(key, coercion.Usage)
					arg = coercion.Child
				} else {
					b.captureImplicitViewOperand(key, arg)
				}
			}
			if operands.JSONSources {
				arg = plan.SQLJSONSource(arg)
			}
			if operands.XMLSources {
				var err error
				arg, err = plan.XMLSourceOperand(arg, w.bound.SourcePosition())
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
	ch := viewLiteralChildren{child: child, protocol: protocol, ordinal: ordinal}
	switch r := raw.(type) {
	case parser.XMLConstructExpr:
		n, ok := w.bound.(functions.XMLConstruct)
		if !ok || !n.MatchesSyntax(r) {
			return fmt.Errorf("stuntgres: mismatched XML constructor occurrence")
		}
		return protocol(expr.WrittenXMLConstruct, r.Children())
	case parser.XMLDocumentPredicateExpr:
		n, ok := w.bound.(functions.XMLDocumentPredicate)
		if !ok || n.Negated != r.Negated {
			return fmt.Errorf("stuntgres: mismatched IS DOCUMENT occurrence")
		}
		return protocol(expr.WrittenXMLDocument, []parser.Expr{r.Child})
	case parser.XMLParseExpr:
		n, ok := w.bound.(functions.XMLParse)
		if !ok || n.Document != r.Document || n.Whitespace != r.Whitespace {
			return fmt.Errorf("stuntgres: mismatched XMLPARSE occurrence")
		}
		return protocol(expr.WrittenXMLParse, []parser.Expr{r.Child})
	case parser.XMLSerializeExpr:
		return w.xmlSerializeExpr(ch, r)
	case parser.ParameterExpr:
		// MV parameter admission follows complete typed analysis. No such
		// definition can publish; leave this occurrence to the later 0A000.
		if parameter, ok := w.bound.(plan.ParameterExpr); b.Consumer.frozenDefinition && ok && parameter.Number == r.Number {
			return nil
		}
	case parser.InListExpr:
		if n, ok := w.bound.(plan.ScalarArrayComparisonExpr); ok && n.Array == nil {
			if err := child(r.Left, n.Left); err != nil {
				return err
			}
			return ch.children(r.Items, n.Items)
		}
	case parser.ArrayComparisonExpr:
		if n, ok := w.bound.(plan.ScalarArrayComparisonExpr); ok {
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
			b.Capture.CastUsages[path] = w.bound.ResultUsage()
		}
		return protocol(expr.WrittenSQLJSON, r.Children())
	case parser.SQLJSONExpr:
		return w.sqlJSONExpr(ch, r, raw)
	case parser.JSONPredicateExpr:
		return protocol(expr.WrittenJSONPredicate, []parser.Expr{r.Child})
	case parser.SubqueryExpr:
		if n, ok := w.bound.(plan.SubqueryExpr); ok {
			return b.captureSubqueryLeft(r.Left, n, path, ordinal)
		}
	case parser.IdentityExpr:
		return protocol(expr.WrittenIdentity, nil)
	case parser.CurrentDateTimeExpr:
		return protocol(expr.WrittenCurrentDateTime, nil)
	case parser.LiteralExpr, parser.TypedLiteralExpr:
		return w.literalExpr(r, raw)
	case parser.ColumnExpr, parser.StarExpr:
		return w.columnExpr(raw)
	case parser.GroupingExpr:
		if n, ok := w.bound.(plan.GroupingExpr); ok {
			return ch.children(r.Args, n.Args)
		}
	case parser.AggregateExpr:
		return w.aggregateExpr(ch, r, raw)
	case parser.TimeZoneExpr:
		if r.Local {
			return protocol(expr.WrittenLocal, []parser.Expr{r.Value})
		}
		return protocol(expr.WrittenTimeZone, []parser.Expr{r.Value, r.Zone})
	case parser.RowExpr:
		return w.rowExpr(ch, r, raw)
	case parser.FieldExpr:
		if n, ok := w.bound.(plan.FieldExpr); ok {
			b.Capture.CaptureViewComposite(path, CompositeSelection, n.Base, []int32{n.Attribute})
			return child(r.Base, n.Base)
		}
		return protocol(expr.WrittenField, []parser.Expr{r.Base})
	case parser.ArrayExpr:
		if n, ok := w.bound.(plan.ArrayExpr); ok {
			return ch.children(r.Elements, n.Elements)
		}
	case parser.SubscriptExpr:
		return w.subscriptExpr(ch, r, raw)
	case parser.CollateExpr:
		if n, ok := w.bound.(plan.CollationExpr); ok {
			if b.Capture.Collations == nil {
				b.Capture.Collations = make(map[ViewLiteralPath]uint32)
			}
			b.Capture.Collations[path] = n.Usage.Collation.ID
			return child(r.Child, n.Child)
		}
	case parser.CastExpr:
		return w.castExpr(ch, r)
	case parser.RegclassExpr:
		if coercion, ok := w.bound.(plan.CoercionExpr); ok && coercion.Mode == sqltype.Explicit {
			w.bound = coercion.Child
		}
		return child(r.Child, w.bound)
	case parser.OperatorExpr:
		return w.operatorExpr(ch, r)
	case parser.LogicalExpr:
		if n, ok := w.bound.(plan.LogicalExpr); ok {
			if err := child(r.Left, n.Left); err != nil {
				return err
			}
			return child(r.Right, n.Right)
		}
	case parser.PredicateExpr:
		return w.predicateExpr(ch, r, raw)
	case parser.ConditionalExpr:
		if n, ok := w.bound.(plan.ConditionalExpr); ok {
			return ch.children(r.Args, n.Args)
		}
	case parser.CaseExpr:
		return w.caseExpr(ch, r, raw)
	case parser.FunctionExpr:
		return w.functionExpr(ch, r)
	case parser.CallExpr:
		// A strict NULL fold leaves no written-syntax call: keep the mismatch.
		if _, ok := w.bound.(expr.WrittenSyntax); ok {
			return protocol(expr.WrittenFunction, r.Args)
		}
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// xmlSerializeExpr is the parser.XMLSerializeExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) xmlSerializeExpr(ch viewLiteralChildren, r parser.XMLSerializeExpr) error {
	result, ok := w.bound.(plan.CoercionExpr)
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
	if w.b.Capture.CastUsages == nil {
		w.b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
	}
	w.b.Capture.CastUsages[w.path] = target
	written, err := plan.XMLSourceOperand(n.Child, n.Pos)
	if err != nil {
		return err
	}
	return ch.child(r.Child, written)
}

// sqlJSONExpr is the parser.SQLJSONExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) sqlJSONExpr(ch viewLiteralChildren, r parser.SQLJSONExpr, raw parser.Expr) error {
	if r.Returning != nil {
		if w.b.Capture.CastUsages == nil {
			w.b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
		}
		w.b.Capture.CastUsages[w.path] = w.bound.ResultUsage()
		if c, ok := w.bound.(plan.CoercionExpr); ok {
			w.bound = c.Child
		}
	}
	if r.Query != nil {
		if n, ok := w.bound.(plan.SubqueryExpr); ok {
			return w.b.captureSubqueryLeft(nil, n, w.path, ch.ordinal)
		}
	} else {
		return ch.protocol(expr.WrittenSQLJSON, r.Args)
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// literalExpr is the parser.LiteralExpr, parser.TypedLiteralExpr case of
// Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) literalExpr(r parser.Expr, raw parser.Expr) error {
	if _, typed := r.(parser.TypedLiteralExpr); typed {
		if coercion, ok := w.bound.(plan.CoercionExpr); ok && coercion.Mode == sqltype.Explicit {
			if literal, ok := coercion.Child.(plan.LiteralExpr); ok && literal.Usage.Type == coercion.Usage.Type {
				// The stored query retains the executable typmod coercion.
				// Literal replay writes its raw value with the typed occurrence's
				// annotation, so ordinary binding reconstructs that same coercion.
				literal.Usage = coercion.Usage
				w.bound = literal
			}
		}
	}
	if _, plain := r.(parser.LiteralExpr); plain {
		// Explicit constructor-member coercions have no raw CastExpr.
		// Capture the literal input, retaining the executable domain/typmod
		// conversion on the stored tree and reconstructing it on replay.
		for {
			coercion, ok := w.bound.(plan.CoercionExpr)
			if !ok {
				break
			}
			w.bound = coercion.Child
		}
	}
	if literal, ok := w.bound.(plan.LiteralExpr); ok {
		if err := literal.UnknownInput.Validate(literal.Usage, literal.Value); err != nil {
			return err
		}
		if literal.UnknownInput != nil && !literal.UnknownInput.MatchesLiteral(raw) {
			return fmt.Errorf("stuntgres: mismatched unknown input literal source")
		}
		if err := ValidateRegroleStoredLiteral(literal.Value); err != nil {
			return err
		}
		if w.b.Capture.Literals == nil {
			w.b.Capture.Literals = make(map[ViewLiteralPath]plan.LiteralExpr)
		}
		w.b.Capture.Literals[w.path] = literal
		return nil
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// columnExpr is the parser.ColumnExpr, parser.StarExpr case of
// Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) columnExpr(raw parser.Expr) error {
	if column, ok := w.bound.(plan.SystemAttributeExpr); ok && column.Scope != 0 {
		if w.b.Capture.Columns == nil {
			w.b.Capture.Columns = make(map[ViewLiteralPath]ViewColumn)
		}
		w.b.Capture.Columns[w.path] = ViewColumn{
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
	if column, ok := w.bound.(plan.ColumnExpr); ok {
		if w.b.Capture.Columns == nil {
			w.b.Capture.Columns = make(map[ViewLiteralPath]ViewColumn)
		}
		captured := ViewColumn{Frame: column.Frame, Slot: column.Slot}
		if column.Scope == RulePseudoScope {
			captured.RuleRef = column.Origin
			captured.RuleSide = column.Frame
		}
		w.b.Capture.Columns[w.path] = captured
		return nil
	}
	switch row := w.bound.(type) {
	case plan.RowExpr:
		if row.WholeNames == nil && row.RuleSide == 0 && row.WholeSource.Target == (ids.ObjectRef{}) {
			break
		}
		w.b.Capture.CaptureViewComposite(w.path, CompositeWholeRow, row, nil)
		return nil
	case plan.ReturningWholeRowExpr:
		if row.WholeSource.Target == (ids.ObjectRef{}) {
			break
		}
		w.b.Capture.CaptureViewComposite(w.path, CompositeWholeRow, row, nil)
		return nil
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// aggregateExpr is the parser.AggregateExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) aggregateExpr(ch viewLiteralChildren, r parser.AggregateExpr, raw parser.Expr) error {
	if r.JSON != nil && r.JSON.Returning != nil {
		if w.b.Capture.CastUsages == nil {
			w.b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
		}
		w.b.Capture.CastUsages[w.path] = w.bound.ResultUsage()
		if conversion, ok := w.bound.(plan.CoercionExpr); ok {
			w.bound = conversion.Child
		}
	}
	if n, ok := w.bound.(*plan.WindowExpr); ok && r.Window != nil {
		if n.Call < 0 || n.Call >= len(w.b.Grouping.WindowCalls) {
			return fmt.Errorf("stuntgres: invalid stored window occurrence")
		}
		call := w.b.Grouping.WindowCalls[n.Call]
		if call.Procedure == nil {
			return fmt.Errorf("stuntgres: missing captured window declaration")
		}
		if call.Procedure.DynamicCallable() && call.Procedure.Aggregate != nil {
			if err := w.b.captureOwnedAggregateReference(w.path, r, call.Procedure, call.Routine); err != nil {
				return err
			}
		} else {
			if extension.IntaggProviderOf(call.Procedure) != nil {
				if err := w.b.captureIntaggReference(w.path, call.Procedure, call.Routine, "int_array_aggregate"); err != nil {
					return err
				}
			}
			if err := w.b.captureProviderReference(w.path, r, call.Procedure, call.Routine); err != nil {
				return err
			}
		}
		if call.Operation == plan.WindowAggregate && len(call.Arguments) != len(r.Args) {
			return fmt.Errorf("stuntgres: invalid stored window aggregate arguments")
		}
		for i, argument := range call.Arguments {
			if conversion, ok := argument.(plan.CoercionExpr); ok && conversion.Plan.IsJSONFormattedInput() {
				argument = conversion.Child
			}
			if err := ch.child(r.Args[i], argument); err != nil {
				return err
			}
		}
		if call.Argument != nil {
			if err := ch.child(r.Args[0], call.Argument); err != nil {
				return err
			}
		}
		if call.Ordinal != nil {
			if err := ch.child(r.Args[1], call.Ordinal); err != nil {
				return err
			}
		}
		if call.DefaultValue != nil {
			if err := ch.child(r.Args[2], call.DefaultValue); err != nil {
				return err
			}
		}
		if r.Filter != nil {
			if err := ch.child(r.Filter, call.Filter); err != nil {
				return err
			}
		}
		spec := call.Spec
		for i, key := range r.Window.Partition {
			if err := ch.child(key, spec.Partition[i]); err != nil {
				return err
			}
		}
		for i, key := range r.Window.Order {
			if err := ch.child(key.Expr, spec.Order[spec.OrderMap[i]].Expression); err != nil {
				return err
			}
		}
		if r.Window.Frame != nil {
			if err := ch.child(r.Window.Frame.Start.Offset, spec.Frame.Start.Offset); err != nil {
				return err
			}
			if err := ch.child(r.Window.Frame.End.Offset, spec.Frame.End.Offset); err != nil {
				return err
			}
		}
		return nil
	}
	if n, ok := w.bound.(plan.AggregateExpr); ok {
		if call, ok := w.b.aggregateCallAt(n); ok {
			if call.Procedure != nil && call.Procedure.Builtin == nil {
				if call.Procedure.DynamicCallable() && call.Procedure.Aggregate != nil {
					if err := w.b.captureOwnedAggregateReference(w.path, r, call.Procedure, call.Ref); err != nil {
						return err
					}
				} else if extension.IntaggProviderOf(call.Procedure) != nil {
					if err := w.b.captureIntaggReference(w.path, call.Procedure, call.Ref, "int_array_aggregate"); err != nil {
						return err
					}
					if err := w.b.captureProviderReference(w.path, r, call.Procedure, call.Ref); err != nil {
						return err
					}
				} else if err := w.b.captureProviderReference(w.path, r, call.Procedure, call.Ref); err != nil {
					return err
				}
			}
			if call.Procedure != nil && call.Procedure.Builtin != nil {
				if err := w.b.captureProviderReference(w.path, r, call.Procedure, call.Routine); err != nil {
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
				if err := ch.child(arg, expression); err != nil {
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
				if err := ch.child(key.Expr, expression); err != nil {
					return err
				}
			}
			if r.Filter != nil {
				if err := ch.child(r.Filter, call.Filter); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// rowExpr is the parser.RowExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) rowExpr(ch viewLiteralChildren, r parser.RowExpr, raw parser.Expr) error {
	if n, ok := w.bound.(plan.RowExpr); ok {
		slot := 0
		for target, field := range r.Fields {
			if expansion, expanded := n.Expansions[target]; expanded {
				if err := w.b.captureCompositeExpansion(field, expansion, w.path, ch.ordinal); err != nil {
					return err
				}
				slot += len(expansion.Fields)
			} else {
				if slot >= len(n.Fields) {
					return fmt.Errorf("stuntgres: missing row source association")
				}
				if err := ch.child(field, n.Fields[slot]); err != nil {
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
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// subscriptExpr is the parser.SubscriptExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) subscriptExpr(ch viewLiteralChildren, r parser.SubscriptExpr, raw parser.Expr) error {
	if n, ok := w.bound.(plan.SubscriptExpr); ok && len(r.Subscripts) == len(n.Subscripts) {
		if err := ch.child(r.Base, n.Base); err != nil {
			return err
		}
		for i, s := range r.Subscripts {
			if s.Lower != nil {
				if err := ch.child(s.Lower, n.Subscripts[i].Lower); err != nil {
					return err
				}
			}
			if s.Upper != nil {
				if err := ch.child(s.Upper, n.Subscripts[i].Upper); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// castExpr is the parser.CastExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) castExpr(ch viewLiteralChildren, r parser.CastExpr) error {
	if caster, ok := w.bound.(expr.InputCaster); ok {
		logical, err := caster.LogicalInputCast()
		if err != nil {
			return err
		}
		if target := expr.TransparentInputCastTarget(logical.Transparent, r); target != nil {
			if w.b.Capture.CastUsages == nil {
				w.b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
			}
			w.b.Capture.CastUsages[w.path] = target.Usage()
			return ch.child(r.Child, w.bound)
		}
		if logical.Target.Type != nil {
			if !reflect.DeepEqual(logical.Syntax, r) {
				return fmt.Errorf("stuntgres: mismatched logical input cast source")
			}
			if w.b.Capture.CastUsages == nil {
				w.b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
			}
			w.b.Capture.CastUsages[w.path] = logical.Target
			return ch.child(r.Child, logical.Source)
		}
	}
	_, typeNameShortcut := w.b.Prepared.Types[PreparedTypeKey{Offset: r.Pos.Offset, Kind: TypeNameCast}]
	if r.Syntax == parser.FunctionCast && !typeNameShortcut {
		procedure, err := routine.ExpressionRoutineDescriptor(w.bound)
		if err != nil {
			return err
		}
		if procedure != nil {
			parts := []parser.Identifier{{Text: r.Callee, Pos: r.Pos}}
			if r.TypeName.Schema != nil {
				parts = []parser.Identifier{*r.TypeName.Schema, parts[0]}
			}
			call := parser.FunctionExpr{Name: parser.ObjectName{Parts: parts}, Args: []parser.Expr{r.Child}, Pos: r.Pos}
			ref := w.b.Host.CatalogOwner().Domain.Ref(w.b.BindingCatalog().Epoch(), procedure.Address())
			if err := w.b.captureProviderReference(w.path, call, procedure, ref); err != nil {
				return err
			}
			return ch.protocol(expr.WrittenFunction, call.Args)
		}
	}
	// Domain casts retain top annotations outside their executable coercion.
	// Capture their original syntactic paths by mirroring them around the
	// coercion input, without changing the executable or frozen AST.
	var annotations expr.Expr
	if _, annotated := r.Child.(parser.CollateExpr); annotated && w.bound.ResultUsage().Type.IsDomain() {
		annotations = w.bound
		for {
			annotation, ok := w.bound.(plan.CollationExpr)
			if !ok {
				break
			}
			w.bound = annotation.Child
		}
	}
	if w.b.Capture.CastUsages == nil {
		w.b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
	}
	w.b.Capture.CastUsages[w.path] = w.bound.ResultUsage()
	if literal, ok := w.bound.(plan.LiteralExpr); ok && literal.UnknownInput != nil && literal.UnknownInput.MatchesCast(r) {
		if err := literal.UnknownInput.Validate(literal.Usage, literal.Value); err != nil {
			return err
		}
		w.b.Capture.CastUsages[w.path] = literal.UnknownInput.CastTarget(r).Usage()
	}
	if coercion, ok := w.bound.(plan.CoercionExpr); ok && coercion.Mode == sqltype.Explicit {
		w.bound = coercion.Child
	}
	if coercion, ok := w.bound.(plan.DatumCastExpr); ok {
		w.bound = coercion.Child
	}
	if coercion, ok := w.bound.(plan.ArrayCastExpr); ok {
		w.bound = coercion.Child
	}
	w.bound = RestoreDomainCastCollations(annotations, w.bound)
	return ch.child(r.Child, w.bound)
}

// operatorExpr is the parser.OperatorExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) operatorExpr(ch viewLiteralChildren, r parser.OperatorExpr) error {
	switch n := w.bound.(type) {
	case plan.RowComparisonExpr:
		return w.b.captureRowComparison(r.Args, n, w.path, ch.ordinal)
	case plan.SubqueryExpr:
		if len(r.Args) != 2 {
			return fmt.Errorf("stuntgres: mismatched row subquery syntax")
		}
		if err := w.b.captureSubqueryLeft(r.Args[0], n, w.path, ch.ordinal); err != nil {
			return err
		}
		return ch.child(r.Args[1], n)
	case plan.LiteralExpr:
		// Unary plus over a checked integer or numeric literal is identity.
		// Keep the captured value at the operand occurrence, matching the
		// syntax traversal used by validation and reconstruction.
		if len(r.Name.Parts) == 1 && r.Name.Parts[0].Text == "+" && len(r.Args) == 1 {
			if operand, ok := r.Args[0].(parser.LiteralExpr); ok && (operand.Value.Kind == parser.NumericValue || operand.Value.Kind == parser.IntegerValue) {
				return ch.child(operand, n)
			}
		}
	case plan.BitwiseExpr:
		if err := ch.child(r.Args[0], n.Left); err != nil {
			return err
		}
		if len(r.Args) == 2 {
			return ch.child(r.Args[1], n.Right)
		}
		return nil
	case plan.SelectedOperatorExpr:
		if w.b.Capture.OperatorRefs == nil {
			w.b.Capture.OperatorRefs = make(map[ViewLiteralPath]ids.ObjectRef)
		}
		w.b.Capture.OperatorRefs[w.path] = n.Ref
		if distance, ok := n.Provider.(plan.InstalledBtreeGiSTExpr); ok {
			operands := distance.Children()
			if err := ch.children(r.Args, operands); err != nil {
				return err
			}
			w.captureDistanceOperands(r.Args, operands)
			return nil
		}
		var operands []expr.Expr
		plan.ExpressionChildren(n.Provider, func(arg expr.Expr) {
			if arg != nil {
				operands = append(operands, arg)
			}
		})
		return ch.children(r.Args, operands)
	case plan.ArithmeticExpr:
		if err := ch.child(r.Args[0], n.Left); err != nil {
			return err
		}
		if len(r.Args) == 2 {
			return ch.child(r.Args[1], n.Right)
		}
		return nil
	case plan.LikeExpr:
		if err := ch.child(r.Args[0], n.Left); err != nil {
			return err
		}
		return ch.child(r.Args[1], n.Right)
	case plan.ComparisonExpr:
		if err := ch.child(r.Args[0], n.Left); err != nil {
			return err
		}
		return ch.child(r.Args[1], n.Right)
	}
	return ch.protocol(expr.WrittenOperator, r.Args)
}

// predicateExpr is the parser.PredicateExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) predicateExpr(ch viewLiteralChildren, r parser.PredicateExpr, raw parser.Expr) error {
	switch n := w.bound.(type) {
	case plan.RowComparisonExpr:
		return w.b.captureRowComparison([]parser.Expr{r.Left, r.Right}, n, w.path, ch.ordinal)
	case plan.NullTestExpr:
		if (r.Kind == parser.IsDistinct || r.Kind == parser.IsNotDistinct) && rawNull(r.Left) {
			return ch.child(r.Right, n.Child)
		}
		return ch.child(r.Left, n.Child)
	case plan.TruthTestExpr:
		return ch.child(r.Left, n.Child)
	case plan.DistinctExpr:
		if err := ch.child(r.Left, n.Left); err != nil {
			return err
		}
		return ch.child(r.Right, n.Right)
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// caseExpr is the parser.CaseExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) caseExpr(ch viewLiteralChildren, r parser.CaseExpr, raw parser.Expr) error {
	if n, ok := w.bound.(plan.CaseExpr); ok && len(r.Arms) == len(n.Arms) {
		if err := ch.child(r.Test, n.Test); err != nil {
			return err
		}
		for i, arm := range r.Arms {
			if err := ch.child(arm.Condition, n.Arms[i].Condition); err != nil {
				return err
			}
			if err := ch.child(arm.Result, n.Arms[i].Result); err != nil {
				return err
			}
		}
		return ch.child(r.Else, n.Otherwise)
	}
	return fmt.Errorf("stuntgres: mismatched view literal expression %T / %T", raw, w.bound)
}

// functionExpr is the parser.FunctionExpr case of Binder.captureNormalizedViewLiteralTree.
func (w *viewLiteralWalker) functionExpr(ch viewLiteralChildren, r parser.FunctionExpr) error {
	if n, ok := w.bound.(plan.RangeConstructorExpr); ok {
		if !r.StoredSQLRoutine {
			return fmt.Errorf("missing normalized constructor syntax")
		}
		if err := n.ValidateStoredProvider(); err != nil {
			return err
		}
		if err := w.b.Capture.CaptureRoutineReference(w.path, n.Ref); err != nil {
			return err
		}
		return ch.protocol(expr.WrittenFunction, r.Args)
	}
	if n, ok := w.bound.(plan.SQLRoutineExpr); ok {
		if !r.StoredSQLRoutine {
			return fmt.Errorf("stuntgres: missing normalized SQL routine syntax")
		}
		if err := w.b.captureSQLRoutineReference(w.path, n); err != nil {
			return err
		}
		return ch.protocol(expr.WrittenFunction, r.Args)
	}
	if n, ok := w.bound.(plan.PostgresFDWConnectionExpr); ok {
		if err := n.ValidateStoredProvider(); err != nil {
			return err
		}
		if err := w.b.captureProviderReference(w.path, r, n.RoutineReference.(*catalog.Procedure), n.Ref); err != nil {
			return err
		}
		return ch.protocol(expr.WrittenFunction, r.Args)
	}
	if p, err := routine.ExpressionRoutineDescriptor(w.bound); err != nil {
		return err
	} else if p != nil {
		ref := w.b.Host.CatalogOwner().Domain.Ref(w.b.BindingCatalog().Epoch(), p.Address())
		if err := w.b.captureProviderReference(w.path, r, p, ref); err != nil {
			return err
		}
	}
	if n, ok := w.bound.(plan.InstalledBtreeGiSTExpr); ok {
		if err := ch.children(r.Args, n.Children()); err != nil {
			return err
		}
		w.captureDistanceOperands(r.Args, n.Children())
		return nil
	}
	if n, ok := w.bound.(plan.SeriesExpr); ok {
		return ch.children(r.Args, n.Args)
	}
	if n, ok := w.bound.(plan.SubscriptsExpr); ok {
		return ch.children(r.Args, n.Args)
	}
	if n, ok := w.bound.(plan.UnnestExpr); ok {
		if n.Procedure != nil {
			if err := w.b.captureIntaggReference(w.path, n.Procedure, n.Ref, "int_array_enum"); err != nil {
				return err
			}
		}
		return ch.children(r.Args, n.Args)
	}
	if done, err := w.installedWrapper(ch, r); done {
		return err
	}
	if n, ok := w.bound.(plan.FieldExpr); ok && len(r.Args) == 1 {
		w.b.Capture.CaptureViewComposite(w.path, CompositeSelection, n.Base, []int32{n.Attribute})
		return ch.child(r.Args[0], n.Base)
	}
	if n, ok := w.bound.(plan.LiteralExpr); ok && n.Value.IsNull() {
		switch r.Name.Parts[len(r.Name.Parts)-1].Text {
		case "pg_indexam_has_property", "pg_index_has_property", "pg_index_column_has_property":
			node, err := functions.BindIndexPropertyStructure(w.b, r, false)
			if err != nil {
				return err
			}
			return ch.children(r.Args, node.(expr.Composite).Children())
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
			structure, err := functions.BindVisibilityInquiryStructure(w.b, r)
			if err != nil {
				return err
			}
			return ch.children(r.Args, structure.Children())
		}
	}
	if n, ok := w.bound.(plan.LiteralExpr); ok && n.Value.IsNull() && n.Value.Type().ID() == sqltype.Text {
		switch r.Name.Parts[len(r.Name.Parts)-1].Text {
		case "col_description", "obj_description", "shobj_description":
			visible, err := w.b.builtinVisible(r.Name, FunctionLookup)
			if err != nil {
				return err
			}
			// Reconstruct only for typed literal/column capture. Keep the
			// executable NULL fold, with no child evaluation or preflight.
			structure, err := functions.BindCommentInquiryStructure(w.b, r, visible)
			if err != nil {
				return err
			}
			return ch.children(r.Args, structure.Children())
		}
	}
	if n, ok := w.bound.(plan.ExtensionPathsExpr); ok && len(r.Args) == 1 {
		return ch.child(r.Args[0], n.Arg)
	}
	return ch.protocol(expr.WrittenFunction, r.Args)
}

type installedViewLiteralSpec struct {
	validate   func(view catalog.Read, node expr.Expr, capture plan.RoutineCapture) error
	captureRef bool
	protocol   bool
	children   func(node expr.Expr, raw parser.FunctionExpr) ([]expr.Expr, error)
}

func installedIdentityValidator(
	fn func(catalog.Read, *catalog.Procedure, ids.ObjectRef) error,
) func(catalog.Read, expr.Expr, plan.RoutineCapture) error {
	return func(view catalog.Read, _ expr.Expr, capture plan.RoutineCapture) error {
		return fn(view, capture.Procedure, capture.Ref)
	}
}

func installedProcedureValidator(
	fn func(catalog.Read, *catalog.Procedure) error,
) func(catalog.Read, expr.Expr, plan.RoutineCapture) error {
	return func(view catalog.Read, _ expr.Expr, capture plan.RoutineCapture) error {
		return fn(view, capture.Procedure)
	}
}

func installedUUIDOsspChildren(node expr.Expr, r parser.FunctionExpr) ([]expr.Expr, error) {
	n := node.(plan.InstalledUUIDOsspExpr)
	if len(r.ArgNames) == 0 {
		return n.Args, nil
	}
	member, ok := functions.UUIDOsspLookupSelector(n.Name)
	if !ok || len(r.Args) != 2 || len(n.Args) != 2 {
		return nil, fmt.Errorf("stuntgres: mismatched named UUID arguments")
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
	return lexical[:], nil
}

// installedViewLiteralSpecs lists the installed wrappers handled explicitly by
// viewLiteralWalker.installedWrapper. InstalledBtreeGiSTExpr is handled earlier
// in functionExpr; InstalledAutoincExpr, InstalledCubeSpatialExpr, and
// InstalledSegIntervalExpr intentionally fall through to ch.protocol.
var installedViewLiteralSpecs = map[reflect.Type]installedViewLiteralSpec{
	reflect.TypeFor[plan.InstalledVerifyHeapamExpr](): {
		validate:   installedIdentityValidator(extension.ValidateVerifyHeapamIdentity),
		captureRef: true,
		children: func(node expr.Expr, r parser.FunctionExpr) ([]expr.Expr, error) {
			return node.(plan.InstalledVerifyHeapamExpr).WrittenArguments(r)
		},
	},
	reflect.TypeFor[plan.InstalledConnectbyExpr](): {
		validate: installedIdentityValidator(extension.ValidateTablefuncIdentity),
	},
	reflect.TypeFor[plan.InstalledTablefuncNormalExpr](): {
		validate: installedIdentityValidator(extension.ValidateTablefuncIdentity),
	},
	reflect.TypeFor[plan.InstalledPgPrewarmExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgPrewarmIdentity),
		captureRef: true,
		children: func(node expr.Expr, r parser.FunctionExpr) ([]expr.Expr, error) {
			return node.(plan.InstalledPgPrewarmExpr).Args[:len(r.Args)], nil
		},
	},
	reflect.TypeFor[plan.InstalledAutoprewarmExpr](): {
		validate: func(view catalog.Read, node expr.Expr, capture plan.RoutineCapture) error {
			if capture.Procedure == nil || view.CatalogOwner() == nil || capture.Ref != view.Domain().Ref(view.Epoch(), capture.Procedure.Address()) {
				return fmt.Errorf("stuntgres: invalid installed autoprewarm reference")
			}
			return extension.ValidateAutoprewarmCall(view, capture.Procedure, node.(plan.InstalledAutoprewarmExpr).Autoprewarm)
		},
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgFreespaceExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgFreespaceIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgBuffercacheEvictionExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgBuffercacheIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgBuffercacheAggregateExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgBuffercacheIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgvisibilityExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgvisibilityIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgsurgeryExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgsurgeryIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkGetResultExpr](): {
		validate: func(view catalog.Read, node expr.Expr, capture plan.RoutineCapture) error {
			if err := extension.ValidateDblinkIdentity(view, capture.Procedure, capture.Ref); err != nil {
				return err
			}
			return extension.ValidateDblinkGetResultCall(view, capture.Procedure, node.(plan.InstalledDblinkGetResultExpr).DblinkGetResult)
		},
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkFetchExpr](): {
		validate: func(view catalog.Read, node expr.Expr, capture plan.RoutineCapture) error {
			if err := extension.ValidateDblinkIdentity(view, capture.Procedure, capture.Ref); err != nil {
				return err
			}
			return extension.ValidateDblinkFetchCall(view, capture.Procedure, node.(plan.InstalledDblinkFetchExpr).DblinkFetch)
		},
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkCursorExpr](): {
		validate:   installedIdentityValidator(extension.ValidateDblinkIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkAsyncExpr](): {
		validate:   installedIdentityValidator(extension.ValidateDblinkIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkQueryExpr](): {
		validate: func(view catalog.Read, node expr.Expr, capture plan.RoutineCapture) error {
			if err := extension.ValidateDblinkIdentity(view, capture.Procedure, capture.Ref); err != nil {
				return err
			}
			return extension.ValidateDblinkQueryCall(view, capture.Procedure, node.(plan.InstalledDblinkQueryExpr).DblinkQuery)
		},
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkConnectionExpr](): {
		validate:   installedIdentityValidator(extension.ValidateDblinkIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkNotifyExpr](): {
		validate:   installedIdentityValidator(extension.ValidateDblinkIdentity),
		captureRef: true,
		protocol:   true,
	},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLDeleteExpr](): {
		validate:   installedIdentityValidator(extension.ValidateDblinkIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLInsertExpr](): {
		validate:   installedIdentityValidator(extension.ValidateDblinkIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLUpdateExpr](): {
		validate:   installedIdentityValidator(extension.ValidateDblinkIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgstattupleExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgstattupleIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgstattupleStatsExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgstattupleIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPageinspectExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePageinspectIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgrowlocksExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgrowlocksIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledDblinkGetPkeyExpr](): {
		validate:   installedIdentityValidator(extension.ValidateDblinkIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgStatStatementsExpr](): {
		validate:   installedProcedureValidator(extension.StockPgStatStatements.ValidateProcedure),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgStatStatementsResetExpr](): {
		validate:   installedProcedureValidator(extension.StockPgStatStatements.ValidateProcedure),
		captureRef: true,
		children: func(node expr.Expr, r parser.FunctionExpr) ([]expr.Expr, error) {
			return node.(plan.InstalledPgStatStatementsResetExpr).WrittenArguments(r)
		},
	},
	reflect.TypeFor[plan.InstalledPgpArmorHeadersExpr](): {
		validate:   installedIdentityValidator(extension.ValidatePgpArmorHeadersIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledTablefuncCrosstabExpr](): {
		validate:   installedIdentityValidator(extension.ValidateTablefuncIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledXML2XPathTableExpr](): {
		validate:   installedIdentityValidator(extension.ValidateXML2XPathTableIdentity),
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledPgBuffercacheExpr](): {
		validate: func(view catalog.Read, node expr.Expr, capture plan.RoutineCapture) error {
			if err := extension.ValidatePgBuffercacheIdentity(view, capture.Procedure, capture.Ref); err != nil {
				return err
			}
			return extension.ValidatePgBuffercacheCall(view, capture.Procedure, node.(plan.InstalledPgBuffercacheExpr).PgBuffercache)
		},
		captureRef: true,
	},
	reflect.TypeFor[plan.InstalledAmcheckExpr](): {
		validate: installedIdentityValidator(extension.ValidateAmcheckIdentity),
	},
	reflect.TypeFor[plan.InstalledEarthPointExpr]():  {},
	reflect.TypeFor[plan.InstalledEarthExpr]():       {},
	reflect.TypeFor[plan.InstalledCubeExpr]():        {},
	reflect.TypeFor[plan.InstalledSoundexExpr]():     {},
	reflect.TypeFor[plan.InstalledMetaphoneExpr]():   {},
	reflect.TypeFor[plan.InstalledLevenshteinExpr](): {},
	reflect.TypeFor[plan.InstalledXML2Expr](): {
		validate: func(view catalog.Read, node expr.Expr, capture plan.RoutineCapture) error {
			n := node.(plan.InstalledXML2Expr)
			if !ValidInstalledXML2Shape(n) || capture.Ref.Domain() != view.Domain() || capture.Ref.Epoch != view.Epoch() {
				return fmt.Errorf("stuntgres: invalid captured xml2 identity")
			}
			return extension.StockXML2.ValidateProcedure(view, capture.Procedure)
		},
	},
	reflect.TypeFor[plan.InstalledSSLInfoExpr](): {
		validate: func(view catalog.Read, node expr.Expr, capture plan.RoutineCapture) error {
			n := node.(plan.InstalledSSLInfoExpr)
			if !ValidInstalledSSLInfoShape(n) || capture.Ref.Domain() != view.Domain() || capture.Ref.Epoch != view.Epoch() {
				return fmt.Errorf("stuntgres: invalid captured sslinfo identity")
			}
			return extension.StockSSLInfo.ValidateProcedure(view, capture.Procedure)
		},
	},
	reflect.TypeFor[plan.InstalledUUIDOsspExpr](): {
		children: installedUUIDOsspChildren,
	},
	reflect.TypeFor[plan.InstalledCryptoExpr](): {},
	reflect.TypeFor[plan.InstalledTextExpr]():   {},
}

// installedWrapper handles the installed-routine wrappers that capture view
// literals through explicit validation and child-order rules rather than the
// generic protocol fallback. It reports false for all other bound nodes.
func (w *viewLiteralWalker) installedWrapper(ch viewLiteralChildren, r parser.FunctionExpr) (bool, error) {
	if w.bound == nil {
		return false, nil
	}
	spec, ok := installedViewLiteralSpecs[reflect.TypeOf(w.bound)]
	if !ok {
		return false, nil
	}
	capture, _ := plan.InstalledCapture(w.bound)
	if spec.validate != nil {
		if err := spec.validate(w.b.BindingCatalog(), w.bound, capture); err != nil {
			return true, err
		}
	}
	if spec.captureRef {
		if err := w.b.Capture.CaptureRoutineReference(w.path, capture.Ref); err != nil {
			return true, err
		}
	}
	if spec.protocol {
		return true, ch.protocol(expr.WrittenFunction, r.Args)
	}
	var (
		args []expr.Expr
		err  error
	)
	if spec.children != nil {
		args, err = spec.children(w.bound, r)
		if err != nil {
			return true, err
		}
	} else {
		args, _ = plan.InstalledChildren(w.bound)
	}
	return true, ch.children(r.Args, args)
}

// captureDistanceOperands retains the selected formal type of every operand
// whose bare text could select another distance overload on replay. A coerced
// UNKNOWN is already a typed literal, so no implicit cast node retains it.
func (w *viewLiteralWalker) captureDistanceOperands(raw []parser.Expr, operands []expr.Expr) {
	for i, arg := range operands {
		key := w.path
		key.Argument = i + 1
		if _, literal := arg.(plan.LiteralExpr); !literal {
			w.b.captureImplicitViewOperand(key, arg)
			continue
		}
		if _, explicit := raw[i].(parser.CastExpr); explicit {
			continue
		}
		if written, ok := raw[i].(parser.LiteralExpr); ok && written.Value.Kind == parser.IntegerValue && arg.ResultUsage().Type.ID() == sqltype.Int4 {
			continue // Its bare text is int4 again.
		}
		w.b.captureViewOperandUsage(key, arg.ResultUsage())
	}
}

func (b *Binder) captureImplicitViewOperand(path ViewLiteralPath, arg expr.Expr) {
	if coercion, ok := arg.(plan.CoercionExpr); ok && coercion.Mode == sqltype.Implicit {
		b.captureViewOperandUsage(path, coercion.Usage)
	}
}

func (b *Binder) captureViewOperandUsage(path ViewLiteralPath, usage sqltype.Usage) {
	if b.Capture.CastUsages == nil {
		b.Capture.CastUsages = make(map[ViewLiteralPath]sqltype.Usage)
	}
	b.Capture.CastUsages[path] = usage
}

func (ch viewLiteralChildren) children(raw []parser.Expr, bound []expr.Expr) error {
	if len(raw) != len(bound) {
		return fmt.Errorf("stuntgres: mismatched view literal arguments")
	}
	for i := range raw {
		if err := ch.child(raw[i], bound[i]); err != nil {
			return err
		}
	}
	return nil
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
