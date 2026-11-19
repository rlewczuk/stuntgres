package spq

import "fmt"

// ConnectParams connects using parameter arrays, optionally expanding dbname.
func ConnectParams(keywords, values []string, expandDbname bool) (c *Conn) {
	defer func() {
		if r := recover(); r != nil {
			c = connect(nil, fmt.Errorf("libspq: internal error: %v", r))
			c.lost = true
		}
	}()
	options, err := ParseParams(keywords, values, expandDbname)
	return connect(options, err)
}

// ConnectStart completes the connection attempt before returning.
func ConnectStart(conninfo string) *Conn {
	return Connect(conninfo)
}

// ConnectStartParams completes the parameter-array connection attempt before returning.
func ConnectStartParams(keywords, values []string, expandDbname bool) *Conn {
	return ConnectParams(keywords, values, expandDbname)
}

// ConnectPoll reports the outcome of the completed connection attempt.
func (c *Conn) ConnectPoll() PollingStatus {
	if c.Status() == ConnectionOK {
		return PollingOK
	}
	return PollingFailed
}

// Ping validates conninfo without creating a cluster or session.
func Ping(conninfo string) (status PingStatus) {
	defer func() {
		if recover() != nil {
			status = PingNoAttempt
		}
	}()
	options, err := ParseConninfo(conninfo)
	if err != nil {
		return PingNoAttempt
	}
	if _, err = resolve(options); err != nil {
		return PingNoAttempt
	}
	return PingOK
}

// PingParams validates parameter arrays without creating a cluster or session.
func PingParams(keywords, values []string, expandDbname bool) (status PingStatus) {
	defer func() {
		if recover() != nil {
			status = PingNoAttempt
		}
	}()
	options, err := ParseParams(keywords, values, expandDbname)
	if err != nil {
		return PingNoAttempt
	}
	if _, err = resolve(options); err != nil {
		return PingNoAttempt
	}
	return PingOK
}

// Reset replaces the session using the original options and descriptors.
func (c *Conn) Reset() {
	defer c.recoverCall()
	if c.closed || c.in.appFD < 0 {
		return
	}
	c.stopSession()
	c.in.reset()
	c.status = ConnectionBad
	c.async = asyncIdle
	c.cmd = cmdNone
	c.cmdActive = false
	c.cmdQuery = ""
	c.result, c.saved = nil, nil
	c.errorResult = false
	c.partial, c.singleRow = false, false
	c.maxChunk = 0
	c.xact = TransIdle
	c.rbuf = nil
	c.lost = false
	c.errMsg = nil
	c.errReported = 0
	c.params = make(map[string]string)
	c.sversion, c.clientEnc = 0, 0
	c.stdStrings = false
	c.backendPID = 0
	c.notices = nil
	c.notifies = nil
	c.execStarted = false
	c.execLast = nil
	if err := c.startSession(); err != nil {
		c.connectionFailure(err)
	}
}
