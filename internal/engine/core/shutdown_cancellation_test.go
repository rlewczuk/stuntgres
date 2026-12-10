package core_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"stuntgres/internal/engine/session"
)

func TestShutdownCancellationKeepsTransactionLocksUntilBroadcast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		waiter, holder, _, read := timeoutPendingFixture(t, false)
		holderCtx, cancelHolder := context.WithCancelCause(t.Context())
		defer cancelHolder(nil)
		holderOp, _, err := holder.AcquireCommand(holderCtx)
		if err != nil {
			t.Fatal(err)
		}
		defer holderOp.Done()
		holderScope := timeoutPendingScope(t, holderOp)

		waiterCtx, cancelWaiter := context.WithCancelCause(t.Context())
		defer cancelWaiter(nil)
		waiterOp, _, err := waiter.AcquireCommand(waiterCtx)
		if err != nil {
			t.Fatal(err)
		}
		defer waiterOp.Done()
		waiterScope := timeoutPendingScope(t, waiterOp)
		waiterDone := make(chan error, 1)
		go func() {
			_, err := waiterScope.Execute(read, 0, nil)
			waiterDone <- waiterScope.Finish(err)
		}()
		synctest.Wait()

		broadcast := make(chan struct{})
		cause := session.ShutdownCancellation(broadcast)
		cancelHolder(cause)
		holderDone := make(chan error, 1)
		go func() { holderDone <- holderScope.Finish(holderCtx.Err()) }()
		synctest.Wait()
		if len(holderDone) != 0 || len(waiterDone) != 0 {
			t.Error("holder released its transaction or waiter ran before cancellation reached both commands")
		}

		cancelWaiter(cause)
		close(broadcast)
		if err := <-holderDone; !errors.Is(err, context.Canceled) {
			t.Errorf("holder finish = %v, want cancellation", err)
		}
		if err := <-waiterDone; !errors.Is(err, context.Canceled) {
			t.Errorf("waiter finish = %v, want cancellation", err)
		}
	})
}
