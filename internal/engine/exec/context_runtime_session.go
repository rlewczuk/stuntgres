package exec

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/sqltype"
	"time"
)

var _ functions.SessionActivityRuntime = (*Context)(nil)

func (c *Context) SessionActivityValue(kind functions.SessionActivityKind, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: session activity lacks statement authority")
	}
	return host.SessionActivityValue(kind, result)
}

var _ functions.ServerSignalRuntime = (*Context)(nil)

func (c *Context) ServerSignalValue(kind functions.ServerSignalKind, pid int64, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: server signal lacks statement authority")
	}
	return host.ServerSignalValue(kind, pid, result)
}

func (c *Context) SessionSignalValue(kind functions.SessionSignalKind, pid, timeout int64, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: session signal lacks statement authority")
	}
	return host.SessionSignalValue(c, kind, pid, timeout, result)
}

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
