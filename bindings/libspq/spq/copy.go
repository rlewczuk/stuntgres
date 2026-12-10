package spq

import "stuntgres/internal/pgsession"

func (c *Conn) PutCopyData(data []byte) int {
	defer c.recoverCall()
	if c.async != asyncCopyIn {
		c.appendError("no COPY in progress")
		return -1
	}
	c.parse()
	if len(data) == 0 {
		return 1
	}
	body := make([]byte, len(data))
	copy(body, data)
	if !c.sendCopy(pgsession.Message{Tag: 'd', Body: body}) {
		c.connectionLost()
		return -1
	}
	return 1
}

func (c *Conn) PutCopyEnd(errormsg *string) int {
	defer c.recoverCall()
	if c.async != asyncCopyIn {
		c.appendError("no COPY in progress")
		return -1
	}
	m := pgsession.Message{Tag: 'c'}
	if errormsg != nil {
		m.Tag = 'f'
		m.Body = appendCopyFail(nil, *errormsg)
	}
	if !c.sendCopy(m) {
		c.connectionLost()
		return -1
	}
	if c.cmd != cmdSimple {
		if !c.sendCopy(pgsession.Message{Tag: 'S'}) {
			c.connectionLost()
			return -1
		}
	}
	c.async = asyncBusy
	return 1
}

func (c *Conn) GetCopyData() (row []byte, rc int) {
	defer c.recoverCall()
	if c.async != asyncCopyOut {
		c.appendError("no COPY in progress")
		return nil, -2
	}
	for {
		if len(c.rbuf) == 0 {
			n, dead := c.pull()
			if n == 0 {
				if dead {
					c.connectionLost()
					return nil, -2
				}
				return nil, 0
			}
		}
		m := c.rbuf[0]
		var err error
		switch m.tag {
		case 'A':
			err = c.takeNotification(m.body)
		case 'N':
			err = c.takeNotice(m.body)
		case 'S':
			err = c.takeParameterStatus(m.body)
		case 'd', 'c':
		default:
			c.async = asyncBusy
			return nil, -1
		}
		c.consume(1)
		switch {
		case err != nil:
			c.malformedMessage(m.tag)
			return nil, -2
		case m.tag == 'c':
			c.async = asyncBusy
			return nil, -1
		case m.tag == 'd' && len(m.body) > 0:
			return m.body, len(m.body)
		}
	}
}

func (c *Conn) sendCopy(m pgsession.Message) bool {
	l := c.link.Load()
	if l == nil {
		return false
	}
	select {
	case l.outbox <- m:
		return true
	case <-l.workerDone:
		return false
	}
}
