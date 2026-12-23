package fixture

import (
	"runtime"
	"runtime/metrics"
	"testing"
	"time"
	"weak"

	"stuntgres"
)

func TestReferenceFixtureQuickModeRepeatedScenario(t *testing.T) {
	first := NewScenario(t)
	second := NewScenario(t)
	if first.Memory == nil || second.Memory == nil {
		t.Fatal("expected initialized native pools for repeated quick-mode scenarios")
	}
	if first.NativeConnector == second.NativeConnector {
		t.Fatal("expected distinct native connectors for repeated scenarios")
	}
}

func TestReferenceFixtureQuickModeBounds(t *testing.T) {
	if got := quickModeConcurrency(); got < 1 || got > 4 {
		t.Fatalf("quickModeConcurrency() = %d, want in [1, 4]", got)
	}
	t.Run("subtest_stays_serial", func(t *testing.T) {
		if enterQuickModeParallel(t, false) {
			t.Fatal("subtest must not enter top-level quick-mode parallelism")
		}
		// QuickModeParallel must also be a no-op inside subtests.
		QuickModeParallel(t)
		if _, loaded := quickParallelTests.Load(t); loaded {
			t.Fatal("QuickModeParallel(t) must not register a subtest")
		}
	})
	if enterQuickModeParallel(t, true) {
		t.Fatal("oracle mode (withPostgres=true) must not enter quick-mode parallelism")
	}
	SerialQuickMode(t)
	if enterQuickModeParallel(t, false) {
		t.Fatal("SerialQuickMode(t) must opt test out of quick-mode parallelism")
	}
	// QuickModeParallel must also respect SerialQuickMode(t) without calling t.Parallel.
	QuickModeParallel(t)
	_ = WithSerialQuickMode()
}

// A finished parallel test must not keep its databases until the package ends.
func TestReferenceFixtureQuickModeReleasesFinishedTest(t *testing.T) {
	SerialQuickMode(t)
	const cleanups = 20 // more than one growth step of the cleanup list
	var connector weak.Pointer[stuntgres.Connector]
	// Registered before the parallel subtest, so it runs after that test has
	// finished, while this test still keeps it, as the package keeps its
	// finished top-level tests. A sibling subtest that waited for it instead
	// would hang with -parallel=1.
	t.Cleanup(func() {
		// A closed pool ends its own goroutine a moment after Close returns.
		for deadline := time.Now().Add(Liveness); connector.Value() != nil; runtime.GC() {
			if time.Now().After(deadline) {
				// Fatal would end this cleanup before the test is reported.
				t.Error("a finished test still holds its native connector")
				return
			}
		}
	})
	t.Run("scenario", func(t *testing.T) {
		holdQuickModeSlot(t)
		pair := NewScenario(t)
		connector = weak.Make(pair.NativeConnector)
		for range cleanups {
			t.Cleanup(func() { runtime.KeepAlive(pair) })
		}
	})
}

// Without a floor, the small heap of a quick-mode package is collected every few
// milliseconds.
func TestReferenceFixtureCollectorFloor(t *testing.T) {
	runtime.GC()
	goal := []metrics.Sample{{Name: "/gc/heap/goal:bytes"}}
	metrics.Read(goal)
	if got := goal[0].Value.Uint64(); got < 2*collectorBallast {
		t.Fatalf("heap goal = %d bytes, want at least %d", got, 2*collectorBallast)
	}
}
