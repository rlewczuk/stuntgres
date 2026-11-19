package spq

func (c *Conn) canChangeResultMode() bool {
	return c.async == asyncBusy && c.cmdActive && (c.cmd == cmdSimple || c.cmd == cmdExtended) && !c.pending()
}

// SetSingleRowMode selects one-row results for the current command before parsing starts.
func (c *Conn) SetSingleRowMode() (ok bool) {
	defer c.recoverCall()
	if !c.canChangeResultMode() {
		return false
	}
	c.partial, c.singleRow, c.maxChunk = true, true, 1
	return true
}

// SetChunkedRowsMode selects results of at most chunkSize rows for the current command.
func (c *Conn) SetChunkedRowsMode(chunkSize int) (ok bool) {
	defer c.recoverCall()
	if chunkSize <= 0 || !c.canChangeResultMode() {
		return false
	}
	c.partial, c.singleRow, c.maxChunk = true, false, chunkSize
	return true
}
