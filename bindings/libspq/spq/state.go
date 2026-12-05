package spq

import "fmt"

func (c *Conn) pending() bool { return c.result != nil || c.errorResult }

func (c *Conn) dropResult() {
	c.result, c.saved, c.errorResult = nil, nil, false
}

func (c *Conn) saveErrorResult() {
	c.dropResult()
	c.errorResult = true
}

func (c *Conn) prepareResult() *Result {
	res := c.result
	if res != nil {
		if res.Status() == FatalError {
			c.errReported = len(c.errMsg)
		}
	} else {
		if !c.errorResult {
			c.appendError("no error text available")
		}
		offset := c.errReported
		if offset < 0 || offset > len(c.errMsg) {
			offset = 0
		}
		res = newResult(FatalError, c.clientEnc)
		res.setError(nil, string(c.errMsg[offset:]), "")
		c.errReported = len(c.errMsg)
	}
	c.result, c.saved, c.errorResult = c.saved, nil, false
	return res
}

func (c *Conn) connectionLost() {
	if c.lost {
		return
	}
	c.status, c.lost = ConnectionBad, true
	c.appendError("server closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.")
}

func (c *Conn) parameterStatus(name, value string) {
	c.params[name] = value
	switch name {
	case "client_encoding":
		c.clientEnc = CharToEncoding(value)
		if c.clientEnc < 0 {
			c.clientEnc = 0
		}
		staticEncoding.Store(int32(c.clientEnc))
	case "standard_conforming_strings":
		c.stdStrings = value == "on"
		staticStdStrings.Store(c.stdStrings)
	case "server_version":
		var numbers [3]int
		count, pos := 0, 0
		for count < len(numbers) && pos < len(value) && value[pos] >= '0' && value[pos] <= '9' {
			for pos < len(value) && value[pos] >= '0' && value[pos] <= '9' {
				numbers[count] = numbers[count]*10 + int(value[pos]-'0')
				pos++
			}
			count++
			if pos == len(value) || value[pos] != '.' {
				break
			}
			pos++
		}
		switch count {
		case 3:
			c.sversion = (100*numbers[0]+numbers[1])*100 + numbers[2]
		case 2:
			if numbers[0] >= 10 {
				c.sversion = 10000*numbers[0] + numbers[1]
			} else {
				c.sversion = (100*numbers[0] + numbers[1]) * 100
			}
		case 1:
			c.sversion = 10000 * numbers[0]
		default:
			c.sversion = 0
		}
	}
}

func (c *Conn) addRow(body []byte) {
	if c.result == nil || (c.result.Status() != TuplesOK && c.result.Status() != TuplesChunk) {
		if !c.errorResult && (c.result == nil || c.result.Status() != FatalError) {
			c.appendError("server sent data (\"D\" message) without prior row description (\"T\" message)")
			c.saveErrorResult()
		}
		return
	}
	if CheckDataRow(body, c.result.NFields()) != nil {
		c.appendError("insufficient data in \"D\" message")
		c.saveErrorResult()
		return
	}
	if c.partial && c.saved == nil {
		c.saved = c.result
		status := TuplesChunk
		if c.singleRow {
			status = SingleTuple
		}
		c.result = c.saved.cloneMeta(status)
	}
	c.result.appendRow(body)
	if c.partial && c.result.NTuples() >= c.maxChunk {
		c.async = asyncReadyMore
	}
}

// parse applies the first matching state-table row and leaves stopped input intact.
func (c *Conn) parse() {
	n := 0
	for ; n < len(c.rbuf); n++ {
		m := c.rbuf[n]
		var err error
		stop := false
		switch {
		case m.tag == 'A':
			err = c.takeNotification(m.body)
		case m.tag == 'N':
			err = c.takeNotice(m.body)
		case c.async == asyncReady || c.async == asyncReadyMore || c.async == asyncCopyIn || c.async == asyncCopyOut:
			stop = true
		case c.async == asyncIdle:
			err = c.parseIdle(m)
		default:
			stop, err = c.parseBusy(m)
		}
		if stop {
			break
		}
		if err != nil {
			c.malformedMessage(m.tag)
		}
	}
	c.consume(n)
}

// parseIdle applies a message that arrives while no command is active.
func (c *Conn) parseIdle(m message) error {
	switch m.tag {
	case 'E':
		return c.takeNotice(m.body)
	case 'S':
		return c.takeParameterStatus(m.body)
	}
	c.internalNotice(fmt.Sprintf("message type 0x%02x arrived from server while idle", m.tag))
	return nil
}

// parseBusy applies a message to the active command; stop leaves the message buffered.
func (c *Conn) parseBusy(m message) (stop bool, err error) {
	switch m.tag {
	case 'C':
		var tag string
		if tag, err = DecodeString(m.body); err == nil {
			c.commandReady(CommandOK)
			if c.result != nil {
				c.result.setCmdStatus(tag)
			}
		}
	case 'E':
		err = c.errorResponse(m.body)
	case 'Z':
		var xact TransactionStatus
		if xact, err = DecodeReadyForQuery(m.body); err == nil {
			c.xact, c.cmdActive, c.cmd, c.cmdQuery, c.async = xact, false, cmdNone, "", asyncIdle
		}
	case 'I':
		c.commandReady(EmptyQuery)
	case '1':
		if c.cmd == cmdPrepare {
			c.commandReady(CommandOK)
		}
	case '2':
		if c.cmd == cmdBind {
			c.commandReady(CommandOK)
		}
	case '3':
		if c.cmd == cmdClose {
			c.commandReady(CommandOK)
		}
	case 'n':
		if c.cmd == cmdDescribe {
			c.commandReady(CommandOK)
		}
	case 's':
		if c.result != nil {
			c.result.setSuspended()
		}
		c.async = asyncReady
	case 'S':
		err = c.takeParameterStatus(m.body)
	case 'T':
		return c.rowDescription(m.body)
	case 't':
		var types []uint32
		if types, err = DecodeParameterDescription(m.body); err == nil {
			c.result = newResult(CommandOK, c.clientEnc)
			c.result.setParamTypes(types)
		}
	case 'D':
		c.addRow(m.body)
	case 'G', 'H':
		err = c.copyResponse(m.tag, m.body)
	case 'd', 'c':
	default:
		c.appendError(fmt.Sprintf("unexpected response from server; first received character was \"%c\"", m.tag))
		c.saveErrorResult()
		c.async = asyncReady
	}
	return false, err
}

// commandReady completes the active command with status unless a result is already pending.
func (c *Conn) commandReady(status ExecStatus) {
	if !c.pending() {
		c.result = newResult(status, c.clientEnc)
	}
	c.async = asyncReady
}

func (c *Conn) errorResponse(body []byte) error {
	fields, err := DecodeErrorFields(body)
	if err != nil {
		return err
	}
	c.dropResult()
	query := ""
	if _, ok := field(fields, 'P'); ok && c.cmdQuery != "" {
		query = c.cmdQuery
	}
	text := FormatError(fields, query, c.clientEnc, true, c.verbosity, c.showContext)
	c.result = newResult(FatalError, c.clientEnc)
	c.result.setError(fields, text, query)
	c.errMsg = append(c.errMsg, text...)
	c.async = asyncReady
	return nil
}

// rowDescription starts a row result, or completes a Describe; stop leaves a second
// RowDescription buffered behind the pending result.
func (c *Conn) rowDescription(body []byte) (stop bool, err error) {
	if c.errorResult || (c.result != nil && c.result.Status() == FatalError) {
		return false, nil
	}
	if c.result != nil && c.cmd != cmdDescribe {
		c.async = asyncReady
		return true, nil
	}
	fields, err := DecodeRowDescription(body)
	if err != nil {
		return false, err
	}
	if c.cmd == cmdDescribe {
		if c.result == nil {
			c.result = newResult(CommandOK, c.clientEnc)
		}
		c.async = asyncReady
	} else {
		c.result = newResult(TuplesOK, c.clientEnc)
	}
	c.result.setFields(fields)
	return false, nil
}

func (c *Conn) copyResponse(tag byte, body []byte) error {
	binary, formats, err := DecodeCopyResponse(body)
	if err != nil {
		return err
	}
	status, next := CopyIn, asyncCopyIn
	if tag == 'H' {
		status, next = CopyOut, asyncCopyOut
	}
	c.result = newResult(status, c.clientEnc)
	fields := make([]FieldDesc, len(formats))
	for i, format := range formats {
		fields[i].Format = int(format)
	}
	c.result.setFields(fields)
	c.result.setBinary(binary)
	c.async = next
	return nil
}

func (c *Conn) takeNotification(body []byte) error {
	notification, err := DecodeNotification(body)
	if err == nil {
		c.notificationArrived(notification)
	}
	return err
}

func (c *Conn) takeNotice(body []byte) error {
	fields, err := DecodeErrorFields(body)
	if err == nil {
		c.noticeArrived(fields)
	}
	return err
}

func (c *Conn) takeParameterStatus(body []byte) error {
	name, value, err := DecodeParameterStatus(body)
	if err == nil {
		c.parameterStatus(name, value)
	}
	return err
}

// malformedMessage fails the active command for a message whose body does not match its length.
func (c *Conn) malformedMessage(tag byte) {
	c.appendError(fmt.Sprintf("message contents do not agree with length in message type \"%c\"", tag))
	c.saveErrorResult()
	c.async = asyncReady
}

// consume drops the first n buffered messages.
func (c *Conn) consume(n int) {
	c.rbuf = c.rbuf[n:]
	if len(c.rbuf) == 0 {
		c.rbuf = nil
	}
}

func (c *Conn) pull() (int, bool) {
	moved, dead := c.in.take()
	c.rbuf = append(c.rbuf, moved...)
	return len(moved), dead
}
