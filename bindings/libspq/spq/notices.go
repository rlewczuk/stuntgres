package spq

func (c *Conn) noticeArrived(fields []ErrorField) {
	query := ""
	if _, ok := field(fields, DiagStatementPosition); ok && c.cmdQuery != "" {
		query = c.cmdQuery
	}
	r := newResult(NonfatalError, c.clientEnc)
	r.setError(fields, FormatError(fields, query, c.clientEnc, false, c.verbosity, c.showContext), query)
	c.notices = append(c.notices, r)
}

func (c *Conn) notificationArrived(n Notification) {
	c.notifies = append(c.notifies, &n)
}

func (c *Conn) internalNotice(text string) {
	r := newResult(NonfatalError, c.clientEnc)
	r.setError([]ErrorField{
		{Code: 'M', Value: text},
		{Code: 'S', Value: "NOTICE"},
		{Code: 'V', Value: "NOTICE"},
	}, text+"\n", "")
	c.notices = append(c.notices, r)
}

// TakeNotices transfers pending notices, oldest first, without consuming input.
func (c *Conn) TakeNotices() []*Result {
	notices := c.notices
	c.notices = nil
	return notices
}

// Notifies parses buffered input and returns the oldest pending notification.
func (c *Conn) Notifies() *Notification {
	defer c.recoverCall()
	c.parse()
	if len(c.notifies) == 0 {
		return nil
	}
	n := c.notifies[0]
	c.notifies[0] = nil
	c.notifies = c.notifies[1:]
	return n
}
