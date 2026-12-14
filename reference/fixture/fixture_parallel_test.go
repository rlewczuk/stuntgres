package fixture

import "testing"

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
