package analyze

import (
	"fmt"
	"strings"
	"stuntgres/internal/sqlstate"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type SQLCallable struct {
	Procedure *catalog.Procedure
	Inputs    []sqltype.Usage
	// targets are family-resolved applicability usages, never ranking inputs.
	Targets     []sqltype.Usage
	Path        int
	Variadic    bool
	polymorphic bool
	InputMap    []plan.RoutineInput
	// OutputMap is nonexecuting, in declaration output order. A negative
	// Start records an omitted default, not an executable destination.
	OutputMap        []plan.RoutineInput
	NamedDeclaration []sqltype.Usage
	Signature        proc.InvocationSignature
}
type sqlCallableSelection struct {
	SQLCallable
	auth                Authority
	args                []expr.Expr
	filter              expr.Expr
	properties          expr.Properties
	typeInquiryUnknown  *functions.TypeInquiryUnknownArgument
	typeInquiryStringIO *sqltype.Descriptor
	// Ordinary selected typename calls retain their target and analyzed operand,
	// not a synthetic parser FunctionCast or a speculative routine winner.
	typeNameTarget  sqltype.Usage
	typeNamePlan    sqltype.CoercionPlan
	typeNameOperand ComparisonOperand
	// A diagnostic-only call may reenter only this authenticated builtin recipe.
	resolutionOnlyBinding string
}

// internalCallError runs only after lawful applicability and winner selection.
// Lookup-only signatures cannot reach provider dispatch through this boundary.
func (candidate SQLCallable) internalCallError(pos parser.Position) error {
	for _, input := range candidate.Inputs {
		if input.Type.ID() == sqltype.Internal {
			return expr.ErrorAt("0A000", `functions accepting type "internal" cannot be called explicitly`, pos)
		}
	}
	if candidate.Procedure.Result == 2281 {
		return expr.ErrorAt("0A000", `functions returning type "internal" cannot be called explicitly`, pos)
	}
	return nil
}

func (b *Binder) BindSQLCallable(raw parser.FunctionExpr) (expr.Expr, bool, error) {
	if b.Clause.selectedCallReentry {
		b.Clause.selectedCallReentry = false
		return nil, false, nil
	}
	if raw.Syntax != parser.OrdinaryFunctionSyntax || raw.StringSyntax != parser.OrdinaryStringSyntax {
		return nil, false, nil
	}
	if !raw.ProcedureCall {
		if node, handled, err := b.retainedTypeNameCast(raw); handled || err != nil {
			if err == nil && handled && b.replayConstructorCall(raw) {
				return nil, true, fmt.Errorf("stuntgres: invalid restore scalar")
			}
			return node, handled, err
		}
	}
	previousCall := b.Consumer.CallArguments
	if raw.ProcedureCall {
		b.Consumer.CallArguments = true
	}
	defer func() { b.Consumer.CallArguments = previousCall }()
	selected, handled, err := b.selectSQLCallable(raw, nil)
	if raw.ProcedureCall {
		if diagnostic, ok := err.(*sqlstate.Error); ok &&
			(diagnostic.Code == "42883" || diagnostic.Code == "42725") &&
			strings.HasPrefix(diagnostic.Message, "function "+catalog.ObjectNameText(raw.Name)+"(") {
			copy := *diagnostic
			copy.Message = strings.Replace(copy.Message, "function ", "procedure ", 1)
			copy.Hint = strings.ReplaceAll(copy.Hint, "function", "procedure")
			err = &copy
		}
	}
	if err != nil || !handled {
		return nil, handled, err
	}
	node, err := b.finishSQLCallable(raw, selected, nil, ExpressionPolicy{Context: ProjectionContext})
	return node, true, err
}

// One callable selector serves ordinary calls and parser-lowered aggregate/cast
// spellings. A cast offers its existing type-owner shortcut only AFTER exact
// routine identity and BEFORE implicit/unknown matching. It never evaluates.
func (b *Binder) selectSQLCallable(raw parser.FunctionExpr, cast *parser.CastExpr) (sqlCallableSelection, bool, error) {
	r := sqlCallableSelect{b: b, raw: raw}
	if !r.nameCanSelect(cast) {
		return r.selection, false, nil
	}
	if r.resolutionOnlyCatalogSelect && len(raw.Args) > 100 {
		if err := b.bindOverLimitFunctionArguments(raw.Args); err != nil {
			return r.selection, true, err
		}
		if _, err := b.AnalyzeAggregateFilter(parser.AggregateExpr{Filter: raw.Filter}); err != nil {
			return r.selection, true, err
		}
		return r.selection, true, expr.ErrorAt("54023", "cannot pass more than 100 arguments to a function", raw.Pos)
	}
	if err := r.lookupCandidates(); err != nil {
		return r.selection, true, err
	}
	if !r.raw.ProcedureCall && !r.typeName && !r.providerOverride && !r.hasSQL && !r.hasCube && !r.b.BindingCatalog().HasCasts() {
		return r.selection, false, nil
	}
	if err := r.analyzeOperands(); err != nil {
		return r.selection, true, err
	}
	if done, err := r.selectWinner(cast); done || err != nil {
		return r.selection, true, err
	}
	if err := r.checkWinner(); err != nil {
		return r.selection, true, err
	}
	if err := r.coerceArguments(); err != nil {
		return r.selection, true, err
	}
	return r.selection, true, nil
}

func SelectSQLCallables(
	view catalog.Read,
	candidates []SQLCallable,
	operands []ComparisonOperand,
	assumeKnown func(SQLCallable, *sqltype.Descriptor) bool,
) []SQLCallable {
	viable := candidates[:0]
	for _, candidate := range candidates {
		valid := true
		for i, o := range operands {
			target := candidate.Inputs[i]
			if candidate.Targets != nil {
				target = candidate.Targets[i]
			}
			if o.descriptor() != nil && target.Type != nil && target.Type.Concrete() {
				if err := catalog.CanCoerce(view, o.usage(), target, sqltype.Implicit); err != nil {
					valid = false
					break
				}
			}
		}
		if valid {
			viable = append(viable, candidate)
		}
	}
	candidates = viable
	// Exact-count and same-category preferred inputs are independent passes.
	for _, preferred := range []bool{false, true} {
		best := -1
		out := candidates[:0]
		for _, candidate := range candidates {
			score := 0
			for i, o := range operands {
				if t := o.descriptor(); t != nil {
					t = t.BaseType()
					target := candidate.Inputs[i].Type
					if !preferred && t == target {
						score++
					}
					if preferred {
						from, _ := t.PGTypeMetadata()
						to, _ := target.PGTypeMetadata()
						if t == target || from.Category == to.Category && to.Preferred {
							score++
						}
					}
				}
			}
			if score > best {
				out = out[:0]
				best = score
			}
			if score == best {
				out = append(out, candidate)
			}
		}
		candidates = out
	}
	if len(candidates) > 1 {
		// Discover every unknown category against the same candidate set.
		// A conflicting non-string slot aborts this phase, even if another
		// slot would otherwise select one candidate.
		type unknownSlot struct {
			category  string
			preferred bool
		}
		var small [4]unknownSlot
		slots := small[:min(len(operands), len(small))]
		if len(operands) > len(small) {
			slots = make([]unknownSlot, len(operands))
		}
		consistent := true
		for i, o := range operands {
			if o.descriptor() != nil {
				continue
			}
			slot := &slots[i]
			conflict := false
			for _, candidate := range candidates {
				facts, _ := candidate.Inputs[i].Type.PGTypeMetadata()
				if slot.category == "" {
					slot.category, slot.preferred = facts.Category, facts.Preferred
				} else if facts.Category == slot.category {
					slot.preferred = slot.preferred || facts.Preferred
				} else if facts.Category == "S" {
					slot.category, slot.preferred = facts.Category, facts.Preferred
				} else {
					conflict = true
				}
			}
			if conflict && slot.category != "S" {
				consistent = false
			}
		}
		if consistent {
			// Count before compacting: if nothing survives, PostgreSQL keeps
			// the prephase candidate set for its final known-type heuristic.
			survives := func(candidate SQLCallable) bool {
				for i, o := range operands {
					if o.descriptor() == nil {
						facts, _ := candidate.Inputs[i].Type.PGTypeMetadata()
						if facts.Category != slots[i].category || slots[i].preferred && !facts.Preferred {
							return false
						}
					}
				}
				return true
			}
			count := 0
			for _, candidate := range candidates {
				if survives(candidate) {
					count++
				}
			}
			if count != 0 {
				out := candidates[:0]
				for _, candidate := range candidates {
					if survives(candidate) {
						out = append(out, candidate)
					}
				}
				candidates = out
			}
		}
	}
	if len(candidates) > 1 {
		var known *sqltype.Descriptor
		same := true
		for _, o := range operands {
			if t := o.descriptor(); t != nil {
				t = t.BaseType()
				if known != nil && t != known {
					same = false
				}
				known = t
			}
		}
		if same && known != nil {
			out := candidates[:0]
			for _, candidate := range candidates {
				valid := true
				if assumeKnown != nil {
					valid = assumeKnown(candidate, known)
				} else {
					for i, o := range operands {
						if o.descriptor() == nil {
							if err := catalog.CanCoerce(view, known.Usage(), candidate.Inputs[i], sqltype.Implicit); err != nil {
								valid = false
								break
							}
						}
					}
				}
				if valid {
					out = append(out, candidate)
				}
			}
			if len(out) != 0 {
				candidates = out
			}
		}
	}
	return candidates
}

func (b *Binder) finishSQLCallable(raw parser.FunctionExpr, selected sqlCallableSelection, original parser.Expr, policy ExpressionPolicy) (releasedResult expr.Expr, releaseErr error) {
	defer func() {
		if releaseErr == nil && releasedResult != nil && selected.Procedure != nil {
			releasedResult, releaseErr = b.captureFunctionResult(raw, releasedResult)
		}
	}()
	previousFilter := b.Clause.selectedFilter
	b.Clause.selectedFilter = selected.filter
	defer func() { b.Clause.selectedFilter = previousFilter }()
	// Syntax eligibility admits a name bucket, not every overload in it.
	// Reject a different ordinary winner before constructing its body/provider.
	if b.replayConstructorCall(raw) && (selected.Procedure == nil || selected.Procedure.RangeConstructor == nil) {
		return nil, fmt.Errorf("stuntgres: invalid restore scalar")
	}
	if selected.typeNameTarget.Type != nil {
		return b.finishTypeNameCall(raw, selected)
	}
	d := selected.Procedure
	if d != nil && d.Implementation == extension.StockPostgresFDW && d.Foreign == nil {
		return b.finishPostgresFDWConnectionCall(raw, selected)
	}
	if d != nil && (d.Implementation == extension.StockFileFDW || d.Implementation == extension.StockPostgresFDW) {
		return b.finishStockFDWCall(raw, selected, d)
	}
	if d != nil && extension.StockInsertUsername.SupportsDMLTrigger(d) {
		return b.finishInsertUsernameCall(raw, selected, d)
	}
	if extension.ModdatetimeProviderOf(d) == extension.StockModdatetime || extension.StockLo.SupportsDMLTrigger(d) {
		return b.finishModdatetimeLoCall(raw, selected, d)
	}
	// Selected operator/cast dispatch passes already-bound arguments through
	// negative binder-local slots. Only the owning written operator/cast may
	// freeze their source recipes; a nested provider must not publish those
	// transport slots into the stored syntax map.
	freezeSyntax := b.Params.NoParameters || b.Consumer.frozenDefinition
	if freezeSyntax {
		for _, arg := range raw.Args {
			if slot, ok := arg.(parser.ParameterExpr); ok && slot.Number < 0 {
				freezeSyntax = false
				break
			}
		}
	}
	if _, loweredCast := original.(parser.CastExpr); loweredCast && d != nil && freezeSyntax {
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(original)] = raw
	}
	var castResult *sqltype.Descriptor
	citextConversion := false
	if d != nil && extension.CitextProviderOf(d) == extension.StockCitext {
		switch d.Signature {
		case "1042", "16", "869":
			var ok bool
			castResult, ok = b.authorityType(selected.auth, sqltype.ID(d.Result))
			if !ok || !castResult.IsCitext() {
				return nil, fmt.Errorf("invalid installed citext conversion result")
			}
			symbol, err := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
			if err != nil {
				return nil, err
			}
			if symbol != "citext" {
				return nil, fmt.Errorf("invalid installed citext conversion identity")
			}
			citextConversion = true
		}
	}
	if d != nil && (citextConversion || d.Builtin != nil && d.Builtin.Providers&functions.CastRoutineProvider != 0) {
		return b.finishCastRoutineCall(raw, selected, d, castResult, citextConversion)
	}
	if d != nil && d.RangeConstructor != nil {
		return b.finishRangeConstructorCall(raw, selected, d, freezeSyntax)
	}
	if d != nil {
		if node, handled, err := b.finishIntarrayOperationCall(raw, selected, d, freezeSyntax); handled {
			return node, err
		}
	}
	if d != nil && d.Origin != nil &&
		(extension.IntarrayProviderOf(d) == extension.StockIntarray && (d.Origin.Declaration == 4 || d.Origin.Declaration == 5) ||
			extension.HstoreProviderOf(d) == extension.StockHstore && (d.Origin.Declaration == extension.HstoreGistKeyInputSlot || d.Origin.Declaration == extension.HstoreGistKeyOutputSlot) ||
			extension.LtreeProviderOf(d) == extension.StockLtree && (d.Origin.Declaration == extension.LtreeGiSTStorageInputSlot || d.Origin.Declaration == extension.LtreeGiSTStorageOutputSlot)) {
		return b.finishOpaqueIOCall(raw, selected, d, freezeSyntax)
	}
	if d != nil && extension.IsnProviderOf(d) == extension.StockIsn && d.Origin != nil && d.Origin.Declaration >= extension.IsnComparisonStart {
		return b.finishIsnCall(raw, selected, d, freezeSyntax)
	}
	if d != nil && extension.LtreeProviderOf(d) == extension.StockLtree {
		if node, handled, err := b.finishLtreeCall(raw, selected, d, freezeSyntax); handled {
			return node, err
		}
	}
	if d != nil && extension.PgTrgmProviderOf(d) == extension.StockPgTrgm && d.Origin != nil {
		switch slot := d.Origin.Declaration; {
		case slot == extension.PgTrgmGtrgmInputSlot || slot == extension.PgTrgmGtrgmOutputSlot:
			return b.finishOpaqueIOCall(raw, selected, d, freezeSyntax)
		case slot >= 0 && slot < extension.PgTrgmOperatorStart:
			return b.finishPgTrgmCall(raw, selected, d, freezeSyntax)
		}
	}
	if d != nil && extension.HstoreProviderOf(d) == extension.StockHstore {
		if node, handled, err := b.finishHstoreCall(raw, selected, d, freezeSyntax); handled {
			return node, err
		}
	}
	if d != nil && extension.CitextProviderOf(d) == extension.StockCitext {
		if node, handled, err := b.finishCitextCall(raw, selected, d, freezeSyntax); handled {
			return node, err
		}
	}
	if d != nil && extension.HstoreProviderOf(d) == extension.StockHstore {
		if node, handled, err := b.finishHstoreComparisonCall(raw, selected, d, freezeSyntax); handled {
			return node, err
		}
	}
	if d != nil && d.Implementation == extension.StockBtreeGin {
		return b.finishBtreeGinCall(raw, selected, freezeSyntax)
	}
	if d != nil && d.Implementation == extension.StockBtreeGiST {
		return b.finishBtreeGiSTScalarCall(raw, selected, freezeSyntax)
	}
	if d != nil && extension.CubeProviderOf(d) == extension.StockCube {
		if node, handled, err := b.finishCubeCall(raw, selected, d, freezeSyntax); handled {
			return node, err
		}
	}
	if d != nil && extension.RefintProviderOf(d) == extension.StockRefint {
		return b.finishRefintCall(raw, selected, d, freezeSyntax)
	}
	if d != nil && d.RoutineDefinition() != nil {
		return b.finishSQLRoutineCall(raw, selected, d, freezeSyntax)
	}
	previous, previousSyntax, previousArguments := b.Clause.SelectedOperatorArgs, b.Clause.SelectedOperatorSyntax, b.Clause.SelectedCallArguments
	previousReentry, previousCallee := b.Clause.selectedCallReentry, b.Clause.selectedWindowCallee
	previousTypeInquiryUnknown := b.Clause.selectedTypeInquiryUnknown
	previousTypeInquiryStringIO := b.Clause.selectedTypeInquiryStringIO
	previousAggregate := b.Clause.selectedAggregate
	previousProcedure := b.Clause.selectedProcedure
	b.Clause.selectedProcedure = d
	binding := selected.resolutionOnlyBinding
	if binding == "" {
		var err error
		binding, err = callableProviderBindingName(selected.auth.ReadCatalog(), d)
		if err != nil {
			b.Clause.selectedProcedure = previousProcedure
			return nil, err
		}
	}
	if d != nil && d.Aggregate != nil && d.DynamicCallable() {
		b.Clause.selectedAggregate = d
	}
	b.Clause.SelectedOperatorArgs, b.Clause.SelectedOperatorSyntax, b.Clause.SelectedCallArguments = selected.args, raw.Args, true
	b.Clause.selectedTypeInquiryUnknown = selected.typeInquiryUnknown
	b.Clause.selectedTypeInquiryStringIO = selected.typeInquiryStringIO
	// The winner's immediate gateway consumes this bit before its provider
	// analyzes FILTER, ORDER BY or other previously unanalyzed children.
	b.Clause.selectedCallReentry = true
	b.Clause.selectedWindowCallee = parser.ObjectName{}
	if d != nil && (d.RoutineKind == catalog.WindowRoutine || d.Aggregate != nil && d.DynamicCallable()) {
		b.Clause.selectedWindowCallee = raw.Name
	}
	defer func() {
		b.Clause.SelectedOperatorArgs, b.Clause.SelectedOperatorSyntax, b.Clause.SelectedCallArguments = previous, previousSyntax, previousArguments
		b.Clause.selectedAggregate = previousAggregate
		b.Clause.selectedCallReentry = previousReentry
		b.Clause.selectedWindowCallee = previousCallee
		b.Clause.selectedProcedure = previousProcedure
		b.Clause.selectedTypeInquiryUnknown = previousTypeInquiryUnknown
		b.Clause.selectedTypeInquiryStringIO = previousTypeInquiryStringIO
	}()
	args := append([]parser.Expr(nil), raw.Args...)
	for i, arg := range selected.args {
		if arg != nil {
			args[i] = parser.ParameterExpr{Number: -i - 1, Pos: arg.SourcePosition()}
		}
	}
	if aggregate, ok := original.(parser.AggregateExpr); ok {
		namespace, _ := b.authorityNamespace(selected.auth, d.Namespace())
		aggregate.Schema = &parser.Identifier{Text: namespace.Name()}
		aggregate.Name = binding
		if aggregate.Within {
			count := len(aggregate.Args)
			aggregate.Order = append([]parser.OrderKey(nil), aggregate.Order...)
			for i := range aggregate.Order {
				aggregate.Order[i].Expr = args[count+i]
			}
			aggregate.Args = args[:count]
		} else {
			aggregate.Args = args
		}
		return b.Bind(aggregate, policy)
	}
	if d.RoutineKind == catalog.AggregateRoutine || d.RoutineKind == catalog.WindowRoutine {
		namespace, _ := b.authorityNamespace(selected.auth, d.Namespace())
		lowered := parser.AggregateExpr{
			Name: binding, Schema: &parser.Identifier{Text: namespace.Name()}, Args: args, Pos: raw.Pos,
			Star: raw.Star, Distinct: raw.Distinct, Variadic: raw.Variadic, Order: raw.Order,
			Filter: raw.Filter, Window: raw.Window, Within: raw.Within, WithinPos: raw.WithinPos,
		}
		node, err := b.Bind(lowered, policy)
		if err == nil && freezeSyntax {
			// Ordinary written names can select aggregates and windows after a
			// relabel. Capture their checked lowering at the same occurrence,
			// but retain written operands rather than binder-local placeholders.
			key := b.storedExpressionSyntaxKey(raw)
			if _, normalized := b.Stored.Syntax[key]; !normalized {
				lowered.Name = raw.Name.Parts[len(raw.Name.Parts)-1].Text
				lowered.Schema = nil
				if len(raw.Name.Parts) == 2 {
					lowered.Schema = &raw.Name.Parts[0]
				}
				lowered.Args = raw.Args
				if b.Stored.Syntax == nil {
					b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
				}
				b.Stored.Syntax[key] = lowered
			}
		}
		return node, err
	}
	namespace, _ := b.authorityNamespace(selected.auth, d.Namespace())
	raw.Name = parser.ObjectName{Parts: []parser.Identifier{{Text: namespace.Name()}, {Text: binding}}}
	raw.Args = args
	if selected.resolutionOnlyBinding == "" {
		return b.BindFunctionProvider(raw)
	}
	// Only this provider reentry copy becomes executable. The provider must
	// capture the same declaration it won, not merely a recipe of that name.
	raw.ResolutionOnly = false
	node, err := b.BindFunctionProvider(raw)
	if err != nil {
		return nil, err
	}
	captured, err := routine.ExpressionRoutineDescriptor(node)
	if err != nil {
		return nil, err
	}
	if captured != d {
		return nil, fmt.Errorf("stuntgres: builtin provider %s did not bind the selected routine declaration", binding)
	}
	return node, nil
}

// finishTypeNameCall coerces the analyzed operand of a call written as a type name, such as
// int4(x), to the selected target type.
func (b *Binder) finishTypeNameCall(raw parser.FunctionExpr, selected sqlCallableSelection) (expr.Expr, error) {
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	operand, target := selected.typeNameOperand, selected.typeNameTarget
	arg := functions.Argument{Expression: operand.Node, Raw: operand.raw}
	if operand.descriptor() != nil {
		arg.Usage = operand.usage()
	}
	return b.CoerceArgument(
		arg,
		functions.CoercionRequest{Intent: functions.TypeNameCastArgument, Target: target, Plan: selected.typeNamePlan, Planned: true, TypeNameCallPosition: raw.Pos},
	)
}

// finishStockFDWCall finishes a call of the handler or validator routine of the stock file_fdw or
// postgres_fdw extension.
func (b *Binder) finishStockFDWCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
) (expr.Expr, error) {
	var err error
	if d.Implementation == extension.StockPostgresFDW {
		err = extension.StockPostgresFDW.ValidateProcedure(selected.auth.ReadCatalog(), d)
	} else {
		err = extension.StockFileFDW.ValidateProcedure(selected.auth.ReadCatalog(), d)
	}
	if err != nil {
		return nil, err
	}
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	namespace, ok := b.authorityNamespace(selected.auth, d.Namespace())
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing stock FDW namespace")
	}
	info := b.Info(b.Type(sqltype.ID(d.Result)).Usage(), raw.Pos, selected.properties)
	info.RoutineReference = d
	ref := b.Host.CatalogOwner().Domain.Ref(selected.auth.ReadCatalog().Epoch(), d.Address())
	b.dependency(ref, d.Revision())
	node := plan.StockFDWExpr{Info: info, Ref: ref, Namespace: namespace.Name(), Args: selected.args}
	return node, node.ValidateStoredProvider()
}

// finishInsertUsernameCall finishes a call of the installed insert_username trigger routine.
func (b *Binder) finishInsertUsernameCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
) (expr.Expr, error) {
	if err := extension.StockInsertUsername.ValidateProcedure(selected.auth.ReadCatalog(), d); err != nil {
		return nil, err
	}
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	namespace, ok := b.authorityNamespace(selected.auth, d.Namespace())
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing insert_username namespace")
	}
	info := b.Info(b.Type(2279).Usage(), raw.Pos, expr.Properties{Volatility: expr.Volatile})
	info.RoutineReference = d
	ref := b.Host.CatalogOwner().Domain.Ref(selected.auth.ReadCatalog().Epoch(), d.Address())
	b.dependency(ref, d.Revision())
	return plan.InsertUsernameExpr{Info: info, Ref: ref, Namespace: namespace.Name()}, nil
}

// finishModdatetimeLoCall finishes a call of the installed moddatetime or lo_manage trigger
// routine.
func (b *Binder) finishModdatetimeLoCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
) (expr.Expr, error) {
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if raw.Star {
		name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
		return nil, expr.ErrorAt("42809", name+"(*) specified, but "+name+" is not an aggregate function", raw.Pos)
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	view := selected.auth.ReadCatalog()
	symbol, err := extension.ProcedureSymbol(view, d)
	if err != nil {
		return nil, err
	}
	info := b.Info(b.Type(2279).Usage(), raw.Pos, selected.properties)
	info.RoutineReference = d
	b.dependency(b.Host.CatalogOwner().Domain.Ref(view.Epoch(), d.Address()), d.Revision())
	return functions.TriggerBuiltin{Info: info, Name: symbol}, nil
}

// finishCastRoutineCall finishes a call of a cast routine: a built-in cast provider or an installed
// citext conversion.
func (b *Binder) finishCastRoutineCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	castResult *sqltype.Descriptor,
	citextConversion bool,
) (expr.Expr, error) {
	result := castResult
	if result == nil {
		result = b.Type(sqltype.ID(d.Result))
	}
	if err := b.CaptureTypeDiagnosticInput(result); err != nil {
		return nil, err
	}
	if result.ContainsCatalogIdentifier() {
		if err := b.captureElementInput(); err != nil {
			return nil, err
		}
	}
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	info, err := b.CollatedInfo(b.Info(result.Usage(), raw.Pos, selected.properties), selected.args...)
	if err != nil {
		return nil, err
	}
	if citextConversion {
		info.RoutineReference = d
		ref := b.Host.CatalogOwner().Domain.Ref(selected.auth.ReadCatalog().Epoch(), d.Address())
		b.dependency(ref, d.Revision())
	} else {
		var err error
		info, err = b.selectedBuiltinRoutineInfo(info, d.Builtin)
		if err != nil {
			return nil, err
		}
	}
	namespace, ok := b.authorityNamespace(selected.auth, d.Namespace())
	if !ok {
		return nil, fmt.Errorf("missing cast routine namespace")
	}
	return functions.NewCastRoutine(info, d.Name(), namespace.Name(), selected.args, d.Volatility)
}

// finishRangeConstructorCall finishes a call of a range type constructor and records its frozen
// written syntax for a stored definition.
func (b *Binder) finishRangeConstructorCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, error) {
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	view := selected.auth.ReadCatalog()
	if err := catalog.ValidateRangeConstructor(view, d); err != nil {
		return nil, err
	}
	ref := b.Host.CatalogOwner().Domain.Ref(view.Epoch(), d.Address())
	b.dependency(ref, d.Revision())
	result, _ := b.authorityType(selected.auth, sqltype.ID(d.Result))
	info := b.Info(result.Usage(), raw.Pos, selected.properties)
	info.RoutineReference = d
	if freezeSyntax {
		namespace, ok := b.authorityNamespace(selected.auth, d.Namespace())
		if !ok {
			return nil, fmt.Errorf("missing constructor namespace")
		}
		frozen := parser.FunctionExpr{
			Name:             parser.ObjectName{Parts: []parser.Identifier{{Text: namespace.Name()}, {Text: d.Name()}}},
			Args:             raw.Args,
			ArgNames:         raw.ArgNames,
			Variadic:         raw.Variadic,
			Pos:              raw.Pos,
			StoredSQLRoutine: true,
		}
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	node := plan.RangeConstructorExpr{Info: info, Procedure: d, Ref: ref, Args: selected.args, Variadic: raw.Variadic}
	if err := node.ValidateStoredProvider(); err != nil {
		return nil, err
	}
	return node, nil
}

// finishIntarrayOperationCall finishes a call of an installed intarray sort, slice, set or query routine;
// for any other selected routine it reports handled false.
func (b *Binder) finishIntarrayOperationCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, bool, error) {
	if extension.IntarrayProviderOf(d) != extension.StockIntarray {
		return nil, false, nil
	}
	view := selected.auth.ReadCatalog()
	var node expr.Expr
	var err error
	if operation, ok := extension.IntarraySortProcedure(view, d); ok {
		node, err = b.bindSelectedIntarraySort(raw, selected, operation)
	} else if operation, ok := extension.IntarraySliceProcedure(view, d); ok {
		node, err = b.bindSelectedIntarraySlice(raw, selected, operation)
	} else if operation, ok := extension.IntarraySetProcedure(view, d); ok {
		node, err = b.bindSelectedIntarraySet(raw, selected, operation)
	} else if operation, ok := extension.IntarrayQueryProcedure(view, d); ok {
		node, err = b.bindSelectedIntarrayQuery(raw, selected, operation)
	} else {
		return nil, false, nil
	}
	if err == nil && freezeSyntax {
		symbol, failure := extension.ProcedureSymbol(view, d)
		if failure != nil {
			return nil, true, failure
		}
		frozen := raw
		frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	return node, true, err
}

// finishOpaqueIOCall finishes only the selected installed type's I/O call.
func (b *Binder) finishOpaqueIOCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, error) {
	node, err := b.bindSelectedOpaqueIO(raw, selected)
	if err == nil && freezeSyntax {
		symbol, failure := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
		if failure != nil {
			return nil, failure
		}
		frozen := raw
		frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	return node, err
}

// finishIsnCall finishes a call of an installed isn comparison routine.
func (b *Binder) finishIsnCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, error) {
	node, err := b.bindSelectedIsn(raw, selected)
	if err == nil && freezeSyntax {
		symbol, failure := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
		if failure != nil {
			return nil, failure
		}
		frozen := raw
		frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	return node, err
}

// finishLtreeCall validates an installed ltree routine and finishes a call of its path, lquery,
// ltxtquery, hierarchy or array routines; for the other ltree routines it reports handled false.
func (b *Binder) finishLtreeCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, bool, error) {
	if err := extension.StockLtree.ValidateProcedure(selected.auth.ReadCatalog(), d); err != nil {
		return nil, true, err
	}
	if operation, ok := extension.LtreePathProcedure(selected.auth.ReadCatalog(), d); ok {
		node, err := b.bindSelectedLtreePath(raw, selected, operation)
		if err == nil && freezeSyntax {
			symbol, failure := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
			if failure != nil {
				return nil, true, failure
			}
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if operation, ok := extension.LtreeLqueryProcedure(selected.auth.ReadCatalog(), d); ok {
		node, err := b.bindSelectedLtreeLquery(raw, selected, operation)
		if err == nil && freezeSyntax {
			symbol, failure := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
			if failure != nil {
				return nil, true, failure
			}
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if operation, ok := extension.LtreeLtxtqueryProcedure(selected.auth.ReadCatalog(), d); ok {
		node, err := b.bindSelectedLtreeLtxtquery(raw, selected, operation)
		if err == nil && freezeSyntax {
			symbol, failure := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
			if failure != nil {
				return nil, true, failure
			}
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if operation, ok := extension.LtreeHierarchyProcedure(selected.auth.ReadCatalog(), d); ok {
		node, err := b.bindSelectedLtreeHierarchy(raw, selected, operation)
		if err == nil && freezeSyntax {
			symbol, failure := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
			if failure != nil {
				return nil, true, failure
			}
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if operation, ok := extension.LtreeArrayProcedure(selected.auth.ReadCatalog(), d); ok {
		node, err := b.bindSelectedLtreeArray(raw, selected, operation)
		if err == nil && freezeSyntax {
			symbol, failure := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
			if failure != nil {
				return nil, true, failure
			}
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	return nil, false, nil
}

// finishPgTrgmCall finishes a call of an installed pg_trgm routine.
func (b *Binder) finishPgTrgmCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, error) {
	symbol, err := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
	if err != nil {
		return nil, err
	}
	node, err := b.bindSelectedPgTrgm(raw, selected, symbol)
	if err == nil && freezeSyntax {
		frozen := raw
		frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	return node, err
}

// finishHstoreCall finishes a call of an installed hstore conversion, record or constructor
// routine; for the other hstore routines it reports handled false.
func (b *Binder) finishHstoreCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, bool, error) {
	symbol, err := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
	if err != nil {
		return nil, true, err
	}
	if symbol == "hstore_to_array" ||
		symbol == "hstore_to_matrix" ||
		symbol == "hstore_to_json" ||
		symbol == "hstore_to_json_loose" ||
		symbol == "hstore_to_jsonb" ||
		symbol == "hstore_to_jsonb_loose" ||
		symbol == "hstore_skeys" ||
		symbol == "hstore_svals" ||
		symbol == "hstore_each" {
		var node expr.Expr
		var err error
		if symbol == "hstore_skeys" || symbol == "hstore_svals" || symbol == "hstore_each" {
			node, err = b.bindSelectedHstoreRows(raw, selected, symbol)
		} else if symbol == "hstore_to_json" || symbol == "hstore_to_json_loose" || symbol == "hstore_to_jsonb" || symbol == "hstore_to_jsonb_loose" {
			node, err = b.bindSelectedHstoreJSON(raw, selected, symbol)
		} else {
			node, err = b.bindSelectedHstoreArray(raw, selected, symbol)
		}
		if err == nil && freezeSyntax {
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if symbol == "hstore_from_record" || symbol == "hstore_populate_record" {
		node, err := b.bindSelectedHstoreRecord(raw, selected, symbol)
		if err == nil && freezeSyntax {
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if symbol == "hstore_from_text" ||
		symbol == "hstore_from_arrays" ||
		symbol == "hstore_from_array" ||
		symbol == "hstore_fetchval" ||
		symbol == "hstore_slice_to_array" ||
		symbol == "hstore_exists" ||
		symbol == "hstore_defined" ||
		symbol == "hstore_exists_all" ||
		symbol == "hstore_exists_any" ||
		symbol == "hstore_contains" ||
		symbol == "hstore_contained" ||
		symbol == "hstore_akeys" ||
		symbol == "hstore_avals" ||
		symbol == "hstore_concat" ||
		symbol == "hstore_delete" ||
		symbol == "hstore_delete_array" ||
		symbol == "hstore_delete_hstore" ||
		symbol == "hstore_slice_to_hstore" {
		node, err := b.bindSelectedHstoreConstruct(raw, selected, symbol)
		if err == nil && (b.Params.NoParameters || b.Consumer.frozenDefinition) {
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	return nil, false, nil
}

// finishCitextCall finishes a call of an installed citext string, regexp, comparison or pattern
// routine; for the other citext routines it reports handled false.
func (b *Binder) finishCitextCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, bool, error) {
	symbol, err := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
	if err != nil {
		return nil, true, err
	}
	if extension.CitextStringName(symbol) {
		node, err := b.bindSelectedCitextString(raw, selected, symbol)
		if err == nil && freezeSyntax {
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if extension.CitextRegexpName(symbol) {
		node, err := b.bindSelectedCitextRegexp(raw, selected, symbol)
		if err == nil && freezeSyntax {
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if extension.CitextComparisonName(symbol) {
		node, err := b.bindSelectedCitextComparison(raw, selected, symbol)
		if err == nil && freezeSyntax {
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	if extension.CitextPatternName(symbol) {
		node, err := b.bindSelectedCitextPattern(raw, selected, symbol)
		if err == nil && freezeSyntax {
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	return nil, false, nil
}

// finishHstoreComparisonCall finishes a call of an installed hstore comparison routine; for the
// other hstore routines it reports handled false.
func (b *Binder) finishHstoreComparisonCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, bool, error) {
	symbol, err := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
	if err != nil {
		return nil, true, err
	}
	if extension.HstoreComparisonName(symbol) {
		node, err := b.bindSelectedHstoreComparison(raw, selected, symbol)
		if err == nil && freezeSyntax {
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	return nil, false, nil
}

// finishBtreeGinCall finishes a call of the installed btree_gin enum comparison routine.
func (b *Binder) finishBtreeGinCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	freezeSyntax bool,
) (expr.Expr, error) {
	node, err := b.bindSelectedGinEnumComparison(raw, selected)
	if err == nil && freezeSyntax {
		frozen := raw
		frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, "gin_enum_cmp"
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	return node, err
}

// finishCubeCall finishes a call of an installed cube comparison routine; for the other cube
// routines it checks the written call syntax and reports handled false.
func (b *Binder) finishCubeCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, bool, error) {
	symbol, err := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
	if err != nil {
		return nil, true, err
	}
	if extension.CubeComparisonName(symbol) {
		node, err := b.bindSelectedCubeComparison(raw, selected, symbol)
		if err == nil && freezeSyntax {
			// Scalar comparison lowering owns the same checked source
			// occurrence, including aggregate-shaped written identifiers.
			frozen := raw
			frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
			if b.Stored.Syntax == nil {
				b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
			}
			b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
		}
		return node, true, err
	}
	// Diagnose the written name before the selected gateway qualifies it.
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, true, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, true, err
	}
	return nil, false, nil
}

// finishRefintCall finishes a call of an installed refint trigger routine.
func (b *Binder) finishRefintCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, error) {
	symbol, err := extension.ProcedureSymbol(selected.auth.ReadCatalog(), d)
	if err != nil {
		return nil, err
	}
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	ref := b.Host.CatalogOwner().Domain.Ref(selected.auth.ReadCatalog().Epoch(), d.Address())
	b.dependency(ref, d.Revision())
	info := b.Info(b.Type(2279).Usage(), raw.Pos, selected.properties)
	info.RoutineReference = d
	if freezeSyntax {
		frozen := raw
		frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	return functions.TriggerBuiltin{Info: info, Name: symbol}, nil
}

// finishSQLRoutineCall finishes a call of a SQL-language routine: its result usage, frozen written
// syntax, compacted OUT arguments and inserted defaults.
func (b *Binder) finishSQLRoutineCall(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	d *catalog.Procedure,
	freezeSyntax bool,
) (expr.Expr, error) {
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	if raw.Star {
		name := catalog.ObjectNameText(raw.Name)
		return nil, expr.ErrorAt("42809", name+"(*) specified, but "+name+" is not an aggregate function", raw.Pos)
	}
	ref := b.Host.CatalogOwner().Domain.Ref(selected.auth.ReadCatalog().Epoch(), d.Address())
	b.dependency(ref, d.Revision())
	resultUsage := d.RoutineDefinition().Result
	if selected.Signature.Result.Type != nil {
		resultUsage = selected.Signature.Result
	}
	if !d.RoutineDefinition().DerivedResult() && selected.Signature.Result.Type != nil {
		id := d.RoutineDefinition().Result.Type.ID()
		typ := resultUsage.Type
		if id == sqltype.AnyEnum && !typ.BaseType().IsEnum() {
			return nil, sqlstate.New("42804", "type matched to anyenum is not an enum type: "+typ.DiagnosticName())
		}
		if (id == sqltype.AnyNonArray || id == sqltype.AnyCompatibleNonArray) && typ.BaseType().IsArray() {
			return nil, sqlstate.New("42804", "type matched to "+d.RoutineDefinition().Result.Type.Name()+" is an array type: "+typ.DiagnosticName())
		}
	}
	// The catalog RECORD identity is declaration-only. Give this call its
	// own deferred transport, without inventing a result tuple or changing
	// the published declaration. Same-OID foreign descriptors are not grants.
	if resultUsage.Type.ID() == sqltype.Record && !resultUsage.Type.IsComposite() {
		if !resultUsage.Type.IsDeferredRecord() {
			owned, ok := selected.auth.ReadCatalog().LookupType(2249)
			if !ok || owned != resultUsage.Type {
				return nil, fmt.Errorf("SQL routine call has a foreign record declaration")
			}
		}
		resultUsage = sqltype.DeferredRecord().Usage()
		if selected.Signature.Result.Type == nil {
			selected.Signature = proc.InvocationSignature{Inputs: d.RoutineDefinition().Inputs}
		}
		selected.Signature.Result = resultUsage
	}
	info := b.Info(resultUsage, raw.Pos, selected.properties)
	info.RoutineReference = d
	if freezeSyntax {
		namespace, ok := b.authorityNamespace(selected.auth, d.Namespace())
		if !ok {
			return nil, fmt.Errorf("missing SQL routine namespace")
		}
		frozen := parser.FunctionExpr{
			Name: parser.ObjectName{Parts: []parser.Identifier{{Text: namespace.Name()}, {Text: d.Name()}}},
			Args: raw.Args, ArgNames: raw.ArgNames, Variadic: raw.Variadic, Pos: raw.Pos, StoredSQLRoutine: true, ProcedureCall: raw.ProcedureCall,
		}
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	args := selected.args
	assembly := selected.InputMap
	writtenCount := len(raw.Args)
	argNames := raw.ArgNames
	if raw.ProcedureCall && b.PL != nil {
		b.capturePLCallOutputs(selected)
	}
	if raw.ProcedureCall && len(d.RoutineDefinition().OutputFormals) != 0 {
		// Analysis has coerced every position. Compact only the private
		// winning arguments; OUT nodes never become executable/fold children.
		remap := make([]int, len(args))
		for _, source := range assembly {
			if source.Start >= 0 {
				for i := source.Start; i < source.Start+source.Count; i++ {
					remap[i] = 1
				}
			}
		}
		// CallStmt selects its analyzed OUT expressions even though they
		// must never become execution/fold children. Retain only their
		// scalar projection before the private argument slice is compacted.
		var outputFrames [16]uint32
		outputs := StatementJumble{hash: 14695981039346656037, frames: outputFrames[:0]}
		for i, arg := range args {
			if remap[i] == 0 {
				outputs.expression(arg)
			}
		}
		b.callOutputJumble = &statementCallJumble{
			hash:       outputs.hash,
			locations:  outputs.Locations,
			lists:      outputs.Lists,
			parameters: outputs.parameterLocations,
			highest:    outputs.HighestParameter,
		}
		count := 0
		var names []parser.Identifier
		if len(argNames) != 0 {
			names = make([]parser.Identifier, 0, len(args))
		}
		for i, arg := range args {
			if remap[i] == 0 {
				continue
			}
			remap[i] = count
			args[count] = arg
			if names != nil {
				names = append(names, argNames[i])
			}
			count++
		}
		for i, source := range assembly {
			if source.Start >= 0 {
				assembly[i].Start = remap[source.Start]
			}
		}
		clear(args[count:])
		args, writtenCount, argNames = args[:count:count], count, names
		info.Property = expr.Properties{Volatility: d.Volatility}
		for _, arg := range args {
			info.Property = expr.MergeProperties(info.Property, arg.Properties())
		}
	}
	var defaults plan.RoutineDefaultCaptures
	for slot, source := range assembly {
		if source.Start >= 0 {
			continue
		}
		if d.SQLDefaults == nil {
			return nil, fmt.Errorf("missing selected routine default")
		}
		node, ok := d.SQLDefaults.Default(slot)
		if !ok {
			return nil, fmt.Errorf("missing selected routine default slot")
		}
		declared := d.SQLDefaults.Dependencies()
		if selected.Signature.Inputs != nil && node.ResultUsage() != selected.Signature.Inputs[slot] {
			var captures []catalog.ExpressionDependency
			var err error
			node, captures, err = b.CoerceRoutineDefault(node, selected.Signature.Inputs[slot])
			if err != nil {
				return nil, err
			}
			defaults.Add(slot, declared, captures)
		}
		assembly[slot] = plan.RoutineInput{Start: len(args), Count: 1}
		args = append(args, node)
		for _, dependency := range declared {
			purpose := dependency.Purpose
			if dependency.Ref.Address.ClassID == ids.RelationClassID && dependency.Ref.Address.SubID != 0 {
				// The declaration owns this written column; the caller
				// borrows its stamp only to execute the omitted argument.
				purpose = b.derivedColumnPurpose(purpose)
			}
			b.captureDependency(dependency.Ref, dependency.Revision, purpose)
		}
		info.Property = expr.MergeProperties(info.Property, node.Properties())
	}
	if d.RoutineDefinition().ReturnsSet {
		if err := b.AdmitSetReturning(raw.Pos); err != nil {
			return nil, err
		}
	}
	signature := selected.Signature
	if signature.Result.Type == nil {
		signature = proc.InvocationSignature{Inputs: d.RoutineDefinition().Inputs, Result: resultUsage}
	}
	node := plan.SQLRoutineExpr{
		Info:            info,
		Procedure:       d,
		Ref:             ref,
		Args:            args,
		WrittenCount:    writtenCount,
		ArgNames:        argNames,
		Variadic:        raw.Variadic,
		InputMap:        assembly,
		Signature:       signature,
		DefaultCaptures: defaults,
	}
	node, err := node.Collate(b.CollatedInfo)
	if err != nil {
		return nil, err
	}
	return node.AssembleArguments()
}

// Only supplemental written replay values acquire the constructor-only winner
// restriction. Incumbent stored/default/SQL/PL recipes keep their own authority,
// even when evaluated while the enclosing INSERT carries replay authority.
func (b *Binder) replayConstructorCall(raw parser.FunctionExpr) bool {
	if b.Consumer.frozenDefinition || b.Consumer.DefaultConsumer || b.Consumer.CheckConsumer || b.Params.ClosedRoutineFormals || b.PL != nil {
		return false
	}
	return b.Host.ReplayConstructorCall(raw)
}
