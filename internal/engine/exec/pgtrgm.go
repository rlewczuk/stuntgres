package exec

import "fmt"

// PgTrgmRuntime is reached pg_trgm C initialization, implemented by core's
// statementHost.
type PgTrgmRuntime interface {
	InitializePgTrgm() error
}

func (c *Context) InitializePgTrgm() error {
	host, ok := c.LiveHost().(PgTrgmRuntime)
	if !ok {
		return fmt.Errorf("stuntgres: pg_trgm initialization lacks statement authority")
	}
	return host.InitializePgTrgm()
}
