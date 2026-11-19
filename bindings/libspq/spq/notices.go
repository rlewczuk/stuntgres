package spq

func (c *Conn) noticeArrived([]ErrorField)       {}
func (c *Conn) notificationArrived(Notification) {}
func (c *Conn) internalNotice(string)            {}
