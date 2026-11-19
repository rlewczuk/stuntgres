package spq

func (c *Conn) cancelLoop() {
	defer close(c.cancelDone)
	var b [1]byte
	for {
		if _, err := c.cancelR.Read(b[:]); err != nil {
			return
		}
	}
}
func (c *Conn) CancelFD() int {
	if c.closed || c.cancelR == nil {
		return -1
	}
	return c.cancelW
}
