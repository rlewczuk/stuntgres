package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func (b *Binder) bindOutput(raw parser.Expr, contextual bool) (expr.Expr, error) {
	if contextual {
		if v, ok := raw.(parser.LiteralExpr); ok && (v.Value.Kind == parser.StringValue || v.Value.Kind == parser.NullValue) {
			return plan.UnknownOutput{Info: expr.Info{Pos: raw.SourcePosition()}, Raw: raw}, nil
		}
	}
	return b.Bind(raw, ExpressionPolicy{Context: ProjectionContext})
}

// BindSelect is shared by public SELECT, set operands and INSERT producers.
// Contextual outputs defer unknown fallback until their consuming boundary.
func (b *Binder) BindSelect(s *parser.Select, contextual bool) (*plan.Query, error) {
	return b.bindSelectScoped(s, contextual, false)
}
func (b *Binder) bindSelectScoped(s *parser.Select, contextual, disallowParent bool) (query *plan.Query, failure error) {
	entry, scanStart := b.cte.analysisDepth == 0, b.cte.scanOrdinal
	defer func() {
		if entry && failure == nil && query != nil && b.cte.scanOrdinal != scanStart {
			b.cte.executables = append(b.cte.executables, query)
		}
	}()
	if s.Into != nil {
		return nil, sqlstate.NewAt("42601", "SELECT ... INTO is not allowed here", s.Into.Parts[0].Pos.Character)
	}
	if b.Query.lockAdmission == nil || b.Query.lockAdmission.Queries == nil {
		admission, _, _, err := NewLockAdmission(s, b.Host.LookupNamedRelation)
		if err != nil {
			return nil, err
		}
		b.Query.lockAdmission = &admission
	}
	restore := b.EnterQuery(disallowParent)
	defer restore()
	defer func() {
		if failure == nil && query != nil && (b.Params.NoParameters || b.Consumer.frozenDefinition) {
			b.NormalizeStoredQuerySyntax(s)
		}
	}()
	oldCTEs := len(b.cte.bindings)
	defer func() { b.cte.bindings = b.cte.bindings[:oldCTEs] }()
	definitions, err := b.bindCTEDefinitions(s.With, s.WithRecursive)
	if err != nil {
		return nil, err
	}
	defer func() {
		if failure != nil || query == nil || len(definitions) == 0 {
			return
		}
		project := query.Root.(*plan.ProjectNode)
		project.CTEOwner = !parser.HasModifyingCTE(s)
		if parser.HasModifyingCTE(s) {
			b.cte.statementCTEs = definitions
		}
		for _, definition := range definitions {
			if definition.Query != nil {
				project.AnalysisExpressions = append(
					project.AnalysisExpressions,
					plan.SubqueryExpr{Info: b.Info(b.Type(sqltype.Bool).Usage(), definition.Position, expr.Properties{}), QueryPlan: definition.Query, CTEEdge: true},
				)
			}
		}
	}()
	plainDistinct := s.Distinct != nil && len(s.Distinct.On) == 0
	if s.Set != nil {
		if mode := firstSetRowClause(s); mode != "" {
			return nil, sqlstate.New("0A000", mode+" is not allowed with UNION/INTERSECT/EXCEPT")
		}
		if mode := b.Query.inheritedDerivedSetMode(s); mode != "" {
			return nil, sqlstate.New("0A000", mode+" is not allowed with UNION/INTERSECT/EXCEPT")
		}
		return b.bindSet(s, definitions)
	}
	if len(s.Locking) != 0 {
		b.Query.rowDiagnosticMode = RowLockMode(string(s.Locking[0].Mode))
	}
	if disallowParent {
		selected, _ := RowLockTargets(
			s.From,
			[]parser.RowLockClause{{Mode: parser.RowLockClauseModeKeyShare}},
			b.Query.lockAdmission.VirtualCTE,
			b.Query.lockAdmission.NamedRelations,
		)
		index := 0
		_ = parser.VisitQuerySources(&parser.Select{From: s.From}, nil, func(table *parser.TableReference, _ *parser.Select) error {
			if index < len(selected) && selected[index].Mode != 0 {
				b.Query.rowDiagnosticMode = plan.StrongerQueryRowMode(b.Query.rowDiagnosticMode, RowLockDiagnostic(b.Query.lockAdmission.TableMark(table)))
			}
			index++
			return nil
		})
	}
	if s.Values != nil {
		query, err := b.bindValues(s.Values, false, !disallowParent && b.stringFromContext(), false, s, definitions)
		if err != nil {
			return nil, err
		}
		// VALUES cell analysis precedes row-lock legality; retain the wrapper
		// through INSERT and derived conversion so this owner sees every clause.
		if len(s.Locking) != 0 {
			return nil, sqlstate.New("0A000", string(s.Locking[0].Mode)+" cannot be applied to VALUES")
		}
		project := query.Root.(*plan.ProjectNode)
		project.Frame, project.Syntax = b.Query.FrameID(), s
		return query, err
	}
	r := selectBindRun{
		b: b, s: s, contextual: contextual, plainDistinct: plainDistinct, definitions: definitions,
	}
	if err := r.bindFromAndTargets(); err != nil {
		return nil, err
	}
	if err := r.bindClauses(); err != nil {
		return nil, err
	}
	if err := r.describeResults(); err != nil {
		return nil, err
	}
	if err := r.checkRowLocking(); err != nil {
		return nil, err
	}
	if err := r.lowerGrouping(); err != nil {
		return nil, err
	}
	if err := r.finishPlan(); err != nil {
		return nil, err
	}
	query = r.query()
	if r.release != nil {
		if err := b.publishReleaseSelect(query, r.release, contextual); err != nil {
			return nil, err
		}
	}
	return query, nil
}

func (b *Binder) assignOutput(bound expr.Expr, target catalog.Column) (expr.Expr, error) {
	if raw, ok := bound.(plan.UnknownOutput); ok {
		return b.Bind(raw.Raw, ExpressionPolicy{Context: AssignmentContext, Expected: target.Usage, Mode: sqltype.Assignment})
	}
	if source := bound.ResultUsage().Type; source != nil && source.ID() == sqltype.Record && target.Usage.Type.BaseType().IsComposite() {
		// A projected RECORD output no longer has direct constructor or
		// whole-source conversion authority at the destination boundary.
		return nil, b.rowCoercionError(target.Usage, bound.SourcePosition(), "")
	}
	if p, ok := bound.(plan.ParameterExpr); ok && p.Usage.Type == nil {
		var err error
		bound, err = b.CoerceParameter(p, target.Usage)
		if err != nil {
			return nil, err
		}
	}
	if bound.ResultUsage() == target.Usage {
		return bound, nil
	}
	input, annotations := DomainCoercionInput(bound, target.Usage)
	info, err := StorageCoercionInfo(b.BindingCatalog(), b.Info(target.Usage, bound.SourcePosition(), input.Properties()), input)
	if err != nil {
		return nil, err
	}
	if selected, handled, selectionErr := b.declaredCoercion(input, info.Usage, sqltype.Assignment, input.SourcePosition(), nil); handled {
		if selectionErr != nil {
			d := expr.ErrorAt(
				"42804",
				fmt.Sprintf(
					`column "%s" is of type %s but expression is of type %s`,
					target.Name,
					b.DiagnosticTypeName(target.Usage.Type),
					b.DiagnosticTypeName(bound.ResultUsage().Type),
				),
				bound.SourcePosition(),
			).(*sqlstate.Error)
			d.Hint = "You will need to rewrite or cast the expression."
			return nil, d
		}
		return RestoreDomainCastCollations(annotations, selected), nil
	}
	coercionPlan, err := sqltype.PlanCoercion(input.ResultUsage(), info.Usage, sqltype.Assignment)
	if err != nil {
		d := expr.ErrorAt(
			"42804",
			fmt.Sprintf(
				`column "%s" is of type %s but expression is of type %s`,
				target.Name,
				b.DiagnosticTypeName(target.Usage.Type),
				b.DiagnosticTypeName(bound.ResultUsage().Type),
			),
			bound.SourcePosition(),
		)
		d.(*sqlstate.Error).Hint = "You will need to rewrite or cast the expression."
		return nil, d
	}
	if coercionPlan.RequiresCatalogOutput() {
		b.Prepared.RegclassConcat = true
	}
	info.Property = CoercionProperties(input, coercionPlan)
	bound = RestoreDomainCastCollations(annotations, plan.CoercionExpr{Info: info, Child: input, Plan: coercionPlan, Mode: sqltype.Assignment})
	return StorageDestination(bound, target.Usage, info.Pos)
}

// rewriteOrderedSetDirect rewrites an ordered-set aggregate's direct
// arguments over the group keys.
func (b *Binder) rewriteOrderedSetDirect(expr expr.Expr, keys []expr.Expr) (expr.Expr, error) {
	direct, err := b.RewriteGroup(expr, keys)
	if d, ok := err.(*sqlstate.Error); ok && d.Code == "42803" {
		copy := *d
		copy.Detail = "Direct arguments of an ordered-set aggregate must use only grouped columns."
		return nil, &copy
	}
	return direct, err
}
