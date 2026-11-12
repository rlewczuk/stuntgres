// Package functions owns builtin-specific analysis, immutable calls and aggregate states.
package functions

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/expr"
)

func evaluationContext(c expr.Context) (context.Context, error) {
	ctx := c.FunctionContext()
	if ctx == nil {
		return nil, fmt.Errorf("stuntgres: missing expression context")
	}
	return ctx, ctx.Err()
}

type resolution uint8

const (
	Resolved resolution = iota
	Missing
	Ambiguous
	unknownPolymorphic
)
