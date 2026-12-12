package plan

import (
	"math"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
)

type ScanMethod uint8

const (
	FullScan ScanMethod = iota
	HashCandidates
	BloomCandidates
	BtreeGiSTCandidates
	GINTrigramCandidates
	GiSTTrigramCandidates
	GiSTTrigramOrder
	LtreeArrayGiSTCandidates
)

// ScanDecision owns only detached facts. Estimates are display-saturated only
// after comparing normalized work, so enormous valid settings do not cause ties.
type ScanDecision struct {
	Method                              ScanMethod
	Index                               ids.ObjectAddress
	IndexName                           string
	FullCost, HashCost                  float64
	FullStartup, HashStartup            float64
	FullScore, HashScore                float64
	BloomCost, BloomStartup, BloomScore float64
	candidateWork                       float64 // Unsaturated normalized work for method comparisons.
}

func (d ScanDecision) Cost() float64 {
	if d.Method == BloomCandidates {
		return d.BloomCost
	}
	if d.Method == HashCandidates {
		return d.HashCost
	}
	return d.FullCost
}

func DecideScan(c settings.PlannerCosts, rows, fraction float64, index ids.ObjectAddress, name string) ScanDecision {
	rows = max(0, rows)
	// Zero asks for very few rows, not an empty cursor.
	if fraction == 0 {
		fraction = 1e-10
	}
	scale := max(c.Tuple, c.IndexTuple, c.Operator)
	d := ScanDecision{Index: index, IndexName: name}
	if scale == 0 {
		return d
	}
	tuple, entry, operator := c.Tuple/scale, c.IndexTuple/scale, c.Operator/scale
	// One predicate per scanned row; one lookup, then entry equality and
	// original predicate recheck for each conservatively estimated candidate.
	full := rows * (tuple + operator)
	hash := operator + rows/2*(entry+tuple+2*operator)
	fullScore := fraction * full
	hashScore := operator + fraction*(hash-operator)
	if name != "" && hashScore < fullScore {
		d.Method = HashCandidates
	}
	d.FullCost = displayPlannerCost(full, scale)
	d.HashCost = displayPlannerCost(hash, scale)
	d.HashStartup = displayPlannerCost(operator, scale)
	d.FullScore = displayPlannerCost(fullScore, scale)
	d.HashScore = displayPlannerCost(hashScore, scale)
	d.candidateWork = hashScore
	return d
}

func (d ScanDecision) CandidateScore() float64 {
	return d.candidateWork
}

func DecideBloomScan(c settings.PlannerCosts, rows, fraction float64, index ids.ObjectAddress, name string, words, probes int) ScanDecision {
	d := DecideScan(c, rows, fraction, ids.ObjectAddress{}, "")
	d.Index, d.IndexName = index, name
	scale := max(c.Tuple, c.IndexTuple, c.Operator)
	if scale == 0 {
		return d
	}
	if fraction == 0 {
		fraction = 1e-10
	}
	rows = max(0, rows)
	tuple, entry, operator := c.Tuple/scale, c.IndexTuple/scale, c.Operator/scale
	startup := float64(probes) * operator
	work := rows*(entry+float64(words)*operator) + rows/2*(tuple+operator)
	d.BloomStartup = displayPlannerCost(startup, scale)
	d.BloomCost = displayPlannerCost(startup+work, scale)
	d.BloomScore = displayPlannerCost(startup+fraction*work, scale)
	d.candidateWork = startup + fraction*work
	if startup+fraction*work < fraction*rows*(tuple+operator) {
		d.Method = BloomCandidates
	}
	return d
}

// BtreeRangeScanScore compares an already bounded native range with a heap
// scan, using unsaturated work for both the decision and index tie-breaking.
func BtreeRangeScanScore(c settings.PlannerCosts, fraction float64, rows, probes, span int) (float64, bool) {
	scale := max(c.Tuple, c.IndexTuple, c.Operator)
	if scale == 0 {
		return 0, false
	}
	if fraction == 0 {
		fraction = 1
	}
	tuple, entry, operator := c.Tuple/scale, c.IndexTuple/scale, c.Operator/scale
	full := fraction * float64(rows) * (tuple + operator)
	// The entire span is validated before fetching any rows; only demanded
	// candidates pay the heap fetch and residual qualification.
	work := float64(probes)*operator + float64(span)*(entry+fraction*(tuple+operator))
	return work, work < full
}

func displayPlannerCost(normalized, scale float64) float64 {
	if normalized == 0 || scale == 0 {
		return 0
	}
	if normalized >= ExplainEstimateLimit/scale {
		return ExplainEstimateLimit
	}
	return normalized * scale
}

// LocalParallelCheaper uses a logical header plus value slots, not physical disk size
// or measured allocations. The worker owner supplies its existing safety count.
func LocalParallelCheaper(c settings.PlannerCosts, rows float64, columns, workers int) bool {
	rows = max(0, rows)
	blocks := math.Ceil(rows * (24 + 8*float64(columns)) / 8192)
	if workers < 2 || blocks < c.MinParallelTableBlocks {
		return false
	}
	scale := max(c.Tuple, c.Operator, c.ParallelSetup, c.ParallelTuple)
	if scale == 0 {
		return false
	}
	work := rows * (c.Tuple/scale + c.Operator/scale)
	parallel := c.ParallelSetup/scale + work/float64(workers) + rows*(c.ParallelTuple/scale)
	return parallel < work
}
