package pgserver

func (c *client) refreshEncoding() {
	if c.ps != nil {
		c.ps.RefreshEncoding()
		c.wire.text = c.ps.Codec()
	}
}
