package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// BindCurrentDateTime binds a SQL value function; the engine dispatches it by
// syntax, not by name. A precision warning is
// returned for the caller to deliver, so a held description's re-analysis
// can stay silent.
func BindCurrentDateTime(b Binder, raw parser.CurrentDateTimeExpr) (expr.Expr, *sqlstate.Error, error) {
	if !currentDateTimeShape(raw) {
		return nil, nil, fmt.Errorf("stuntgres: invalid current datetime expression")
	}
	usage, warning, err := resolveCurrentDateTimeUsage(raw, b.Type(CurrentDateTimeType(raw.Kind)).Usage())
	if err != nil {
		return nil, nil, err
	}
	info := b.Info(usage, raw.Pos, expr.IntrinsicProperties(CurrentDateTimeIntrinsicRule()))
	var op int64
	switch raw.Kind {
	case parser.CurrentDate:
		op = 0
	case parser.CurrentTime:
		op = 1
	case parser.CurrentTimestamp:
		op = 3
	case parser.LocalTime:
		op = 5
	case parser.LocalTimestamp:
		op = 7
	}
	if raw.HasPrecision {
		op++
	}
	if b.CapturesRelease() {
		info.ReleaseTree, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeSQLValueFunction,
			sqltype.NodeTreeInt(op), sqltype.NodeTreeType(usage.Type),
			sqltype.NodeTreeInt(int64(usage.Typmod)), sqltype.NodeTreeLocation())
		if err != nil {
			return nil, nil, err
		}
	}
	return CurrentDateTime{Info: info, Kind: raw.Kind, HasPrecision: raw.HasPrecision, Precision: usage.Typmod}, warning, nil
}
