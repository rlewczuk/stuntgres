package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

var clearStatisticsTypes = []sqltype.ID{sqltype.Text, sqltype.Text, sqltype.Text, sqltype.Bool}

var attributeStatisticsDescription = statisticsDescription{
	restoreName:   "pg_restore_attribute_stats",
	clearName:     "pg_clear_attribute_stats",
	clearTypes:    clearStatisticsTypes,
	clearLabels:   []string{"schemaname", "relname", "attname", "inherited"},
	restoreTypes:  statisticsRestoreTypes,
	restoreLabels: statisticsRestoreLabels,
}

var attributeStatisticsNames = []string{attributeStatisticsDescription.restoreName, attributeStatisticsDescription.clearName}

func bindAttributeStatistics(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	binding, err := bindStatistics(b, raw, attributeStatisticsDescription)
	if err != nil {
		return nil, err
	}
	node := attributeStatistics{
		Info:     binding.info,
		Args:     binding.args,
		Clear:    binding.clear,
		Variadic: binding.variadic,
	}
	copy(node.Slots[:], binding.slots[:])
	copy(node.Labels[:], binding.labels[:])
	return node, nil
}

func namedAttributeStatistics(b callTypeContext, raw parser.FunctionExpr, args []Argument, declared []sqltype.Usage) ([]sqltype.Usage, []sqltype.Usage, bool) {
	return namedStatistics(b, raw, args, declared, attributeStatisticsDescription)
}
