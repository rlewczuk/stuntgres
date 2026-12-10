package session

import "context"

// ShutdownCancellation cancels an active command while a server is broadcasting
// cancellation. The channel closes when all affected commands are canceled.
type ShutdownCancellation <-chan struct{}

func (ShutdownCancellation) Error() string { return context.Canceled.Error() }
func (ShutdownCancellation) Unwrap() error { return context.Canceled }

// AwaitShutdownCancellation orders cancellation-induced rollback against the
// broadcast. The broadcaster never acquires an engine or session lock.
func (op *Operation) AwaitShutdownCancellation() {
	if op.SourceContext == nil || op.SourceContext.Err() == nil {
		return
	}
	if broadcast, ok := context.Cause(op.SourceContext).(ShutdownCancellation); ok {
		<-broadcast
	}
}
