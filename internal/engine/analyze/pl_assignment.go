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

// PLAssignment describes one invocation's semantic datum, not necessarily the
// whole lexical slot. A leading record field is published by the engine after
// the SELECT has accepted its cardinality.
type PLAssignment struct {
	Usage   sqltype.Usage
	Current sqltype.Value
	Steps   []parser.TargetStep
	Name    string
	Pos     parser.Position
	Raw     parser.Expr
}

// PLAssignment binds a detached value to a scalar destination. An absent
// value has no source type and only undergoes target enforcement.
func (b *Binder) PLAssignment(value sqltype.Value, target sqltype.Usage) (expr.Expr, error) {
	var node expr.Expr
	if value.Type() != nil {
		node = plan.PLLocalExpr{Info: b.Info(value.Type().Usage(), parser.Position{}, expr.Properties{ParameterDependent: true}), Value: value}
	}
	return b.plAssignmentConversion(node, target)
}

func (b *Binder) plAssignment(node expr.Expr, target sqltype.Usage) (expr.Expr, bool, error) {
	if err := b.CaptureTypeDiagnosticInput(target.Type); err != nil {
		return nil, false, err
	}
	if node == nil {
		// Lower absence at the reached destination. Do not select a catalog
		// cast for the synthesized base NULL, even for target typmod sizing.
		base := target.BaseUsage()
		node = plan.PLLocalExpr{Info: b.Info(base, parser.Position{}, expr.Properties{}), Value: sqltype.Null(base.Type)}
	} else if selected, handled, err := b.declaredCoercionFor(node, target, sqltype.Assignment, parser.Position{}, nil, true); handled {
		return selected, true, err
	}
	conversion, selected, err := planPLAssignmentCoercion(node.ResultUsage(), target)
	if !selected {
		return nil, false, err
	}
	return plan.CoercionExpr{
		Info:  b.Info(target, parser.Position{}, CoercionProperties(node, conversion)),
		Child: node,
		Plan:  conversion,
		Mode:  sqltype.Assignment,
	}, true, nil
}

// Only the pure planner's incompatible-path result denotes absence. Errors
// from catalog lookup, cast binding or executing a plan are not misses.
func planPLAssignmentCoercion(source, target sqltype.Usage) (sqltype.CoercionPlan, bool, error) {
	conversion, err := sqltype.PlanCoercion(source, target, sqltype.Assignment)
	if d, ok := err.(*sqlstate.Error); ok && d.Code == "42804" {
		return conversion, false, nil
	}
	return conversion, err == nil, err
}

func (b *Binder) plArrayCoercion(view catalog.Read, child expr.Expr, target, from, to sqltype.Usage, pos parser.Position) (expr.Expr, bool, error) {
	const mode = sqltype.Assignment
	if !from.Valid() || !to.Valid() {
		return nil, true, fmt.Errorf("invalid coercion usage")
	}
	baseFrom, baseTo := from.BaseUsage(), to.BaseUsage()
	declared, eligible, err := catalog.LookupCoercion(view, baseFrom, baseTo, mode)
	b.observeCoercion(view, baseFrom, baseTo, declared, err)
	if err != nil {
		return nil, true, err
	}
	if declared == nil {
		// If generic coercion is viable, retain the ordinary array plan.
		// An ineligible declaration skips this probe and permits PL I/O.
		if _, viable, err := planPLAssignmentCoercion(from, to); viable || err != nil {
			return nil, err != nil, err
		}
	}

	leaf := plan.ArrayCastElementExpr{Info: b.Info(from, pos, expr.Properties{})}
	var element expr.Expr
	var context string
	if eligible {
		element, err = b.CoerceSelected(leaf, to, mode, pos, nil)
		context = declared.Context
	} else {
		if err := b.CaptureTypeDiagnosticInput(to.Type); err != nil {
			return nil, true, err
		}
		element, err = b.plIOCoercion(leaf, to)
	}
	if err != nil {
		return nil, true, err
	}
	info := b.Info(target, pos, expr.MergeProperties(child.Properties(), element.Properties()))
	return plan.ArrayCastExpr{Info: info, Child: child, Element: element, Mode: mode, Context: context}, true, nil
}

// PLAssignmentExpression retains the bound child's dependence and coercion
// selection. IO is selected only for an absent assignment path, never retried
// after executing a selected cast.
func (b *Binder) PLAssignmentExpression(child expr.Expr, target sqltype.Usage) (expr.Expr, error) {
	node, err := b.plAssignmentConversion(child, target)
	if err != nil {
		return nil, err
	}
	return plan.PLAssignmentExpr{Info: expr.InfoOf(node), Child: node}, nil
}

func (b *Binder) plAssignmentConversion(child expr.Expr, target sqltype.Usage) (expr.Expr, error) {
	node, selected, err := b.plAssignment(child, target)
	if err != nil {
		return nil, err
	}
	if !selected {
		return b.plIOCoercion(child, target)
	}
	return node, nil
}

func (b *Binder) plIOCoercion(child expr.Expr, target sqltype.Usage) (expr.Expr, error) {
	base := target.BaseUsage()
	info, err := b.coercionInfo(b.Info(base, child.SourcePosition(), child.Properties()), child)
	if err != nil {
		return nil, err
	}
	conversion, err := plan.NewDatumCast(info, child, "i", sqltype.Assignment)
	if err != nil {
		return nil, err
	}
	node := plan.PLIOCoercionExpr{DatumCastExpr: conversion}
	if base != target {
		return b.CoerceSelected(node, target, sqltype.Assignment, child.SourcePosition(), nil)
	}
	return node, nil
}

func (b *Binder) bindPLAssignmentProjection(child expr.Expr) (expr.Expr, error) {
	return b.PLAssignmentTargetExpression(child, b.plAssignmentDatum)
}

// PLAssignmentTargetExpression binds one reached semantic datum without
// publishing activation state. A nil child denotes a missing detached input.
func (b *Binder) PLAssignmentTargetExpression(child expr.Expr, assignment *PLAssignment) (expr.Expr, error) {
	if len(assignment.Steps) == 0 {
		return b.PLAssignmentExpression(child, assignment.Usage)
	}
	if err := b.CaptureTypeDiagnosticInput(assignment.Usage.Type); err != nil {
		return nil, err
	}
	target, err := b.BindAssignmentTarget(catalog.Column{Name: assignment.Name, Usage: assignment.Usage}, assignment.Steps, assignment.Pos)
	if err != nil {
		return nil, err
	}
	child, err = b.plAssignmentConversion(child, target.Destination)
	if err != nil {
		return nil, err
	}
	current := plan.PLLocalExpr{
		Info:   b.Info(assignment.Usage, assignment.Pos, expr.Properties{ParameterDependent: true}),
		Value:  assignment.Current,
		Source: plan.PLLocalSource{Kind: plan.PLAssignmentSource},
	}
	properties := expr.MergeProperties(current.Properties(), child.Properties())
	for node := target; node != nil; node = node.Next {
		node.DomainErrorOrigin = true
		for _, bound := range node.Node.Subscripts {
			for _, expression := range [2]expr.Expr{bound.Upper, bound.Lower} {
				if expression != nil {
					properties = expr.MergeProperties(properties, expression.Properties())
				}
			}
		}
	}
	node := plan.PLAssignmentTargetExpr{
		Info:          b.Info(assignment.Usage, assignment.Pos, properties),
		Current:       current,
		Child:         child,
		Target:        target,
		SetProjection: b.Clause.QueryHasTargetSet,
	}
	return plan.PLAssignmentExpr{Info: expr.InfoOf(node), Child: node}, nil
}
