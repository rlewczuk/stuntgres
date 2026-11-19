package spq

import (
	"bytes"
	"context"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
)

// Dump serializes the connected database (SPQXdump).
func (c *Conn) Dump() ([]byte, bool) {
	defer c.recoverCall()
	if !c.controlReady(false) {
		return nil, false
	}
	var buf bytes.Buffer
	if err := engine.Dump(context.Background(), core.EngineOf(c.link.Load().es), &buf); err != nil {
		c.controlError(err)
		return nil, false
	}
	return buf.Bytes(), true
}

// Restore replaces the connected database with a dump (SPQXrestore).
func (c *Conn) Restore(dump []byte) bool {
	defer c.recoverCall()
	if !c.controlReady(true) {
		return false
	}
	if err := engine.Restore(context.Background(), core.EngineOf(c.link.Load().es), bytes.NewReader(dump)); err != nil {
		c.controlError(err)
		return false
	}
	return true
}
