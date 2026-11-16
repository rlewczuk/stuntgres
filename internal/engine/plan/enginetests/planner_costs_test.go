package enginetests

import (
	"math"
	"testing"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
)

func TestPlannerCostsModel(t *testing.T) {
	index := ids.ObjectAddress{ObjectID: 42}
	for _, tc := range []struct {
		rows, entry, full, hash float64
		method                  plan.ScanMethod
	}{
		{0, .005, 0, .0025, plan.FullScan}, {1, .005, .0125, .0125, plan.FullScan},
		{5, .005, .0625, .0525, plan.HashCandidates}, {1000, .005, 12.5, 10.0025, plan.HashCandidates},
		{5, 1000000, .0625, 2500000.04, plan.FullScan}, {1000, 1000000, 12.5, 500000007.5025, plan.FullScan},
	} {
		c := settings.DefaultPlannerCosts()
		c.IndexTuple = tc.entry
		d := plan.DecideScan(c, tc.rows, 1, index, "h")
		if math.Abs(d.FullCost-tc.full) > 1e-8 || math.Abs(d.HashCost-tc.hash) > 1e-7 || d.Method != tc.method {
			t.Fatal(tc, d)
		}
	}
	for _, tc := range []struct {
		costs  settings.PlannerCosts
		method plan.ScanMethod
	}{
		{settings.PlannerCosts{}, plan.FullScan},
		{settings.PlannerCosts{Tuple: 1}, plan.HashCandidates},
		{settings.PlannerCosts{IndexTuple: 1}, plan.FullScan},
		{settings.PlannerCosts{Operator: 1}, plan.FullScan},
		{settings.PlannerCosts{Tuple: math.MaxFloat64, IndexTuple: math.MaxFloat64 / 2, Operator: math.MaxFloat64 / 4}, plan.HashCandidates},
		{settings.PlannerCosts{Tuple: math.MaxFloat64 / 4, IndexTuple: math.MaxFloat64, Operator: math.MaxFloat64 / 4}, plan.FullScan},
	} {
		d := plan.DecideScan(tc.costs, 1000, 1, index, "h")
		if d.Method != tc.method || math.IsNaN(d.FullCost) || math.IsInf(d.FullCost, 0) || math.IsNaN(d.HashCost) || math.IsInf(d.HashCost, 0) {
			t.Fatal(tc, d)
		}
		if d := plan.DecideScan(tc.costs, 1000, 1, index, ""); d.Method != plan.FullScan {
			t.Fatal("ineligible selected hash", d)
		}
	}
	cheap := settings.PlannerCosts{Tuple: .01, Operator: .0025}
	if !plan.LocalParallelCheaper(cheap, 1000, 2, 2) || plan.LocalParallelCheaper(cheap, 1000, 2, 1) || plan.LocalParallelCheaper(cheap, 0, 2, 2) {
		t.Fatal("worker eligibility")
	}
	for _, mutate := range []func(*settings.PlannerCosts){
		func(c *settings.PlannerCosts) { c.ParallelSetup = 1000000 },
		func(c *settings.PlannerCosts) { c.ParallelTuple = 1000000 },
		func(c *settings.PlannerCosts) { c.MinParallelTableBlocks = 6 }, // ceil(40000/8192)=5.
		func(c *settings.PlannerCosts) { c.ParallelSetup = 6.25 },       // tie: 6.25+12.5/2.
	} {
		c := cheap
		mutate(&c)
		if plan.LocalParallelCheaper(c, 1000, 2, 2) {
			t.Fatal("expensive/tied parallel selected", c)
		}
	}
	cheap.MinParallelTableBlocks = 5
	if !plan.LocalParallelCheaper(cheap, 1000, 2, 2) {
		t.Fatal("inclusive footprint floor")
	}
	huge := settings.PlannerCosts{Tuple: math.MaxFloat64, Operator: math.MaxFloat64}
	if !plan.LocalParallelCheaper(huge, 1000, 2, 2) {
		t.Fatal("overflow manufactured tie")
	}
}
