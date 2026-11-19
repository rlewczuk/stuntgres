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
	for n < len(c.rbuf) {
		m := c.rbuf[n]
		var err error
		switch {
		case m.tag == 'A':
			var notification Notification
			notification, err = DecodeNotification(m.body)
			if err == nil {
				c.notificationArrived(notification)
			}
		case m.tag == 'N':
			var fields []ErrorField
			fields, err = DecodeErrorFields(m.body)
			if err == nil {
				c.noticeArrived(fields)
			}
		case c.async == asyncReady || c.async == asyncReadyMore || c.async == asyncCopyIn || c.async == asyncCopyOut:
			goto done
		case c.async == asyncIdle && m.tag == 'E':
			var fields []ErrorField
			fields, err = DecodeErrorFields(m.body)
			if err == nil {
				c.noticeArrived(fields)
			}
		case c.async == asyncIdle && m.tag == 'S':
			var name, value string
			name, value, err = DecodeParameterStatus(m.body)
			if err == nil {
				c.parameterStatus(name, value)
			}
		case c.async == asyncIdle:
			c.internalNotice(fmt.Sprintf("message type 0x%02x arrived from server while idle", m.tag))
		case m.tag == 'C':
			var tag string
			tag, err = DecodeString(m.body)
			if err == nil {
				if !c.pending() {
					c.result = newResult(CommandOK, c.clientEnc)
				}
				if c.result != nil {
					c.result.setCmdStatus(tag)
				}
				c.async = asyncReady
			}
		case m.tag == 'E':
			var fields []ErrorField
			fields, err = DecodeErrorFields(m.body)
			if err == nil {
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
			}
		case m.tag == 'Z':
			var xact TransactionStatus
			xact, err = DecodeReadyForQuery(m.body)
			if err == nil {
				c.xact, c.cmdActive, c.cmd, c.cmdQuery, c.async = xact, false, cmdNone, "", asyncIdle
			}
		case m.tag == 'I':
			if !c.pending() {
				c.result = newResult(EmptyQuery, c.clientEnc)
			}
			c.async = asyncReady
		case m.tag == '1':
			if c.cmd == cmdPrepare {
				if !c.pending() {
					c.result = newResult(CommandOK, c.clientEnc)
				}
				c.async = asyncReady
			}
		case m.tag == '2':
			if c.cmd == cmdBind {
				if !c.pending() {
					c.result = newResult(CommandOK, c.clientEnc)
				}
				c.async = asyncReady
			}
		case m.tag == 's':
			if c.result != nil {
				c.result.setSuspended()
			}
			c.async = asyncReady
		case m.tag == '3':
			if c.cmd == cmdClose {
				if !c.pending() {
					c.result = newResult(CommandOK, c.clientEnc)
				}
				c.async = asyncReady
			}
		case m.tag == 'S':
			var name, value string
			name, value, err = DecodeParameterStatus(m.body)
			if err == nil {
				c.parameterStatus(name, value)
			}
		case m.tag == 'T':
			if c.errorResult || (c.result != nil && c.result.Status() == FatalError) {
				break
			}
			if c.result != nil && c.cmd != cmdDescribe {
				c.async = asyncReady
				goto done
			}
			var fields []FieldDesc
			fields, err = DecodeRowDescription(m.body)
			if err == nil {
				if c.cmd == cmdDescribe {
					if c.result == nil {
						c.result = newResult(CommandOK, c.clientEnc)
					}
					c.async = asyncReady
				} else {
					c.result = newResult(TuplesOK, c.clientEnc)
				}
				c.result.setFields(fields)
			}
		case m.tag == 'n':
			if c.cmd == cmdDescribe {
				if !c.pending() {
					c.result = newResult(CommandOK, c.clientEnc)
				}
				c.async = asyncReady
			}
		case m.tag == 't':
			var types []uint32
			types, err = DecodeParameterDescription(m.body)
			if err == nil {
				c.result = newResult(CommandOK, c.clientEnc)
				c.result.setParamTypes(types)
			}
		case m.tag == 'D':
			if c.result != nil && (c.result.Status() == TuplesOK || c.result.Status() == TuplesChunk) {
				c.addRow(m.body)
			} else if !c.errorResult && (c.result == nil || c.result.Status() != FatalError) {
				c.appendError("server sent data (\"D\" message) without prior row description (\"T\" message)")
				c.saveErrorResult()
			}
		case m.tag == 'G' || m.tag == 'H':
			var binary bool
			var formats []int16
			binary, formats, err = DecodeCopyResponse(m.body)
			if err == nil {
				status, next := CopyIn, asyncCopyIn
				if m.tag == 'H' {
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
			}
		case m.tag == 'd' || m.tag == 'c':
		default:
			c.appendError(fmt.Sprintf("unexpected response from server; first received character was \"%c\"", m.tag))
			c.saveErrorResult()
			c.async = asyncReady
		}
		if err != nil {
			c.appendError(fmt.Sprintf("message contents do not agree with length in message type \"%c\"", m.tag))
			c.saveErrorResult()
			c.async = asyncReady
		}
		n++
	}
done:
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
