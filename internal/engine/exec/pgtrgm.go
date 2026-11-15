package exec

import "fmt"

func (c *Context) InitializePgTrgm() error {
	host := c.LiveHost()
	if host == nil {
		return fmt.Errorf("stuntgres: pg_trgm initialization lacks statement authority")
	}
	return host.InitializePgTrgm()
}
