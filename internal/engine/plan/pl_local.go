package plan

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// PLLocalSourceKind names the activation state a PL lexical input reads.
type PLLocalSourceKind uint8

const (
	PLDetachedSource    PLLocalSourceKind = iota // A value without a lexical source.
	PLVariableSource                             // The variable in Slot.
	PLRecordFieldSource                          // Field of the record variable in Slot.
	PLSearchSource                               // The CASE search value in Slot.
	PLAssignmentSource                           // The current value of the assignment target.
)

// PLLocalSource says where a retained expression finds the input again. It
// holds no frame pointer and no value.
type PLLocalSource struct {
	Kind  PLLocalSourceKind
	Slot  int
	Field string
}

// PLLocalExpr is a reached expression's immutable lexical input. It owns no
// frame pointer and cannot keep a closed activation alive. Values are immutable;
// every reached expression reads its own current slot/record shape.
type PLLocalExpr struct {
	expr.Info
	Value  sqltype.Value
	Source PLLocalSource
}

func (e PLLocalExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	if _, err := BeginEvaluation(ctx); err != nil {
		return sqltype.Value{}, err
	}
	if e.Value.Type() != e.Usage.Type || e.Usage.Type == nil || !e.Usage.Type.Concrete() {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid PL lexical input")
	}
	return e.Value, nil
}

func (PLLocalExpr) Children() []expr.Expr   { return nil }
func (PLLocalExpr) LooksLikeFunction() bool { return false }
func (e PLLocalExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if len(children) != 0 || info.Usage.Type != e.Value.Type() {
		return nil, fmt.Errorf("stuntgres: invalid PL lexical input reconstruction")
	}
	e.Info = info
	return e, nil
}
func (PLLocalExpr) PlanningFold() expr.Fold              { return expr.FoldNever }
func (PLLocalExpr) IntrinsicVolatility() expr.Volatility { return expr.Immutable }
