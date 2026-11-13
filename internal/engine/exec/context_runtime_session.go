package exec

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
	"time"
)

func (c *Context) FunctionStatementTime() (time.Time, error) {
	host := c.LiveHost()
	if host == nil {
		return time.Time{}, fmt.Errorf("stuntgres: missing statement time scope")
	}
	// A held cursor keeps its declaring statement's clock.
	if c.Query != nil && c.Query.Source.Authority != nil && c.Query.Source.Authority.Expression != nil {
		return c.Query.Source.Authority.Expression.StatementStart, nil
	}
	return host.StatementStart(), nil
}

func (c *Context) FunctionWallTime() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

func (c *Context) FunctionTimeOfDayZone() *sqltype.Zone {
	return c.Input.Zone
}

func (c *Context) FunctionSleepClock(usage sqltype.Usage) (sqltype.Value, error) {
	input := c.Input
	input.TransactionStart = c.FunctionWallTime()
	return sqltype.CurrentDateTime(usage, input)
}

func (c *Context) FunctionSleepArgumentPresent(arg expr.Expr) bool { return arg != nil }

func (c *Context) FunctionActivitySleep(enter bool) {
	if host, ok := c.LiveHost().(interface{ FunctionActivitySleep(bool) }); ok {
		host.FunctionActivitySleep(enter)
	}
}
