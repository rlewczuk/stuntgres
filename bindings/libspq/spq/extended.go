package spq

import "stuntgres/internal/pgsession"

func (c *Conn) validateParams(nParams int, params []Param) bool {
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
	return true
}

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
	if !c.validateParams(nParams, params) {
		return false
	}
	c.beginCommand(cmdExtended, *command,
		pgsession.Message{Tag: 'P', Body: appendParse(nil, "", *command, paramTypes)},
		pgsession.Message{Tag: 'B', Body: appendBind(nil, "", "", params, resultFormat)},
		pgsession.Message{Tag: 'D', Body: appendDescribe(nil, 'P', "")},
		pgsession.Message{Tag: 'E', Body: appendExecute(nil, "", 0)},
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
	if !c.validateParams(nParams, nil) {
		return false
	}
	c.beginCommand(cmdPrepare, *query,
		pgsession.Message{Tag: 'P', Body: appendParse(nil, *stmtName, *query, paramTypes)},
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
	if !c.validateParams(nParams, params) {
		return false
	}
	c.beginCommand(cmdExtended, "",
		pgsession.Message{Tag: 'B', Body: appendBind(nil, "", *stmtName, params, resultFormat)},
		pgsession.Message{Tag: 'D', Body: appendDescribe(nil, 'P', "")},
		pgsession.Message{Tag: 'E', Body: appendExecute(nil, "", 0)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

func (c *Conn) sendDescribe(kind byte, name string) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	c.beginCommand(cmdDescribe, "",
		pgsession.Message{Tag: 'D', Body: appendDescribe(nil, kind, name)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

func (c *Conn) sendClose(kind byte, name string) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	c.beginCommand(cmdClose, "",
		pgsession.Message{Tag: 'C', Body: appendClose(nil, kind, name)},
		pgsession.Message{Tag: 'S'},
	)
	return true
}

// SendDescribePrepared queues retrieval of a prepared statement's metadata.
func (c *Conn) SendDescribePrepared(stmt string) bool {
	return c.sendDescribe('S', stmt)
}

// SendDescribePortal queues retrieval of a portal's metadata.
func (c *Conn) SendDescribePortal(portal string) bool {
	return c.sendDescribe('P', portal)
}

// SendClosePrepared queues release of a prepared statement.
func (c *Conn) SendClosePrepared(stmt string) bool {
	return c.sendClose('S', stmt)
}

// SendClosePortal queues release of a portal.
func (c *Conn) SendClosePortal(portal string) bool {
	return c.sendClose('P', portal)
}
