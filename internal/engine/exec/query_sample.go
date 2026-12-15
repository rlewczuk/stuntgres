package exec

import (
	"context"
	"math/rand/v2"
	"sort"

	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

func sampledSource(node plan.Node) bool {
	source, ok := node.(*plan.SourceNode)
	return ok && source.Sample != nil
}

func openSampleStage(ctx context.Context, state *State, n *plan.SourceNode) (Stage, error) {
	evaluation := state.Evaluation(ctx)
	method, err := initializeSampleRoutine(&evaluation, n)
	evaluation.Context = nil
	if err != nil {
		return Stage{}, err
	}
	value, err := sampleArgument(ctx, state, n.Sample)
	if err != nil {
		return Stage{}, err
	}
	// Without REPEATABLE PostgreSQL selects one random seed per plan start and
	// reuses it across rescans; a REPEATABLE expression is evaluated on every
	// scan and converted with hashfloat8. The reservoir RNG is only consumed by
	// the stock rows/time methods, which do not accept REPEATABLE.
	base := rand.Uint32()
	seed := func(ctx context.Context) (uint32, error) {
		return sampleSeed(ctx, state, n.Sample, base)
	}
	scanSeed, err := seed(ctx)
	if err != nil {
		return Stage{}, err
	}
	rng := rand.New(rand.NewPCG(uint64(scanSeed), uint64(scanSeed)^0x9e3779b97f4a7c15))
	child, err := initializeRelationSource(ctx, state, n)
	if err != nil {
		return Stage{}, err
	}
	out := Stage{Source: child.Source, Columns: n.Schema(), Finish: child.Close, Pending: child.Pending}
	if err := method.selectRows(ctx, &out, &child, value, scanSeed, rng); err != nil {
		_ = out.Close()
		return Stage{}, err
	}
	out.Reset = func(ctx context.Context, out *Stage) (bool, error) {
		changed, err := child.Rewind(ctx)
		if err != nil || !changed {
			return changed, err
		}
		// A changed child starts a new scan with the retained method table, not
		// another handler invocation. No execution state is written into the
		// accepted expression, procedure or schema.
		value, err := sampleArgument(ctx, state, n.Sample)
		if err != nil {
			return false, err
		}
		scanSeed, err := seed(ctx)
		if err != nil {
			return false, err
		}
		rng := rand.New(rand.NewPCG(uint64(scanSeed), uint64(scanSeed)^0x9e3779b97f4a7c15))
		out.Done = false
		return true, method.selectRows(ctx, out, &child, value, scanSeed, rng)
	}
	return out, nil
}

func sampleArgument(ctx context.Context, state *State, sample *plan.TableSample) (sqltype.Value, error) {
	evaluation := state.Evaluation(ctx)
	value, err := sample.Argument.Eval(&evaluation)
	evaluation.Context = nil
	if err != nil {
		return sqltype.Value{}, err
	}
	if value.IsNull() {
		return sqltype.Value{}, sqlstate.New("2202H", "TABLESAMPLE parameter cannot be null")
	}
	return value, sampleCheckpoint(ctx)
}

// sampleSeed evaluates a REPEATABLE expression at scan start and converts it
// with PostgreSQL's hashfloat8, which canonicalizes both signed zeros and every
// NaN. Without REPEATABLE the stage's one random uint32 seed is reused.
func sampleSeed(ctx context.Context, state *State, sample *plan.TableSample, random uint32) (uint32, error) {
	if sample.Seed == nil {
		return random, nil
	}
	evaluation := state.Evaluation(ctx)
	value, err := sample.Seed.Eval(&evaluation)
	evaluation.Context = nil
	if err != nil {
		return 0, err
	}
	if value.IsNull() {
		return 0, sqlstate.New("2202G", "TABLESAMPLE REPEATABLE parameter cannot be null")
	}
	seed, err := value.Float()
	if err != nil {
		return 0, err
	}
	return sampleSeedHash(seed), nil
}

// Reservoir entries are visible Stage occurrences, never raw version offsets.
// The finite visible population bounds every conversion and allocation. No
// physical heap-block distribution or cross-execution seed is promised here.
func selectSampleRows(ctx context.Context, out, child *Stage, count int64, rng *rand.Rand) error {
	out.Selection, out.CacheOccurrences, out.OrderValues = nil, nil, nil
	out.Permutation = nil
	out.scanRange, out.scanStart, out.scanEnd = false, 0, 0
	if count == 0 {
		out.Selection = []int{}
		return sampleCheckpoint(ctx)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Positive sampling consumes the child; initialization and zero sampling
	// do not. Empty sources remain ineligible, and hierarchy Drain reaches
	// each physical segment through its existing stage-local frontier.
	child.beginRead()
	if err := child.Drain(ctx); err != nil {
		return err
	}
	if err := sampleCheckpoint(ctx); err != nil {
		return err
	}
	out.Source, out.CacheWidth, out.OrderValues = child.Source, child.CacheWidth, child.OrderValues
	population := child.Count()
	if count >= int64(population) {
		out.Selection, out.Permutation = child.Selection, child.Permutation
		out.CacheOccurrences = child.CacheOccurrences
		out.scanRange, out.scanStart, out.scanEnd = child.scanRange, child.scanStart, child.scanEnd
		return sampleCheckpoint(ctx)
	}
	// A hierarchy represents separately sampled physical RTEs, not one
	// reservoir over their concatenation. Security-filtered occurrences still
	// retain their original physical references and contiguous source groups.
	size := 0
	for start := 0; start < population; {
		if err := sampleCheckpoint(ctx); err != nil {
			return err
		}
		end := sampleGroupEnd(child, start)
		size += int(min(count, int64(end-start)))
		start = end
	}
	if size == population {
		out.Selection, out.Permutation = child.Selection, child.Permutation
		out.CacheOccurrences = child.CacheOccurrences
		out.scanRange, out.scanStart, out.scanEnd = child.scanRange, child.scanStart, child.scanEnd
		return sampleCheckpoint(ctx)
	}
	out.Selection = make([]int, size)
	if child.CacheWidth != 0 {
		out.CacheOccurrences = make([]int, size)
	}
	base := 0
	for start := 0; start < population; {
		if err := sampleCheckpoint(ctx); err != nil {
			return err
		}
		end := sampleGroupEnd(child, start)
		kept := int(min(count, int64(end-start)))
		for i := start; i < end; i++ {
			if err := sampleCheckpoint(ctx); err != nil {
				return err
			}
			slot := i - start
			if slot >= kept {
				slot = rng.IntN(slot + 1)
			}
			if slot < kept {
				out.Selection[base+slot] = child.Index(i)
				if child.CacheWidth != 0 {
					out.CacheOccurrences[base+slot] = child.orderOccurrence(i)
				}
			}
		}
		base += kept
		start = end
	}
	return sampleCheckpoint(ctx)
}

// Source opening and row security preserve physical-source order. Find group
// boundaries over visible Stage ordinals without allocating a parallel map or
// changing shared visibility/layout vectors.
func sampleGroupEnd(child *Stage, start int) int {
	if child.Source.Inheritance.Segments == nil {
		return child.Count()
	}
	ref := child.Source.PhysicalRef(child.Index(start))
	return start + sort.Search(child.Count()-start, func(offset int) bool {
		return child.Source.PhysicalRef(child.Index(start+offset)) != ref
	})
}
