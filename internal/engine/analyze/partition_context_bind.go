package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

func (c *ConsumerContext) partitionContextPlural() string {
	if c.PartitionConsumer == "partition key expression" {
		return "partition key expressions"
	}
	return c.PartitionConsumer
}

func (c *ConsumerContext) partitionExpressionError(code, message string, pos parser.Position) error {
	if c.PartitionConsumer == "partition key expression" {
		return sqlstate.New(code, message)
	}
	return expr.ErrorAt(code, message, pos)
}
