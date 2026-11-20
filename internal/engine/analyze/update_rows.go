package analyze

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Analyze sources in original SET order, before the shared destination pass.
// Constructors are expanded once, then their members use destination contexts;
// SELECT outputs retain their independently analyzed types and origins.
func prepareUpdateAssignments(b *Binding, binder *Binder, raw []parser.UpdateAssignment, u *UpdateBinding) ([]parser.UpdateAssignment, error) {
	width := 0
	grouped := false
	for _, a := range raw {
		if len(a.Targets) == 0 {
			width++
		} else {
			width += len(a.Targets)
			grouped = true
		}
	}
	assignments := raw
	if !grouped && u.Assignments == nil {
		u.Assignments = make([]expr.Expr, len(raw))
	}
	if grouped {
		assignments = make([]parser.UpdateAssignment, 0, width)
		u.Assignments = make([]expr.Expr, 0, width)
		u.Origins = make([]parser.Position, 0, width)
	}
	appendMember := func(a parser.UpdateAssignment, node expr.Expr, origin parser.Position) error {
		bound, err := bindUpdateAssignmentSource(b, binder, a, node, u, len(assignments), width)
		if err != nil {
			return err
		}
		if grouped {
			assignments = append(assignments, a)
			u.Assignments = append(u.Assignments, bound)
			u.Origins = append(u.Origins, origin)
		}
		return nil
	}
	for i, a := range raw {
		if len(a.Targets) == 0 {
			if grouped {
				if err := appendMember(a, nil, parser.ExpressionStart(a.Value)); err != nil {
					return nil, err
				}
			} else {
				bound, err := bindUpdateAssignmentSource(b, binder, a, nil, u, i, width)
				if err != nil {
					return nil, err
				}
				u.Assignments[i] = bound
			}
			continue
		}
		start := len(assignments)
		switch source := a.Value.(type) {
		case parser.RowExpr:
			list, err := binder.expandRawList(source.Fields)
			if err != nil {
				return nil, err
			}
			if len(list.raw) != len(a.Targets) {
				return nil, updateRowWidthError(source.Pos)
			}
			for j, target := range a.Targets {
				member := parser.UpdateAssignment{Target: parser.Identifier{Text: target.Name, Pos: target.Pos}, Steps: target.Steps, Value: list.raw[j]}
				var bound expr.Expr
				if list.nodes != nil {
					bound = list.nodes[j]
				}
				if err := appendMember(member, bound, parser.ExpressionStart(member.Value)); err != nil {
					return nil, err
				}
			}
		case parser.SubqueryExpr:
			if source.Kind != parser.SubqueryScalar {
				return nil, expr.ErrorAt("0A000", "source for a multiple-column UPDATE item must be a sub-SELECT or ROW() expression", source.Pos)
			}
			binder.Query.subqueryDemand = true
			query, err := binder.BindSelect(source.Query, false)
			if err != nil {
				return nil, err
			}
			project := query.Root.(*plan.ProjectNode)
			if len(project.Schema()) != len(a.Targets) {
				return nil, updateRowWidthError(source.Pos)
			}
			properties := QueryDemandProperties(project, false)
			properties.StageDependent = true
			for j, target := range a.Targets {
				origin := project.Expressions[j].SourcePosition()
				info := binder.Info(project.Schema()[j].Usage, origin, properties)
				var node expr.Expr = plan.UpdateOutputExpr{Info: info, Index: j, Group: start}
				if j == 0 {
					node = plan.SubqueryExpr{Info: info, Kind: parser.SubqueryScalar, QueryPlan: query, UpdateWidth: len(a.Targets)}
				}
				member := parser.UpdateAssignment{Target: parser.Identifier{Text: target.Name, Pos: target.Pos}, Steps: target.Steps, Value: a.Value}
				if err := appendMember(member, node, origin); err != nil {
					return nil, err
				}
			}
			u.Groups = append(u.Groups, AssignmentGroup{Start: start, Width: len(a.Targets)})
			u.OutputWidth = max(u.OutputWidth, len(a.Targets))
		default:
			return nil, expr.ErrorAt("0A000", "source for a multiple-column UPDATE item must be a sub-SELECT or ROW() expression", parser.ExpressionStart(a.Value))
		}
	}
	return assignments, nil
}

func updateRowWidthError(pos parser.Position) error {
	return expr.ErrorAt("42601", "number of columns does not match number of values", pos)
}

func bindUpdateAssignmentSource(b *Binding, binder *Binder, a parser.UpdateAssignment, bound expr.Expr, u *UpdateBinding, index, width int) (expr.Expr, error) {
	if len(a.Steps) != 0 {
		if _, requested := a.Value.(parser.DefaultExpr); requested {
			return nil, expr.ErrorAt("0A000", "cannot set an array element to DEFAULT", a.Target.Pos)
		}
	}
	if slot, exists := b.Relation.Index[a.Target.Text]; exists {
		if _, generated := b.Relation.ColumnMeta.Generations[b.Relation.Attributes[slot]]; generated {
			if _, requested := a.Value.(parser.DefaultExpr); !requested {
				return nil, GenerationWriteError(a.Target.Text, true)
			}
			return nil, nil
		}
	}
	if _, requested := a.Value.(parser.DefaultExpr); requested {
		slot, ok := b.Relation.Index[a.Target.Text]
		if !ok || b.Relation.RelationKind == catalog.ViewRelation && !b.Relation.Columns[slot].Usage.Type.IsDomain() {
			return nil, nil
		}
		node, origin := ColumnDefault(binder.BindingCatalog(), b.Relation, slot)
		if _, identity := b.Relation.ColumnMeta.Identities[b.Relation.Attributes[slot]]; identity {
			view := binder.BindingCatalog()
			node = identityDefault(view.CatalogOwner(), view, b.Relation, slot)
		}
		if node == nil {
			usage := b.Relation.Columns[slot].Usage
			if usage.Type.IsDomain() {
				node = DomainNullInputExpression(usage)
			} else {
				node = plan.LiteralExpr{Info: expr.Info{Usage: usage, Pos: a.Value.SourcePosition()}, Value: sqltype.Null(usage.Type)}
			}
		}
		if u.DefaultOrigins == nil {
			u.DefaultOrigins = make([]DefaultOrigin, width)
		}
		origin.Requested = true
		u.DefaultOrigins[index] = origin
		return node, nil
	}
	if bound != nil {
		return bound, nil
	}
	expected := sqltype.Usage{}
	if slot, ok := b.Relation.Index[a.Target.Text]; ok {
		expected = b.Relation.Columns[slot].Usage
		if len(a.Steps) != 0 {
			expected = TargetUsage(expected, a.Steps, binder.Type(sqltype.Text))
		}
	}
	return binder.Bind(a.Value, ExpressionPolicy{Context: ProjectionContext, Expected: expected, Mode: sqltype.Assignment})
}
