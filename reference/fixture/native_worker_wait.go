package fixture

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// AwaitNativeWorker polls until one live goroutine registered with
// TrackNativeWorker for t's top-level test shows every symbol. An outcome
// received from done first is returned with completed=true. An ended ctx returns
// an error that wraps ctx.Err() and carries the last sampled stacks. A nil done
// is allowed. It never fails t: the caller handles the early outcome and error.
func AwaitNativeWorker[T any](t *testing.T, ctx context.Context, done <-chan T, symbols ...string) (outcome T, completed bool, err error) {
	patterns := make([][]byte, len(symbols))
	for i, symbol := range symbols {
		patterns[i] = []byte(symbol)
	}
	stacks := make([]byte, 0, 64<<10)
	poll := time.NewTimer(time.Millisecond)
	defer poll.Stop()
	for {
		var observed bool
		observed, stacks = NativeOperationStackForTest(t, stacks, patterns...)
		if observed {
			return outcome, false, nil
		}
		poll.Reset(time.Millisecond)
		select {
		case outcome = <-done:
			return outcome, true, nil
		case <-ctx.Done():
			if len(stacks) == 0 {
				return outcome, false, fmt.Errorf("await native worker %q: %w: no worker is registered with TrackNativeWorker for this test", symbols, ctx.Err())
			}
			return outcome, false, fmt.Errorf("await native worker %q: %w\n%s", symbols, ctx.Err(), stacks)
		case <-poll.C:
		}
	}
}
