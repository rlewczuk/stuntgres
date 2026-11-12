package exec

import (
	"errors"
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

var _ functions.AdvisoryRuntime = (*Context)(nil)

// Advisory resolves the current statement owner, never a prepared owner.
func (c *Context) Advisory(action functions.AdvisoryAction, mode functions.AdvisoryMode, lifetime functions.AdvisoryLifetime, first, second int64, pair bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, errors.New("stuntgres: missing advisory session scope")
	}
	return host.Advisory(c, action, mode, lifetime, first, second, pair, result)
}

var _ functions.SettingRuntime = (*Context)(nil)

func (c *Context) InvokeSetting(name string, inputs []sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, errors.New("stuntgres: setting call lacks statement authority")
	}
	return host.InvokeSetting(name, inputs, result)
}

var _ functions.NotificationRuntime = (*Context)(nil)

func (c *Context) QueueNotification(channel, payload string) error {
	if err := EvaluationContext(c); err != nil {
		return err
	}
	host := c.LiveHost()
	if host == nil {
		return errors.New("stuntgres: missing notification statement authority")
	}
	return host.QueueNotification(channel, payload)
}

var _ functions.BlockingRuntime = (*Context)(nil)

func (c *Context) BlockingInquiry(kind functions.BlockingKind, pid int64, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: blocking inquiry lacks statement authority")
	}
	return host.BlockingInquiry(kind, pid, result)
}

func (c *Context) IdentityValue(kind functions.IdentityKind, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: identity lacks statement authority")
	}
	return host.SessionInquiry().IdentityValue(c, kind, result)
}

var _ functions.SessionInquiryRuntime = (*Context)(nil)

func (c *Context) CurrentSchemas(implicit bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: current_schemas lacks statement authority")
	}
	return host.SessionInquiry().CurrentSchemas(implicit, result)
}

func (c *Context) MyTempNamespace() (uint32, error) {
	host := c.LiveHost()
	if host == nil {
		return 0, fmt.Errorf("stuntgres: namespace inquiry lacks statement authority")
	}
	return host.SessionInquiry().MyTempNamespace()
}

func (c *Context) OtherTempNamespace(oid uint32) (bool, error) {
	host := c.LiveHost()
	if host == nil {
		return false, fmt.Errorf("stuntgres: namespace inquiry lacks statement authority")
	}
	return host.SessionInquiry().OtherTempNamespace(oid)
}

func (c *Context) ListeningChannels(result *sqltype.Descriptor) ([]sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: notification inquiry lacks statement authority")
	}
	return host.SessionInquiry().ListeningChannels(result)
}

func (c *Context) BackendMemoryContexts(result *sqltype.Descriptor) ([]sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: backend memory inquiry lacks statement authority")
	}
	return host.SessionInquiry().BackendMemoryContexts(result)
}

func (c *Context) NotificationQueueUsage() (float64, error) {
	host := c.LiveHost()
	if host == nil {
		return 0, fmt.Errorf("stuntgres: notification inquiry lacks statement authority")
	}
	return host.SessionInquiry().NotificationQueueUsage()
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
