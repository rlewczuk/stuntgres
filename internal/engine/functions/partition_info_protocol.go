package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

func (partitionTree) IntrinsicVolatility() expr.Volatility      { return expr.Volatile }
func (partitionAncestors) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (PartitionRoot) IntrinsicVolatility() expr.Volatility      { return expr.Immutable }

// Even IMMUTABLE pg_partition_root consults a captured catalog. Do not compute
// non-NULL results into a reusable plan; strict NULL still eliminates admission.
func (PartitionRoot) PlanningFold() expr.Fold                          { return expr.FoldNever }
func (partitionTree) PlanningFold() expr.Fold                          { return expr.FoldNever }
func (partitionAncestors) PlanningFold() expr.Fold                     { return expr.FoldNever }
func (PartitionRoot) StrictNull() expr.Strict                          { return expr.StrictAfter }
func (PartitionRoot) PreflightFold() expr.Preflight                    { return expr.PreflightSimplify }
func (partitionTree) PreflightFold() expr.Preflight                    { return expr.PreflightChildren }
func (partitionAncestors) PreflightFold() expr.Preflight               { return expr.PreflightChildren }
func (partitionTree) LooksLikeFunction() bool                          { return true }
func (partitionAncestors) LooksLikeFunction() bool                     { return true }
func (PartitionRoot) LooksLikeFunction() bool                          { return true }
func (PartitionRoot) CallCost() int                                    { return 1 }
func (n PartitionRoot) ClosedDefault(closed func(expr.Expr) bool) bool { return closed(n.Arg) }
func (partitionTree) ClosedDefault(func(expr.Expr) bool) bool          { return false }
func (partitionAncestors) ClosedDefault(func(expr.Expr) bool) bool     { return false }
func (partitionTree) SourceAllowed() (bool, bool)                      { return true, true }
func (partitionAncestors) SourceAllowed() (bool, bool)                 { return true, true }
func (PartitionRoot) SourceAllowed() (bool, bool)                      { return true, false }
func (n partitionTree) Children() []expr.Expr                          { return []expr.Expr{n.Arg} }
func (n partitionAncestors) Children() []expr.Expr                     { return []expr.Expr{n.Arg} }
func (n PartitionRoot) Children() []expr.Expr                          { return []expr.Expr{n.Arg} }
func (n partitionTree) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(partitionTree)
	return ok && sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage())
}
func (n partitionAncestors) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(partitionAncestors)
	return ok && n.ResultUsage() == o.ResultUsage()
}
func (n partitionTree) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(partitionTree)
	return ok && same(n.Arg, o.Arg)
}
func (n partitionAncestors) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(partitionAncestors)
	return ok && same(n.Arg, o.Arg)
}
func (n PartitionRoot) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(PartitionRoot)
	return ok && same(n.Arg, o.Arg)
}
func partitionInfoChild(children []expr.Expr) error {
	if len(children) != 1 || children[0] == nil {
		return fmt.Errorf("stuntgres: invalid partition inquiry arguments")
	}
	return nil
}
func (n partitionTree) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := partitionInfoChild(children); err != nil {
		return nil, err
	}
	n.Info, n.Arg = info, children[0]
	return n, nil
}
func (n partitionAncestors) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := partitionInfoChild(children); err != nil {
		return nil, err
	}
	n.Info, n.Arg = info, children[0]
	return n, nil
}
func (n PartitionRoot) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := partitionInfoChild(children); err != nil {
		return nil, err
	}
	n.Info, n.Arg = info, children[0]
	return n, nil
}
func (n partitionTree) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	next, err := n.Substitute(info, children)
	if err != nil {
		return nil, err
	}
	rebuilt := next.(partitionTree)
	return rebuilt, rebuilt.Validate()
}
func (n partitionAncestors) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	next, err := n.Substitute(info, children)
	if err != nil {
		return nil, err
	}
	rebuilt := next.(partitionAncestors)
	return rebuilt, rebuilt.Validate()
}
func (n PartitionRoot) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	next, err := n.Substitute(info, children)
	if err != nil {
		return nil, err
	}
	rebuilt := next.(PartitionRoot)
	return rebuilt, rebuilt.Validate()
}
func partitionInfoRendering(tree, name string, arg expr.Expr) expr.Rendering {
	return expr.Rendering{Tree: tree, Inputs: []expr.Expr{arg}, Form: expr.FormCall, Name: name, Args: []expr.RenderArg{{Expr: arg}}, Replay: expr.Replay{CatalogSnapshot: true}}
}
func (n partitionTree) Render() (expr.Rendering, error) {
	if err := n.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	return partitionInfoRendering("PartitionTree", "pg_partition_tree", n.Arg), nil
}
func (n partitionAncestors) Render() (expr.Rendering, error) {
	if err := n.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	return partitionInfoRendering("PartitionAncestors", "pg_partition_ancestors", n.Arg), nil
}
func (n PartitionRoot) Render() (expr.Rendering, error) {
	if err := n.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	return partitionInfoRendering("PartitionRoot", "pg_partition_root", n.Arg), nil
}
func partitionInfoWritten(kind expr.WrittenKind, arg expr.Expr) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Count: 1, Inline: [2]expr.Expr{arg}}, true, nil
}
func (n partitionTree) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return partitionInfoWritten(kind, n.Arg)
}
func (n partitionAncestors) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return partitionInfoWritten(kind, n.Arg)
}
func (n PartitionRoot) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return partitionInfoWritten(kind, n.Arg)
}
func (n partitionTree) ValidateStoredProvider() error      { return n.Validate() }
func (n partitionAncestors) ValidateStoredProvider() error { return n.Validate() }
func (n PartitionRoot) ValidateStoredProvider() error      { return n.Validate() }
func (partitionTree) SnapshotDemand(func(expr.Expr) bool) (bool, bool, bool) {
	return true, true, false
}
func (partitionAncestors) SnapshotDemand(func(expr.Expr) bool) (bool, bool, bool) {
	return true, true, false
}
func (PartitionRoot) SnapshotDemand(func(expr.Expr) bool) (bool, bool, bool) {
	return true, true, false
}
