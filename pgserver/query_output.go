package pgserver

import (
	"context"
	"stuntgres/internal/pgsession"
)

// SelectSQLError is only called by the serial owner. A live reader is never
// joined here: readDone is the publication barrier for its writable primary.
func (c *client) SelectSQLError(err error) error {
	select {
	case <-c.readDone:
	default:
		return err
	}
	if c.readFailure == nil {
		return err
	}
	if primary := pgsession.Diagnostic(err); primary != nil && primary.Severity == "FATAL" && primary.Code != "08P01" {
		return err
	}
	// A genuine native end may already own the terminal diagnostic. Consult
	// its existing authority only after end was requested, not a fresh timer
	// observation on a still-live session.
	if c.session != nil {
		select {
		case <-c.session.EndRequested():
			native := c.session.Check(context.Background())
			if primary := pgsession.Diagnostic(native); primary != nil && primary.Severity == "FATAL" {
				return native
			}
		default:
		}
	}
	return c.readFailure
}
