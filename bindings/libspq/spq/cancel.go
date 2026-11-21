package spq

import (
	"encoding/binary"

	"stuntgres/internal/engine/session"
)

func (c *Conn) cancelLoop() {
	defer close(c.cancelDone)
	var token [8]byte
	for {
		n, err := c.cancelR.Read(token[:])
		if err != nil {
			return
		}
		if n != len(token) {
			continue
		}
		c.cancelStateMu.Lock()
		if c.cancelCycle && binary.LittleEndian.Uint64(token[:]) == c.cancelGeneration {
			c.cancelRequested = true
			if l := c.cancelTarget; l != nil && c.cancelActiveGeneration == c.cancelGeneration {
				l.slot.Cancel(session.UserCancelCause)
			}
		}
		c.cancelStateMu.Unlock()
	}
}

// Admission belongs to the serial caller. Publish before queueing any frame so
// cancellation after Send returns also covers a worker that has not started yet.
func (c *Conn) acceptCancelCommand() {
	c.cancelStateMu.Lock()
	if c.cancelGeneration == ^uint64(0) {
		c.cancelStateMu.Unlock()
		panic("libspq: cancellation identity exhausted")
	}
	c.cancelGeneration++
	generation := c.cancelGeneration
	c.cancelCycle, c.cancelRequested = true, false
	c.cancelStateMu.Unlock()
	var token [8]byte
	binary.LittleEndian.PutUint64(token[:], generation)
	if err := publishCancelToken(c.cancelR, c.cancelW, token[:]); err != nil {
		panic(err)
	}
}

// Clear before exposing error/terminal output, without touching any successor
// admitted after that output. The dispatch slot has its own completion cleanup.
func (c *Conn) finishCancelCommand(l *link) {
	c.cancelStateMu.Lock()
	if c.cancelTarget == l && c.cancelActiveGeneration == c.cancelGeneration {
		c.cancelCycle, c.cancelRequested = false, false
	}
	c.cancelStateMu.Unlock()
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
	requestCancelFD(c.cancelW)
	c.cancelMu.Unlock()
	return true
}
