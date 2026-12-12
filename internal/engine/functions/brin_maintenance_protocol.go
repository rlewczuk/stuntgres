package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
)

func (BrinMaintenance) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (BrinMaintenance) PlanningFold() expr.Fold              { return expr.FoldNever }
func (BrinMaintenance) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (BrinMaintenance) LooksLikeFunction() bool              { return true }
func (BrinMaintenance) CallCost() int                        { return 1 }
func (BrinMaintenance) SourceAllowed() (bool, bool)          { return true, false }
func (n BrinMaintenance) ClosedDefault(closed func(expr.Expr) bool) bool {
	return closed(n.Index) && (n.Block == nil || closed(n.Block))
}
func (n BrinMaintenance) Children() []expr.Expr {
	if n.Block == nil {
		return []expr.Expr{n.Index}
	}
	return []expr.Expr{n.Index, n.Block}
}
func (n BrinMaintenance) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(BrinMaintenance)
	return ok && n.Kind == o.Kind && same(n.Index, o.Index) && (n.Block == nil && o.Block == nil || n.Block != nil && o.Block != nil && same(n.Block, o.Block))
}
func (n BrinMaintenance) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	count := 1
	if n.Block != nil {
		count = 2
	}
	if len(children) != count || children[0] == nil || count == 2 && children[1] == nil {
		return nil, fmt.Errorf("stuntgres: invalid BRIN maintenance children")
	}
	n.Info, n.Index = info, children[0]
	if count == 2 {
		n.Block = children[1]
	}
	return n, nil
}
func (n BrinMaintenance) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	next, err := n.Substitute(info, children)
	if err != nil {
		return nil, err
	}
	rebuilt := next.(BrinMaintenance)
	if err := rebuilt.Validate(); err != nil {
		return nil, err
	}
	return rebuilt, nil
}
func (n BrinMaintenance) Render() (expr.Rendering, error) {
	if err := n.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	args := []expr.RenderArg{{Expr: n.Index}}
	if n.Block != nil {
		args = append(args, expr.RenderArg{Expr: n.Block})
	}
	return expr.Rendering{Tree: "BrinMaintenance", Inputs: n.Children(), Form: expr.FormCall, Name: brinMaintenanceNames[n.Kind], Args: args, Replay: expr.Replay{CatalogSnapshot: true}}, nil
}
func (n BrinMaintenance) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	count := 1
	if n.Block != nil {
		count = 2
	}
	return expr.WrittenOperands{Count: count, Inline: [2]expr.Expr{n.Index, n.Block}}, true, nil
}
func (n BrinMaintenance) ValidateStoredProvider() error { return n.Validate() }
func (BrinMaintenance) SnapshotDemand(func(expr.Expr) bool) (bool, bool, bool) {
	return true, true, false
}
