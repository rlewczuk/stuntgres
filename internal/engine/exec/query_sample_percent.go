package exec

import (
	"context"
	"math"
	"math/rand/v2"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// sampleCutoff validates PostgreSQL's real percentage argument at
// BeginSampleScan time and converts it to the hash cutoff shared by bernoulli.c
// and system.c: rint((PG_UINT32_MAX + 1) * percent / 100). Range validation
// stays in execution, after a NULL REPEATABLE seed reports 2202G.
func sampleCutoff(value sqltype.Value) (uint64, error) {
	percentage, err := value.Float()
	if err != nil {
		return 0, err
	}
	percent := float64(float32(percentage))
	if math.IsNaN(percent) || percent < 0 || percent > 100 {
		return 0, sqlstate.New("2202H", "sample percentage must be between 0 and 100")
	}
	return uint64(math.RoundToEven((1 << 32) * percent / 100)), nil
}

func resetSampleOutput(out *Stage) {
	out.Selection, out.CacheOccurrences, out.OrderValues = nil, nil, nil
	out.Permutation = nil
	out.scanRange, out.scanStart, out.scanEnd = false, 0, 0
}

// selectSampleVisible is the shared percentage-sampler protocol: validate the
// real percentage into PostgreSQL's cutoff, reset the output, drain the child,
// then walk the visible sample spans in source order and keep each span whose
// hash draw falls below the cutoff. span returns the end of the span at start;
// draw returns the span's sampler hash.
func selectSampleVisible(ctx context.Context, out, child *Stage, value sqltype.Value,
	span func(*Stage, int) int, draw func(spanIndex, start int) uint32) error {
	cutoff, err := sampleCutoff(value)
	if err != nil {
		return err
	}
	resetSampleOutput(out)
	if cutoff == 0 {
		out.Selection = []int{}
		return sampleCheckpoint(ctx)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	child.beginRead()
	if err := child.Drain(ctx); err != nil {
		return err
	}
	if err := sampleCheckpoint(ctx); err != nil {
		return err
	}
	out.Source, out.CacheWidth, out.OrderValues = child.Source, child.CacheWidth, child.OrderValues
	if cutoff == 1<<32 {
		selectAllSampledRows(out, child)
		return sampleCheckpoint(ctx)
	}
	population := child.Count()
	selection := []int{}
	var occurrences []int
	if child.CacheWidth != 0 {
		occurrences = []int{}
	}
	spanIndex := 0
	for start := 0; start < population; spanIndex++ {
		if err := sampleCheckpoint(ctx); err != nil {
			return err
		}
		end := span(child, start)
		if uint64(draw(spanIndex, start)) < cutoff {
			for i := start; i < end; i++ {
				selection = append(selection, child.Index(i))
				if child.CacheWidth != 0 {
					occurrences = append(occurrences, child.orderOccurrence(i))
				}
			}
		}
		start = end
	}
	out.Selection = selection
	if child.CacheWidth != 0 {
		out.CacheOccurrences = occurrences
	}
	return sampleCheckpoint(ctx)
}

// selectSamplePercentBernoulli draws each visible row independently, matching
// BERNOULLI's per-tuple coin flip over PostgreSQL's virtual single page.
func selectSamplePercentBernoulli(ctx context.Context, out, child *Stage, value sqltype.Value, seed uint32, _ *rand.Rand) error {
	return selectSampleVisible(ctx, out, child, value,
		func(_ *Stage, start int) int { return start + 1 },
		func(_, start int) uint32 { return sampleTupleHash(0, uint32(start+1), seed) })
}

// selectSamplePercentSystem draws whole visible source groups, the simulated
// analog of PostgreSQL's block selection: a single-segment table is all or
// nothing at intermediate percentages.
func selectSamplePercentSystem(ctx context.Context, out, child *Stage, value sqltype.Value, seed uint32, _ *rand.Rand) error {
	return selectSampleVisible(ctx, out, child, value,
		func(child *Stage, start int) int { return sampleGroupEnd(child, start) },
		func(spanIndex, _ int) uint32 { return sampleBlockHash(uint32(spanIndex), seed) })
}

func selectAllSampledRows(out, child *Stage) {
	out.Selection, out.Permutation = child.Selection, child.Permutation
	out.CacheOccurrences = child.CacheOccurrences
	out.scanRange, out.scanStart, out.scanEnd = child.scanRange, child.scanStart, child.scanEnd
}
