package core_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
)

func TestOperationAnalysisSlotHoldsItsHost(t *testing.T) {
	e := engine.New()
	op, cleanup, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	h, _ := op.Analysis.(*core.BindingHost)
	if h == nil || h.Op != op || h.Engine != e || e.AnalysisHost(op) != h {
		t.Fatalf("analysis slot %#v is not the operation's own host", op.Analysis)
	}
	if literal := (&session.Operation{}); literal.Analysis != nil {
		t.Fatal("an operation literal has an analysis slot")
	}
}

func TestOperationReplaySlot(t *testing.T) {
	op := &session.Operation{}
	allocs := testing.AllocsPerRun(10, func() {
		if core.OperationReplayOrZero(op).Ambient.TableDestination {
			t.Fatal("missing replay state does not read as zero")
		}
	})
	if allocs != 0 || op.ReplaySlot != nil {
		t.Fatalf("reading missing replay state allocated (%v allocs, slot %v)", allocs, op.ReplaySlot)
	}
	r := core.OperationReplay(op)
	r.Ambient.TableDestination = true
	if core.OperationReplay(op) != r || !core.OperationReplayOrZero(op).Ambient.TableDestination {
		t.Fatal("operationReplay did not keep one replay state")
	}
}
