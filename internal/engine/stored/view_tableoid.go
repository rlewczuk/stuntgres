package stored

import (
	"fmt"
	"slices"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
)

// The source occurrence belongs to the captured lexical frame. It is never an
// ordinary output slot, including for zero-column relations and outer joins.
func (v *View) systemAttributeSource(read catalog.Read, column analyze.ViewColumn) (*plan.SourceNode, error) {
	if catalog.SystemAttributeName(column.SystemAttribute) == "" ||
		column.Scope != 1 ||
		column.Frame == 0 ||
		column.Occurrence < 0 ||
		column.Slot != 0 ||
		column.RuleSide != 0 ||
		column.RuleRef != (ids.ObjectRef{}) ||
		column.Owner.Address.SubID != 0 {
		return nil, fmt.Errorf("stuntgres: invalid frozen tableoid coordinates")
	}
	if column.Occurrence == 0 {
		relation, ok := read.Relation(column.Owner.Address)
		if !v.parts.MutationFrame ||
			column.Frame != 1 ||
			!ok ||
			!relation.HasSupportedAttribute(column.SystemAttribute) ||
			!ViewReferenceValid(read, nil, column.Owner) {
			return nil, fmt.Errorf("stuntgres: invalid frozen mutation system attribute")
		}
		return nil, nil
	}
	if column.SystemOld || column.SystemAbsent || column.SystemMerge || column.SystemSide != 0 {
		return nil, fmt.Errorf("stuntgres: source system attribute has a mutation side")
	}
	owner := v.parts.Frames[column.Frame]
	if owner == nil {
		return nil, fmt.Errorf("stuntgres: missing frozen tableoid frame")
	}
	source := viewSourceAt(analyze.ViewFromRoot(owner), column.Occurrence-1)
	if source == nil || source.Occurrence >= len(v.parts.Sources) || source.Ref != column.Owner {
		return nil, fmt.Errorf("stuntgres: mismatched frozen tableoid occurrence")
	}
	leaf := v.parts.Sources[source.Occurrence]
	relation, ok := read.Relation(column.Owner.Address)
	var consumer *catalog.Relation
	if v.parts.Consumer != (ids.ObjectAddress{}) {
		consumer, _ = read.Relation(v.parts.Consumer)
	}
	if !ok ||
		leaf.Ref != column.Owner ||
		!leaf.SystemAttributeRead ||
		!slices.Contains(leaf.SystemColumns, column.SystemAttribute) ||
		!relation.HasSystemAttributes() ||
		!ViewReferenceValid(read, consumer, column.Owner) {
		return nil, fmt.Errorf("stuntgres: invalid frozen tableoid owner")
	}
	return source, nil
}

func (v *viewLiteralValidator) validateSystemAttributeOccurrence(path analyze.ViewLiteralPath, pos parser.Position) error {
	column := v.parts.Capture.Columns[path]
	if _, err := v.systemAttributeSource(v.read, column); err != nil {
		return err
	}
	found := false
	matches := func(n plan.SystemAttributeExpr) bool {
		_, typeID := catalog.SystemAttribute(catalog.SystemAttributeName(column.SystemAttribute))
		return n.SubID == column.SystemAttribute &&
			n.Old == column.SystemOld &&
			n.Absent == column.SystemAbsent &&
			n.Merge == column.SystemMerge &&
			n.Side == column.SystemSide &&
			n.Owner == column.Owner &&
			n.Scope == column.Scope &&
			n.Frame == column.Frame &&
			n.QueryOccurrence == column.Occurrence &&
			n.ResultUsage().Type.ID() == typeID
	}
	var grouped func(plan.Node, int) bool
	grouped = func(root plan.Node, slot int) bool {
		if root == nil {
			return false
		}
		if project, ok := root.(*plan.ProjectNode); ok && project.Frame != column.Frame {
			return false
		}
		if aggregate, ok := root.(*plan.AggregateNode); ok {
			var bound expr.Expr
			if slot >= 0 && slot < len(aggregate.Keys) {
				bound = aggregate.Keys[slot]
			} else if dependent := slot - aggregate.DependentStart(); dependent >= 0 && dependent < len(aggregate.Dependent) {
				bound = aggregate.Dependent[dependent]
			}
			if n, ok := bound.(plan.SystemAttributeExpr); ok && matches(n) {
				return true
			}
		}
		left, right := plan.QueryInputs(root)
		return grouped(left, slot) || grouped(right, slot)
	}
	plan.VisitCTEQuery(v.parts.Query.Root, func(plan.Node) {}, func(bound expr.Expr) {
		plan.WalkExpression(bound, func(node expr.Expr) {
			if n, ok := node.(plan.SystemAttributeExpr); ok && n.SourcePosition() == pos && matches(n) {
				found = true
			}
			if n, ok := node.(plan.GroupExpr); ok && n.Frame == column.Frame && n.SourcePosition() == pos && grouped(v.parts.Frames[column.Frame], n.Slot) {
				found = true
			}
		})
	}, true)
	if !found {
		return fmt.Errorf("stuntgres: mismatched frozen tableoid scalar capture")
	}
	return nil
}

func (v *QueryRenderer) setSourceQualifier(node plan.Node, qualifier string) {
	source, ok := node.(*plan.SourceNode)
	if !ok || source.Occurrence < 0 || source.Occurrence >= len(v.parts.Sources) || !v.parts.Sources[source.Occurrence].SystemAttributeRead {
		return
	}
	if v.sourceQualifiers == nil {
		v.sourceQualifiers = make(map[*plan.SourceNode]string)
	}
	v.sourceQualifiers[source] = qualifier
}

func (v *QueryRenderer) systemAttributeSQL(read catalog.Read, column analyze.ViewColumn) (string, error) {
	source, err := v.systemAttributeSource(read, column)
	if err != nil {
		return "", err
	}
	if source == nil {
		relation, ok := read.Relation(column.Owner.Address)
		if !ok || v.rule.action == nil || v.rule.target != column.Owner {
			return "", fmt.Errorf("stuntgres: missing frozen mutation system attribute presentation")
		}
		qualifier := v.rule.action.targetQualifier(relation)
		if v.rule.action.returning && (column.SystemOld || column.SystemAbsent) {
			qualifier = v.rule.action.policy.identifier(v.rule.action.returningAlias(column.SystemOld))
		}
		return qualifier + "." + catalog.SystemAttributeName(column.SystemAttribute), nil
	}
	qualifier := v.sourceQualifiers[source]
	if qualifier == "" {
		return "", fmt.Errorf("stuntgres: missing frozen tableoid source qualifier")
	}
	return qualifier + "." + catalog.SystemAttributeName(column.SystemAttribute), nil
}

// Function argument captures use the same lexical occurrence as their scalar
// leaves. Publication rejects omitted, substituted or extra identity captures.
func validateTableOIDFunctionCaptures(function *plan.FunctionFromNode) error {
	expected := 0
	for _, capture := range function.Correlations {
		if capture.QueryOccurrence == 0 {
			continue
		}
		if capture.QueryOccurrence < 0 || capture.Frame != function.Frame || capture.Slot != 0 {
			return fmt.Errorf("stuntgres: invalid frozen function identity capture")
		}
		expected++
	}
	actual := 0
	var failure error
	for _, call := range function.Calls {
		analyze.WalkQueryArgumentExpression(call, func(node expr.Expr) {
			system, ok := node.(plan.SystemAttributeExpr)
			if !ok || system.Scope != 1 || system.Frame != function.Frame {
				return
			}
			actual++
			matches := 0
			for _, capture := range function.Correlations {
				if capture.QueryOccurrence == system.QueryOccurrence && capture.Frame == system.Frame && capture.Pos == system.Pos {
					matches++
				}
			}
			if matches != 1 {
				failure = fmt.Errorf("stuntgres: mismatched frozen function identity capture")
			}
		})
	}
	if failure != nil {
		return failure
	}
	if actual != expected || actual != 0 && !function.Correlated {
		return fmt.Errorf("stuntgres: incomplete frozen function identity capture")
	}
	return nil
}
