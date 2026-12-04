package exec

import (
	"reflect"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

// planningExecutionBarrier preserves demanded runtime diagnostics through
// enclosing computational frontiers. Node-local FoldNever alone does not imply
// this transitive barrier: relational providers still preflight their inputs.
// Unlike literal-only eligibility, this does not reject typed parameter inputs.
// Dormant declaration binders have no live host: their installed crypto calls
// remain symbolic, including beneath enclosing casts/arrays/composites. A live
// host supplies planning readiness, never a cached permission or policy decision.
func planningExecutionBarrier(c *Context, node expr.Expr) bool {
	check := newPlanningBarrierCheck(c)
	barrier := false
	plan.WalkExpression(node, func(child expr.Expr) {
		barrier = check.blocks(child) || barrier
	})
	return barrier
}

type planningBarrierCheck struct {
	c                *Context
	dormant, trusted bool
}

func newPlanningBarrierCheck(c *Context) planningBarrierCheck {
	return planningBarrierCheck{c: c, dormant: c.LiveHost() == nil, trusted: sepgsqlTrustedPlanning(c)}
}

func (check planningBarrierCheck) blocks(node expr.Expr) bool {
	if _, ok := node.(expr.ExecutionDemand); ok {
		return true
	}
	if _, crypto := node.(plan.InstalledCryptoExpr); crypto && check.dormant {
		return true
	}
	if call, ok := node.(plan.InstalledBtreeGiSTExpr); ok && check.dormant {
		if p, ok := call.RoutineReference.(*catalog.Procedure); ok && p != nil {
			if read := preparation.DomainCatalog(check.c); read.State() != nil {
				if current, found := read.Procedure(p.Address()); found {
					p = current
				}
			}
			if p.SecurityDefiner || p.Configuration != nil {
				return true
			}
		}
	}
	return check.trusted && sepgsqlHookableExpression(node)
}

// blockedLogicalRights records only known barriers in original RHS occurrences.
// Bound nodes are immutable interface values (not all comparable). A reflect.Value
// key matches the same boxed operand without hashing its descendants; a miss,
// including a rebuilt operand, must not be interpreted as a barrier-free proof.
type blockedLogicalRights map[reflect.Value]struct{}

func (proof blockedLogicalRights) contains(node expr.Expr) bool {
	if proof == nil {
		return false
	}
	_, blocked := proof[reflect.ValueOf(node)]
	return blocked
}

func (proof *blockedLogicalRights) scan(check planningBarrierCheck, node expr.Expr) bool {
	if node == nil {
		return false
	}
	barrier := check.blocks(node)
	if logical, ok := node.(plan.LogicalExpr); ok {
		left := proof.scan(check, logical.Left)
		right := proof.scan(check, logical.Right)
		if right {
			if *proof == nil {
				*proof = make(blockedLogicalRights)
			}
			(*proof)[reflect.ValueOf(logical.Right)] = struct{}{}
		}
		return barrier || left || right
	}
	plan.ExpressionChildren(node, func(child expr.Expr) {
		barrier = proof.scan(check, child) || barrier
	})
	return barrier
}

func sepgsqlTrustedPlanning(c *Context) bool {
	if c == nil {
		return false
	}
	if owner := c.Catalog.CatalogOwner(); owner != nil {
		return owner.Sepgsql.AnyTrustedTransitions()
	}
	if c.RoutineAuthority != nil {
		owner := c.RoutineAuthority.AdmissionAccess().CatalogOwner
		return owner != nil && owner.Sepgsql.AnyTrustedTransitions()
	}
	if host := c.LiveHost(); host != nil {
		auth, _, err := host.RoutineAdmission()
		if err != nil {
			return true
		} // Preserve executable diagnostics; never compute with ended authority.
		return auth.CatalogOwner != nil && auth.CatalogOwner.Sepgsql.AnyTrustedTransitions()
	}
	return false
}
func sepgsqlHookableExpression(node expr.Expr) bool {
	declaration, err := routine.ExpressionRoutineDescriptor(node)
	return err != nil || declaration != nil && !routine.FmgrBuiltin(declaration)
}
func sepgsqlPlanningSensitive(c *Context, node expr.Expr) bool {
	if !sepgsqlTrustedPlanning(c) {
		return false
	}
	sensitive := false
	plan.WalkExpression(node, func(child expr.Expr) {
		if sepgsqlHookableExpression(child) {
			sensitive = true
		}
	})
	return sensitive
}
