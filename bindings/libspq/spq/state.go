package spq

func (c *Conn) parse() {
	for _, m := range c.rbuf {
		switch m.tag {
		case 'S':
			name, value, err := DecodeParameterStatus(m.body)
			if err == nil {
				c.params[name] = value
			}
		case 'Z':
			xact, err := DecodeReadyForQuery(m.body)
			if err == nil {
				c.xact = xact
				c.cmdActive = false
				c.cmd = cmdNone
				c.async = asyncIdle
			}
		}
	}
	c.rbuf = nil
}
func (c *Conn) pull() (int, bool) {
	moved, dead := c.in.take()
	c.rbuf = append(c.rbuf, moved...)
	return len(moved), dead
}
