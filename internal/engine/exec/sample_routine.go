package exec

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"

	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// sampleRoutine is the consumed native counterpart of the handler's returned
// method table. The pure method is not another pg_proc invocation and retains
// neither an evaluator nor the handler's temporary trusted subject.
type sampleRoutine struct {
	selectRows func(context.Context, *Stage, *Stage, sqltype.Value, uint32, *rand.Rand) error
}

func initializeSampleRoutine(evaluation *Context, source *plan.SourceNode) (sampleRoutine, error) {
	if source == nil || source.Sample == nil || source.Occurrence < 0 {
		return sampleRoutine{}, fmt.Errorf("stuntgres: missing actual sampling source")
	}
	sample := source.Sample
	// Stored plans retain the original selected declaration across lawful
	// rename/owner/ACL COW. Authenticate that carrier before using the current
	// descriptor; the provider still requires exact current catalog identity.
	if sample.Procedure == nil ||
		evaluation.Catalog.CatalogOwner() == nil ||
		sample.Handler.Domain() != evaluation.Catalog.Domain() ||
		sample.Handler.Epoch != evaluation.Catalog.Epoch() ||
		sample.Handler.Address != sample.Procedure.Address() {
		return sampleRoutine{}, ids.ErrCatalogReplaced
	}
	procedure, err := routine.ValidateStoredRoutineDescriptor(evaluation.Catalog, sample.Procedure)
	if err != nil {
		return sampleRoutine{}, err
	}
	recipe, err := extension.SamplingRecipeOf(evaluation.Catalog, procedure)
	if err != nil {
		return sampleRoutine{}, err
	}
	if sample.Argument == nil || sample.Argument.ResultUsage().Type == nil || sample.Argument.ResultUsage().Type.ID() != recipe.Argument {
		return sampleRoutine{}, fmt.Errorf("stuntgres: invalid sampling argument recipe")
	}
	site := DirectRoutineInitializationSite{
		Routine:    procedure,
		Reference:  sample.Handler,
		Purpose:    DirectSample,
		Source:     source.Ref,
		Occurrence: uint32(source.Occurrence),
	}
	if err := BeginDirectRoutineInitialization(evaluation, site); err != nil {
		return sampleRoutine{}, err
	}
	token, err := evaluation.EnterInitializedDirectRoutine(site)
	if err != nil {
		return sampleRoutine{}, err
	}
	defer token.Leave()
	// GetTsmRoutine passes an internal pointer datum with isnull=false, even
	// though the pointer is NULL. STRICT therefore still invokes the handler.
	// nodeSamplescan retains its returned table before evaluating SQL arguments;
	// raw scan methods and rescans are not further handler invocations.
	switch recipe.Kind {
	case extension.SamplingRows:
		return sampleRoutine{selectRows: selectSampleCount}, nil
	case extension.SamplingTime:
		return sampleRoutine{selectRows: selectSampleDuration}, nil
	case extension.SamplingBernoulli:
		return sampleRoutine{selectRows: selectSamplePercentBernoulli}, nil
	case extension.SamplingSystem:
		return sampleRoutine{selectRows: selectSamplePercentSystem}, nil
	default:
		return sampleRoutine{}, fmt.Errorf("stuntgres: unsupported sampling method")
	}
}

func selectSampleCount(ctx context.Context, out, child *Stage, value sqltype.Value, _ uint32, rng *rand.Rand) error {
	count, err := value.Integer()
	if err != nil {
		return err
	}
	if count < 0 {
		return sqlstate.New("2202H", "sample size must not be negative")
	}
	return selectSampleRows(ctx, out, child, count, rng)
}

func selectSampleDuration(ctx context.Context, out, child *Stage, value sqltype.Value, _ uint32, _ *rand.Rand) error {
	millis, err := value.Float()
	if err != nil {
		return err
	}
	if millis < 0 || math.IsNaN(millis) {
		return sqlstate.New("2202H", "sample collection time must not be negative")
	}
	// Nonzero time sampling consumes the initialized child and its read lease.
	if millis != 0 {
		child.beginRead()
	}
	return selectSampleTime(ctx, out, child, millis)
}
