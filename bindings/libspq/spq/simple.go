package spq

import "stuntgres/internal/pgsession"

func (c *Conn) sendStart() bool {
	c.clearError()
	if c.status != ConnectionOK {
		c.appendError("no connection to the server")
		return false
	}
	if c.async != asyncIdle {
		c.appendError("another command is already in progress")
		return false
	}
	return true
}

func (c *Conn) beginCommand(class cmdClass, query string, messages ...pgsession.Message) {
	c.acceptCancelCommand()
	c.dropResult()
	c.partial, c.singleRow, c.maxChunk = false, false, 0
	c.cmd, c.cmdQuery, c.cmdActive, c.async = class, query, true, asyncBusy
	outbox := c.link.Load().outbox
	for _, message := range messages {
		outbox <- message
	}
}

// SendQuery queues a simple-query command without waiting for its results.
func (c *Conn) SendQuery(query *string) (ok bool) {
	defer c.recoverCall()
	if !c.sendStart() {
		return false
	}
	if query == nil {
		c.appendError("command string is a null pointer")
		return false
	}
	c.beginCommand(cmdSimple, *query, pgsession.Message{Tag: 'Q', Body: appendQuery(nil, *query)})
	return true
}

// ConsumeInput moves arrived messages into the connection without parsing them.
func (c *Conn) ConsumeInput() (ok bool) {
	defer c.recoverCall()
	n, dead := c.pull()
	if n == 0 && dead {
		c.connectionLost()
	}
	return c.status == ConnectionOK
}

// IsBusy parses buffered input, but does not pull newly arrived messages.
func (c *Conn) IsBusy() (busy bool) {
	defer c.recoverCall()
	c.parse()
	return c.async == asyncBusy && c.status != ConnectionBad
}

// GetResult returns one result, a command terminal, or a readiness wait request.
func (c *Conn) GetResult() (res *Result, wouldBlock bool) {
	defer c.recoverCall()
	c.parse()
	for c.async == asyncBusy {
		n, dead := c.pull()
		if n > 0 {
			c.parse()
			continue
		}
		if dead {
			c.connectionLost()
			c.saveErrorResult()
			c.cmdActive, c.cmd, c.cmdQuery, c.async = false, cmdNone, "", asyncIdle
			return c.prepareResult(), false
		}
		return nil, true
	}
	switch c.async {
	case asyncIdle:
		return nil, false
	case asyncReady:
		res = c.prepareResult()
		if c.result == nil {
			c.async = asyncBusy
		}
		return res, false
	case asyncReadyMore:
		res = c.prepareResult()
		c.async = asyncBusy
		return res, false
	case asyncCopyIn, asyncCopyOut:
		if c.status != ConnectionOK {
			c.saveErrorResult()
			c.cmdActive, c.cmd, c.cmdQuery, c.async = false, cmdNone, "", asyncIdle
			return c.prepareResult(), false
		}
		status := CopyIn
		if c.async == asyncCopyOut {
			status = CopyOut
		}
		if c.result != nil && c.result.Status() == status {
			return c.prepareResult(), false
		}
		return newResult(status, c.clientEnc), false
	}
	return nil, false
}

// ExecStart discards an earlier command, resuming across readiness waits.
func (c *Conn) ExecStart() (ready, wouldBlock bool) {
	defer c.recoverCall()
	if !c.execStarted {
		c.clearError()
		c.execStarted = true
	}
	for {
		res, wb := c.GetResult()
		if wb {
			return false, true
		}
		if res == nil {
			c.execStarted = false
			return true, false
		}
		switch res.Status() {
		case CopyIn:
			text := "COPY terminated by new PQexec"
			if c.PutCopyEnd(&text) == -1 {
				c.execStarted = false
				return false, false
			}
		case CopyOut:
			c.async = asyncBusy
		}
		if c.status == ConnectionBad {
			c.execStarted = false
			return false, false
		}
	}
}

// ExecFinish retains the last result while draining a command nonblockingly.
func (c *Conn) ExecFinish() (res *Result, wouldBlock bool) {
	defer c.recoverCall()
	for {
		next, wb := c.GetResult()
		if wb {
			return nil, true
		}
		if next == nil {
			res, c.execLast = c.execLast, nil
			return res, false
		}
		c.execLast = next
		status := next.Status()
		if status == CopyIn || status == CopyOut || status == CopyBoth || c.status == ConnectionBad {
			res, c.execLast = c.execLast, nil
			return res, false
		}
	}
}

func (c *Conn) TransactionStatus() TransactionStatus {
	if c.status != ConnectionOK {
		return TransUnknown
	}
	if c.async != asyncIdle {
		return TransActive
	}
	return c.xact
}

func (c *Conn) ParameterStatus(name string) (string, bool) {
	value, ok := c.params[name]
	return value, ok
}

func (c *Conn) ServerVersion() int {
	if c.status == ConnectionBad {
		return 0
	}
	return c.sversion
}

func (c *Conn) SetNonblocking(on bool) int {
	if c.status == ConnectionBad {
		return -1
	}
	c.nonblocking = on
	return 0
}

func (c *Conn) IsNonblocking() bool {
	if c.status == ConnectionBad {
		return false
	}
	return c.nonblocking
}

func (c *Conn) Flush() int {
	if c.status == ConnectionBad {
		return -1
	}
	return 0
}

func (c *Conn) SetErrorVerbosity(v Verbosity) Verbosity {
	old := c.verbosity
	c.verbosity = v
	return old
}

func (c *Conn) SetErrorContextVisibility(v ContextVisibility) ContextVisibility {
	old := c.showContext
	c.showContext = v
	return old
}
