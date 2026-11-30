package pgcatalog

import (
	"context"
	"errors"
	"testing"
)

func TestInfoRoutineTableUsageCanceled(t *testing.T) {
	produce, ok := ProducerFor(InfoRoutineTableUsageOID)
	if !ok {
		t.Fatal("routine_table_usage producer is not registered")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rows, err := produce(Input{Context: ctx})
	if !errors.Is(err, context.Canceled) || rows != nil {
		t.Fatalf("canceled rows=%v error=%v", rows, err)
	}
}
