package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

var clearRelationStatisticsTypes = []sqltype.ID{sqltype.Text, sqltype.Text}

var relationStatisticsDescription = statisticsDescription{
	restoreName:   "pg_restore_relation_stats",
	clearName:     "pg_clear_relation_stats",
	clearTypes:    clearRelationStatisticsTypes,
	clearLabels:   []string{"schemaname", "relname"},
	restoreTypes:  statisticsRestoreTypes,
	restoreLabels: statisticsRestoreLabels,
}

var relationStatisticsNames = []string{relationStatisticsDescription.restoreName, relationStatisticsDescription.clearName}

func bindRelationStatistics(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	binding, err := bindStatistics(b, raw, relationStatisticsDescription)
	if err != nil {
		return nil, err
	}
	node := relationStatistics{
		Info:     binding.info,
		Args:     binding.args,
		Clear:    binding.clear,
		Variadic: binding.variadic,
	}
	// The shared map is at most four slots; this node owns two.
	copy(node.Slots[:], binding.slots[:])
	copy(node.Labels[:], binding.labels[:])
	return node, nil
}

func namedRelationStatistics(b callTypeContext, raw parser.FunctionExpr, args []Argument, declared []sqltype.Usage) ([]sqltype.Usage, []sqltype.Usage, bool) {
	return namedStatistics(b, raw, args, declared, relationStatisticsDescription)
}
