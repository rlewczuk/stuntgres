package pgserver

import (
	"context"
	"stuntgres/internal/pgsession"
)

// SelectSQLError is only called by the serial owner. A live reader is never
// joined here: readDone is the publication barrier for its writable primary.
func (c *client) SelectSQLError(err error) error {
	if primary := c.fastShutdownDiagnostic(); primary != nil {
		return primary
	}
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

// Wait only for native end requests, never for cleanup: the serial error
// path can still own an operation lease when its slot is canceled.
func (c *client) fastShutdownDiagnostic() error {
	terminated := c.server.fastTermination()
	if terminated == nil || c.session == nil {
		return nil
	}
	select {
	case <-terminated:
	case <-c.ctx.Done():
		return nil
	}
	native := c.session.Check(context.Background())
	if diagnostic := pgsession.Diagnostic(native); diagnostic != nil && diagnostic.Severity == "FATAL" {
		return native
	}
	return nil
}

func (s *server) fastTermination() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fastTerminated
}
