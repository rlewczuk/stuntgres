package spq

import "stuntgres/internal/pgsession"

// SendBindPortal queues a binding without executing its prepared statement.
func (c *Conn) SendBindPortal(portal, stmt *string, nParams int, params []Param, resultFormat int) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	if portal == nil {
		c.appendError("portal name is a null pointer")
		return false
	}
	if stmt == nil {
		c.appendError("statement name is a null pointer")
		return false
	}
	if nParams < 0 || nParams > MaxParams {
		c.appendError("number of parameters must be between 0 and 65535")
		return false
	}
	for _, param := range params {
		if param.LengthMissing {
			c.appendError("length must be given for binary parameter")
			return false
		}
	}
	c.beginCommand(cmdBind, "",
		pgsession.Message{Tag: 'B', Body: AppendBind(nil, *portal, *stmt, params, resultFormat)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

// SendExecutePortal queues execution, with zero requesting all remaining rows.
func (c *Conn) SendExecutePortal(portal *string, maxRows int) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	if portal == nil {
		c.appendError("portal name is a null pointer")
		return false
	}
	if maxRows < 0 {
		c.appendError("number of rows must not be negative")
		return false
	}
	if maxRows > 2147483647 {
		c.appendError("number of rows must be between 0 and 2147483647")
		return false
	}
	c.beginCommand(cmdExtended, "",
		pgsession.Message{Tag: 'D', Body: AppendDescribe(nil, 'P', *portal)},
		pgsession.Message{Tag: 'E', Body: AppendExecute(nil, *portal, int32(maxRows))},
		pgsession.Message{Tag: 'S'},
	)
	return true
}
