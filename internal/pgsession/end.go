package pgsession

import (
	"context"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

// EndHooks are called synchronously by the watcher goroutine of WatchEnd.
type EndHooks struct {
	Abandon   func()                      // ctx ended first; runs before RequestEnd(InvalidConnection)
	Terminate func(fatal *sqlstate.Error) // engine ended the session; interrupt writes, cancel the command
}

// WatchEnd starts one goroutine. When the engine requests the session's end
// it calls Terminate and then delivers the same FATAL on ended. When ctx ends
// first it calls Abandon and requests the session's end. Hooks may be nil.
// done closes when the goroutine exits; ended is buffered and is never closed.
//
// Native session expiry owns its timers and teardown. Observe the end request,
// not cleanup completion: an active COPY lease must be interruptible before
// WaitEnd can finish. The serial writer still owns the canonical FATAL reply.
func WatchEnd(ctx context.Context, s *session.Session, hooks EndHooks) (<-chan error, <-chan struct{}) {
	events := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-s.EndRequested():
		case <-ctx.Done():
			// A held COPY codec may already have the user-cancel cause.
			// Publish physical retirement through the independent session
			// authority now, before waiting for its operation lease to drain.
			if hooks.Abandon != nil {
				hooks.Abandon()
			}
			s.RequestEnd(session.InvalidConnection)
			return
		}
		if ctx.Err() != nil {
			return
		}
		fatal := *Diagnostic(s.Check(context.Background()))
		fatal.Severity, fatal.SeverityUnlocalized = "FATAL", "FATAL"
		if hooks.Terminate != nil {
			hooks.Terminate(&fatal)
		}
		select {
		case events <- &fatal:
		case <-ctx.Done():
		}
	}()
	return events, done
}
