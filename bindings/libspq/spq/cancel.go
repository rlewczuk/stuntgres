package spq

import "stuntgres/internal/engine/session"

func (c *Conn) cancelLoop() {
	defer close(c.cancelDone)
	var b [1]byte
	for {
		if _, err := c.cancelR.Read(b[:]); err != nil {
			return
		}
		if l := c.link.Load(); l != nil {
			l.slot.Cancel(session.UserCancelCause)
		}
	}
}

func (c *Conn) CancelFD() int {
	c.cancelMu.Lock()
	w := c.cancelW
	c.cancelMu.Unlock()
	return w
}

func (c *Conn) RequestCancel() bool {
	c.cancelMu.Lock()
	if c.cancelW < 0 {
		c.cancelMu.Unlock()
		return false
	}
	writeByte(c.cancelW)
	c.cancelMu.Unlock()
	return true
}
