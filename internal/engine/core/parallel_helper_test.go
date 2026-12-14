package core_test

import (
	"runtime"
	"sync"
	"testing"
)

var (
	coreParallelSlotsOnce sync.Once
	coreParallelSlots     chan struct{}
)

// coreParallel marks a top-level core_test function parallel under a bounded
// per-package semaphore so heavy core tests overlap without unbounded RSS.
func coreParallel(t *testing.T) {
	t.Helper()
	t.Parallel()
	coreParallelSlotsOnce.Do(func() {
		n := runtime.GOMAXPROCS(0)
		if n > 8 {
			n = 8
		}
		if n < 1 {
			n = 1
		}
		coreParallelSlots = make(chan struct{}, n)
	})
	coreParallelSlots <- struct{}{}
	t.Cleanup(func() { <-coreParallelSlots })
}
