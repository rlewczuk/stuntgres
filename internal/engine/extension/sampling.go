package extension

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// SamplingKind names one closed native sampler capability.
type SamplingKind uint8

const (
	SamplingRows SamplingKind = iota + 1
	SamplingTime
	SamplingBernoulli
	SamplingSystem
)

// SamplingRecipe is the method's SQL argument type and native sampler.
type SamplingRecipe struct {
	Argument sqltype.ID
	Kind     SamplingKind
}

// Repeatable reports whether PostgreSQL's method accepts REPEATABLE. The stock
// system_rows/system_time handlers advertise repeatable_across_queries false;
// only the two built-in methods accept a seed.
func (r SamplingRecipe) Repeatable() bool {
	return r.Kind == SamplingBernoulli || r.Kind == SamplingSystem
}

// SamplingRecipeOf authenticates the complete installed declaration before
// selecting a closed engine sampling recipe. Mutable SQL names, a matching
// signature, copied extension membership or a forged built-in declaration do
// not confer execution authority.
func SamplingRecipeOf(v catalog.Read, procedure *catalog.Procedure) (SamplingRecipe, error) {
	if recipe, ok := builtinSamplingRecipe(v, procedure); ok {
		return recipe, nil
	}
	symbol, err := ProcedureSymbol(v, procedure)
	if err != nil {
		return SamplingRecipe{}, err
	}
	switch {
	case procedure.Implementation == StockSystemRows && symbol == "tsm_system_rows_handler":
		return SamplingRecipe{Argument: sqltype.Int8, Kind: SamplingRows}, nil
	case procedure.Implementation == stockSystemTime && symbol == "tsm_system_time_handler":
		return SamplingRecipe{Argument: sqltype.Float8, Kind: SamplingTime}, nil
	default:
		return SamplingRecipe{}, fmt.Errorf("stuntgres: invalid sampling handler capability")
	}
}

// builtinSamplingRecipe admits the two pg_proc.dat built-in TABLESAMPLE method
// handlers. Their declarations are fixed engine facts with no provider body;
// the descriptor must still be the installed declaration at that identity, so
// a copied or edited declaration never mints sampler authority.
func builtinSamplingRecipe(v catalog.Read, procedure *catalog.Procedure) (SamplingRecipe, bool) {
	if procedure == nil {
		return SamplingRecipe{}, false
	}
	declaration := procedure.Builtin
	if declaration == nil || procedure.Implementation != nil || v.CatalogOwner() == nil || v.Get(procedure.Address()) != procedure {
		return SamplingRecipe{}, false
	}
	identity := declaration.Identity
	if identity.Namespace != ids.PGCatalogNamespaceOID ||
		identity.Signature != "2281" ||
		declaration.Kind != catalog.FunctionRoutine ||
		declaration.Result != 3310 ||
		!declaration.Strict ||
		declaration.Strict != procedure.Strict ||
		declaration.Volatility != expr.Volatile ||
		procedure.Volatility != declaration.Volatility ||
		declaration.Parallel != 's' ||
		declaration.Variadic != 0 ||
		declaration.Defaults != 0 ||
		declaration.Providers != 0 ||
		declaration.Outputs != nil ||
		procedure.Address().ObjectID != identity.ID ||
		procedure.Signature != identity.Signature ||
		procedure.Result != declaration.Result ||
		procedure.RoutineKind != declaration.Kind {
		return SamplingRecipe{}, false
	}
	switch identity.ID {
	case 3313:
		if identity.Name != "bernoulli" {
			return SamplingRecipe{}, false
		}
		return SamplingRecipe{Argument: sqltype.Float4, Kind: SamplingBernoulli}, true
	case 3314:
		if identity.Name != "system" {
			return SamplingRecipe{}, false
		}
		return SamplingRecipe{Argument: sqltype.Float4, Kind: SamplingSystem}, true
	default:
		return SamplingRecipe{}, false
	}
}
