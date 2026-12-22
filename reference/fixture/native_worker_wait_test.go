package fixture

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// parkedForNativeWait is a worker frame other than scopedNativeStackDecoy.
func parkedForNativeWait(started, release chan struct{}) {
	close(started)
	<-release
}

// startNativeWaitWorker parks one goroutine in park until the test ends;
// register runs on that goroutine and returns its unregistration.
func startNativeWaitWorker(t *testing.T, register func() func(), park func(started, release chan struct{})) {
	t.Helper()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer register()()
		park(started, release)
	}()
	<-started
	t.Cleanup(func() {
		close(release)
		<-done
	})
}

// registerNativeWorkerAs registers the calling goroutine under another top-level
// test name, like a parallel sibling test's worker.
func registerNativeWorkerAs(name string) func() {
	prefix := currentGoroutinePrefix()
	nativeWorkersMu.Lock()
	defer nativeWorkersMu.Unlock()
	nativeWorkers[name] = map[string]int{prefix: 1}
	return func() {
		nativeWorkersMu.Lock()
		defer nativeWorkersMu.Unlock()
		delete(nativeWorkers, name)
	}
}

func TestReferenceFixtureAwaitNativeWorker(t *testing.T) {
	const decoy = "fixture.scopedNativeStackDecoy"
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	own := func(t *testing.T) func() func() {
		return func() func() { return TrackNativeWorker(t) }
	}

	t.Run("ignores_other_test", func(t *testing.T) {
		startNativeWaitWorker(t, func() func() {
			return registerNativeWorkerAs("TestOtherAwaitSibling")
		}, scopedNativeStackDecoy)
		// Without an own worker the matcher would not sample at all.
		startNativeWaitWorker(t, own(t), parkedForNativeWait)
		_, completed, err := AwaitNativeWorker[error](t, canceled, nil, decoy)
		if completed || !errors.Is(err, context.Canceled) {
			t.Fatalf("completed=%t err=%v", completed, err)
		}
		// The full frame proves the sample held the sibling and rejected it.
		if !strings.Contains(err.Error(), "reference/"+decoy+"(") {
			t.Fatalf("error lacks the sampled stacks: %v", err)
		}
	})

	t.Run("finds_own_worker", func(t *testing.T) {
		startNativeWaitWorker(t, own(t), scopedNativeStackDecoy)
		if _, completed, err := AwaitNativeWorker[error](t, context.Background(), nil, decoy); completed || err != nil {
			t.Fatalf("completed=%t err=%v", completed, err)
		}
		t.Run("from_subtest", func(t *testing.T) {
			if _, completed, err := AwaitNativeWorker[error](t, context.Background(), nil, decoy); completed || err != nil {
				t.Fatalf("completed=%t err=%v", completed, err)
			}
		})
	})

	t.Run("returns_early_outcome", func(t *testing.T) {
		startNativeWaitWorker(t, own(t), parkedForNativeWait)
		done := make(chan int, 1)
		done <- 7
		outcome, completed, err := AwaitNativeWorker(t, context.Background(), done, decoy)
		if outcome != 7 || !completed || err != nil {
			t.Fatalf("outcome=%d completed=%t err=%v", outcome, completed, err)
		}
	})

	t.Run("names_missing_registration", func(t *testing.T) {
		_, completed, err := AwaitNativeWorker[error](t, canceled, nil, decoy)
		if completed || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "TrackNativeWorker") {
			t.Fatalf("completed=%t err=%v", completed, err)
		}
	})
}
