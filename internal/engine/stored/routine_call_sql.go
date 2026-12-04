package stored

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

// Hidden default children are traversed for validation/dependency recording but
// never masquerade as written actuals in portable SQL.
func routineCallSQL(n plan.SQLRoutineExpr, name string, identifier func(string) string, render func(int, expr.Expr) (string, error)) (string, error) {
	if err := n.ValidateArguments(n.Args); err != nil {
		return "", err
	}
	parts := make([]string, n.WrittenCount)
	for i, arg := range n.Args {
		text, err := render(i, arg)
		if err != nil {
			return "", err
		}
		if i >= n.WrittenCount {
			continue
		}
		if len(n.ArgNames) > i && n.ArgNames[i].Text != "" {
			text = identifier(n.ArgNames[i].Text) + " => " + text
		}
		if n.Variadic && i == n.WrittenCount-1 {
			text = "VARIADIC " + text
		}
		parts[i] = text
	}
	return name + "(" + strings.Join(parts, ", ") + ")", nil
}

type routineDefaultScope struct {
	dependencies []catalog.ExpressionDependency
	added        []catalog.ExpressionDependency
	seen         []catalog.ExpressionDependency
}

func (r ScalarRenderer) routineArgumentSQL(ctx context.Context, view catalog.Read, n plan.SQLRoutineExpr, child int, arg expr.Expr) (string, error) {
	if child < n.WrittenCount || r.DomainValue == nil && !r.checkDefaultScopes {
		return r.SQL(ctx, view, arg)
	}
	slot := n.ChildSlots[child]
	declared := n.Procedure.SQLDefaults.Dependencies()
	dependencies := n.DefaultDependencies(slot)
	if len(dependencies) < len(declared) || !slices.Equal(declared, dependencies[:len(declared)]) {
		return "", fmt.Errorf("stuntgres: mismatched stored routine default manifest")
	}
	scope := routineDefaultScope{dependencies: dependencies, added: dependencies[len(declared):]}
	r.defaultScope = &scope
	text, err := r.SQL(ctx, view, arg)
	if err != nil {
		return "", err
	}
	if len(scope.seen) != len(scope.added) {
		return "", fmt.Errorf("stuntgres: unused stored routine default capture")
	}
	return text, nil
}
