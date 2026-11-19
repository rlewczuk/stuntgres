package spq

import "stuntgres/internal/pgsession"

// SendQueryParams queues one statement with separate parameter values.
func (c *Conn) SendQueryParams(command *string, nParams int, paramTypes []uint32, params []Param, resultFormat int) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	if command == nil {
		c.appendError("command string is a null pointer")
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
	c.beginCommand(cmdExtended, *command,
		pgsession.Message{Tag: 'P', Body: AppendParse(nil, "", *command, paramTypes)},
		pgsession.Message{Tag: 'B', Body: AppendBind(nil, "", "", params, resultFormat)},
		pgsession.Message{Tag: 'D', Body: AppendDescribe(nil, 'P', "")},
		pgsession.Message{Tag: 'E', Body: AppendExecute(nil, "", 0)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

// SendPrepare queues creation of a named prepared statement without executing it.
func (c *Conn) SendPrepare(stmtName, query *string, nParams int, paramTypes []uint32) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	if stmtName == nil {
		c.appendError("statement name is a null pointer")
		return false
	}
	if query == nil {
		c.appendError("command string is a null pointer")
		return false
	}
	if nParams < 0 || nParams > MaxParams {
		c.appendError("number of parameters must be between 0 and 65535")
		return false
	}
	c.beginCommand(cmdPrepare, *query,
		pgsession.Message{Tag: 'P', Body: AppendParse(nil, *stmtName, *query, paramTypes)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

// SendQueryPrepared queues execution of a prepared statement.
func (c *Conn) SendQueryPrepared(stmtName *string, nParams int, params []Param, resultFormat int) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	if stmtName == nil {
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
	c.beginCommand(cmdExtended, "",
		pgsession.Message{Tag: 'B', Body: AppendBind(nil, "", *stmtName, params, resultFormat)},
		pgsession.Message{Tag: 'D', Body: AppendDescribe(nil, 'P', "")},
		pgsession.Message{Tag: 'E', Body: AppendExecute(nil, "", 0)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

// SendDescribePrepared queues retrieval of a prepared statement's metadata.
func (c *Conn) SendDescribePrepared(stmt string) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	c.beginCommand(cmdDescribe, "",
		pgsession.Message{Tag: 'D', Body: AppendDescribe(nil, 'S', stmt)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

// SendDescribePortal queues retrieval of a portal's metadata.
func (c *Conn) SendDescribePortal(portal string) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	c.beginCommand(cmdDescribe, "",
		pgsession.Message{Tag: 'D', Body: AppendDescribe(nil, 'P', portal)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

// SendClosePrepared queues release of a prepared statement.
func (c *Conn) SendClosePrepared(stmt string) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	c.beginCommand(cmdClose, "",
		pgsession.Message{Tag: 'C', Body: AppendClose(nil, 'S', stmt)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

// SendClosePortal queues release of a portal.
func (c *Conn) SendClosePortal(portal string) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	c.beginCommand(cmdClose, "",
		pgsession.Message{Tag: 'C', Body: AppendClose(nil, 'P', portal)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}
