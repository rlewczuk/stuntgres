package spq

func (c *Conn) PutCopyData(data []byte) int {
	c.appendError("no COPY in progress")
	return -1
}

func (c *Conn) PutCopyEnd(errormsg *string) int {
	c.appendError("no COPY in progress")
	return -1
}

func (c *Conn) GetCopyData() ([]byte, int) {
	c.appendError("no COPY in progress")
	return nil, -2
}
