package sqltype

import (
	"context"
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestBindTemporalPeriodComparison(t *testing.T) {
	types := testTypes()
	lookup := func(id ID) (*Descriptor, bool) {
		d, ok := types[id]
		return d, ok
	}
	ctx := context.Background()

	t.Run("range_coverage", func(t *testing.T) {
		r := types[Int4Range]
		plan, err := BindTemporalPeriodComparison(r.Usage(), r.Usage(), lookup)
		if err != nil {
			t.Fatal(err)
		}
		p1, err := r.Input(ctx, "[1,3)", -1)
		if err != nil {
			t.Fatal(err)
		}
		p2, err := r.Input(ctx, "[3,5)", -1)
		if err != nil {
			t.Fatal(err)
		}
		covered, err := r.Input(ctx, "[2,4)", -1)
		if err != nil {
			t.Fatal(err)
		}
		uncovered, err := r.Input(ctx, "[2,6)", -1)
		if err != nil {
			t.Fatal(err)
		}
		empty, err := r.Input(ctx, "empty", -1)
		if err != nil {
			t.Fatal(err)
		}

		if ok, err := plan.Overlaps(ctx, p1, covered, InputEnvironment{}); err != nil || !ok {
			t.Fatalf("expected overlap: ok=%v err=%v", ok, err)
		}
		if ok, err := plan.Overlaps(ctx, p1, p2, InputEnvironment{}); err != nil || ok {
			t.Fatalf("expected non-overlap: ok=%v err=%v", ok, err)
		}
		if ok, err := plan.Overlaps(ctx, p1, empty, InputEnvironment{}); err != nil || ok {
			t.Fatalf("expected empty non-overlap: ok=%v err=%v", ok, err)
		}
		inter, err := plan.Intersect(ctx, covered, p1, InputEnvironment{})
		if err != nil {
			t.Fatal(err)
		}
		if out, err := r.Output(ctx, inter); err != nil || out != "[2,3)" {
			t.Fatalf("intersect=%q err=%v", out, err)
		}
		if ok, err := plan.ContainedBy(ctx, empty, covered, InputEnvironment{}); err != nil || !ok {
			t.Fatalf("expected empty <@ [2,4): ok=%v err=%v", ok, err)
		}
		if ok, err := plan.CoveredBy(ctx, covered, []Value{p1, p2}, InputEnvironment{}); err != nil || !ok {
			t.Fatalf("expected adjacent union coverage: ok=%v err=%v", ok, err)
		}
		if ok, err := plan.CoveredBy(ctx, uncovered, []Value{p1, p2}, InputEnvironment{}); err != nil || ok {
			t.Fatalf("expected uncovered endpoint rejection: ok=%v err=%v", ok, err)
		}
		if ok, err := plan.CoveredBy(ctx, empty, nil, InputEnvironment{}); err != nil || ok {
			t.Fatalf("expected empty periods slice rejection: ok=%v err=%v", ok, err)
		}
	})

	t.Run("multirange_coverage", func(t *testing.T) {
		mr := types[Int4Multirange]
		plan, err := BindTemporalPeriodComparison(mr.Usage(), mr.Usage(), lookup)
		if err != nil {
			t.Fatal(err)
		}
		p1, err := mr.Input(ctx, "{[1,3),[5,7)}", -1)
		if err != nil {
			t.Fatal(err)
		}
		p2, err := mr.Input(ctx, "{[3,5)}", -1)
		if err != nil {
			t.Fatal(err)
		}
		child, err := mr.Input(ctx, "{[2,6)}", -1)
		if err != nil {
			t.Fatal(err)
		}
		bad, err := mr.Input(ctx, "{[2,8)}", -1)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := plan.CoveredBy(ctx, child, []Value{p1, p2}, InputEnvironment{}); err != nil || !ok {
			t.Fatalf("expected multirange union coverage: ok=%v err=%v", ok, err)
		}
		if ok, err := plan.CoveredBy(ctx, bad, []Value{p1, p2}, InputEnvironment{}); err != nil || ok {
			t.Fatalf("expected uncovered multirange rejection: ok=%v err=%v", ok, err)
		}
	})

	t.Run("type_mismatches", func(t *testing.T) {
		for _, pair := range [][2]ID{
			{Int4Range, DateRange},
			{Int4Range, Int4Multirange},
			{Int4Range, Int4},
		} {
			_, err := BindTemporalPeriodComparison(types[pair[0]].Usage(), types[pair[1]].Usage(), lookup)
			se, ok := err.(*sqlstate.Error)
			if !ok || se.Code != "42804" {
				t.Fatalf("expected 42804 for (%v, %v), got %v", pair[0], pair[1], err)
			}
		}
	})
}
