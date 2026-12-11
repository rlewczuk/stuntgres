package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
)

func (n ColumnStorageInquiry) Children() []expr.Expr { return n.inquiry.Children() }
func (n ColumnStorageInquiry) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	rebuilt, err := n.inquiry.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	out := ColumnStorageInquiry{Info: info, inquiry: rebuilt.(TypeInquiry)}
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return out, nil
}
func (n ColumnStorageInquiry) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	if err := n.Validate(); err != nil {
		return nil, false, err
	}
	rebuilt, changed, err := n.inquiry.Retag(info, children, changed, env)
	if err != nil {
		return nil, false, err
	}
	return ColumnStorageInquiry{Info: info, inquiry: rebuilt.(TypeInquiry)}, changed, nil
}
func (ColumnStorageInquiry) IntrinsicVolatility() expr.Volatility { return expr.Stable }
func (ColumnStorageInquiry) PlanningFold() expr.Fold              { return expr.FoldNever }
func (ColumnStorageInquiry) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (ColumnStorageInquiry) SourceAllowed() (bool, bool)          { return true, false }
func (ColumnStorageInquiry) SnapshotDemand(func(expr.Expr) bool) (bool, bool, bool) {
	return false, false, false
}
func (n ColumnStorageInquiry) ClosedDefault(closed func(expr.Expr) bool) bool {
	return n.inquiry.ClosedDefault(closed)
}
func (n ColumnStorageInquiry) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(ColumnStorageInquiry)
	return ok && n.inquiry.SameGroup(o.inquiry, same, definition)
}
func (n ColumnStorageInquiry) Validate() error {
	if n.Info != n.inquiry.Info || n.inquiry.Kind < columnSizeInquiry || n.inquiry.Kind > columnToastInquiry {
		return fmt.Errorf("stuntgres: invalid column storage inquiry recipe")
	}
	return n.inquiry.Validate()
}
func (n ColumnStorageInquiry) Render() (expr.Rendering, error) {
	if err := n.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	r, err := n.inquiry.Render()
	r.Tree, r.Replay.Validate = fmt.Sprintf("ColumnStorageInquiry %d", n.inquiry.Kind), n.Validate
	return r, err
}
func (n ColumnStorageInquiry) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if err := n.Validate(); err != nil {
		return expr.WrittenOperands{}, false, err
	}
	return n.inquiry.Written(kind)
}
