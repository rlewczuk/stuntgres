package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
)

// A renderable node's provider symbol is immutable executable syntax. Only a
// genuinely relabelled declaration replaces it with its checked current SQL
// identity; unchanged provider formatting remains byte-for-byte unchanged.
func currentRoutineRendering(view catalog.Read, node expr.Expr, spec expr.Rendering) (expr.Rendering, error) {
	if call, installed := node.(functions.Tcn); installed {
		captured, err := routine.ExpressionRoutineDescriptor(call)
		if err != nil {
			return spec, err
		}
		if captured == nil || extension.TcnProviderOf(captured) != extension.StockTcn {
			return spec, fmt.Errorf("stuntgres: invalid tcn rendering identity")
		}
		current, err := routine.ValidateStoredRoutineDescriptor(view, captured)
		if err != nil {
			return spec, err
		}
		symbol, err := extension.ProcedureSymbol(view, current)
		if err != nil {
			return spec, err
		}
		if symbol != "triggered_change_notification" {
			return spec, fmt.Errorf("stuntgres: invalid tcn rendering symbol")
		}
		if err := call.Validate(); err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing tcn rendering namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if current, missingNsErr, matched, err := currentRenderingProcedure(view, node); matched {
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("%s", missingNsErr)
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.IsnValidation); installed {
		captured, err := routine.ExpressionRoutineDescriptor(call)
		if err != nil {
			return spec, err
		}
		current, err := routine.ValidateStoredRoutineDescriptor(view, captured)
		if err != nil {
			return spec, err
		}
		capture, ok := isnCaptureOf(call)
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing ISN validation rendering")
		}
		if err := validateIsnCaptureProcedure(view, current, capture); err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing ISN validation namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	captured, err := routine.ExpressionRoutineDescriptor(node)
	if err != nil || captured == nil {
		return spec, err
	}
	cast, installedCast := node.(functions.CastRoutine)
	if captured.Builtin == nil && !installedCast {
		return spec, nil
	}
	current, err := routine.ValidateStoredRoutineDescriptor(view, captured)
	if err != nil {
		return spec, err
	}
	if captured.Builtin != nil {
		if current.Name() == current.Builtin.Identity.Name &&
			current.Namespace() == (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}) {
			return spec, nil
		}
	} else {
		symbol, err := extension.ProcedureSymbol(view, current)
		if err != nil {
			return spec, err
		}
		if extension.IsnProviderOf(current) == extension.StockIsn {
			capture, ok := isnCaptureOf(cast)
			if !ok {
				return spec, fmt.Errorf("stuntgres: invalid ISN cast rendering")
			}
			if err := validateIsnCaptureProcedure(view, current, capture); err != nil {
				return spec, err
			}
		} else {
			if extension.CitextProviderOf(current) != extension.StockCitext ||
				symbol != "citext" ||
				cast.Count != 1 ||
				current.Signature != extension.CitextSignature(cast.Formals[0]) ||
				current.Result != ids.OID(cast.Result) {
				return spec, fmt.Errorf("stuntgres: invalid installed cast rendering identity")
			}
			if err := extension.StockCitext.ValidateProcedure(view, current); err != nil {
				return spec, err
			}
		}
		if err := cast.ValidateStoredProvider(); err != nil {
			return spec, err
		}
	}
	namespace, ok := view.Namespace(current.Namespace())
	if !ok {
		return spec, fmt.Errorf("stuntgres: missing routine rendering namespace")
	}
	spec.Form = expr.FormCall
	spec.Name, spec.Replay.Name = current.Name(), current.Name()
	spec.Namespace = namespace.Name()
	spec.Pieces, spec.Replay.Pieces = nil, nil
	spec.Quote = expr.QuoteIdentifier
	return spec, nil
}

func currentRenderingProcedure(view catalog.Read, node expr.Expr) (*catalog.Procedure, string, bool, error) {
	switch call := node.(type) {
	case functions.HstoreJSON:
		current, err := currentHstoreJSON(view, call)
		return current, "stuntgres: missing hstore JSON namespace", true, err
	case functions.HstoreRecord:
		current, err := currentHstoreRecord(view, call)
		return current, "stuntgres: missing hstore record namespace", true, err
	case functions.HstoreConstruct:
		current, err := currentHstoreConstruct(view, call)
		return current, "stuntgres: missing hstore selected namespace", true, err
	case functions.HstoreRows:
		current, err := currentHstoreRows(view, call)
		return current, "stuntgres: missing hstore rows namespace", true, err
	case functions.PgTrgm:
		current, err := currentPgTrgm(view, call)
		return current, "stuntgres: missing pg_trgm rendering namespace", true, err
	case functions.HstoreArray:
		current, err := currentHstoreArray(view, call)
		return current, "stuntgres: missing hstore array namespace", true, err
	case functions.IntarraySort:
		current, err := currentIntarraySort(view, call)
		return current, "stuntgres: missing intarray sort namespace", true, err
	case functions.IntarraySlice:
		current, err := currentIntarraySlice(view, call)
		return current, "stuntgres: missing intarray slice namespace", true, err
	case functions.IntarraySet:
		current, err := currentIntarraySet(view, call)
		return current, "stuntgres: missing intarray set namespace", true, err
	case functions.IntarrayQuery:
		current, err := currentIntarrayQuery(view, call)
		return current, "stuntgres: missing intarray query namespace", true, err
	case functions.LtreeArray:
		current, err := currentLtreeArray(view, call)
		return current, "stuntgres: missing ltree array namespace", true, err
	case functions.LtreeLtxtquery:
		current, err := currentLtreeLtxtquery(view, call)
		return current, "stuntgres: missing ltree ltxtquery namespace", true, err
	case functions.LtreeHierarchy:
		current, err := currentLtreeHierarchy(view, call)
		return current, "stuntgres: missing ltree hierarchy namespace", true, err
	case functions.LtreePath:
		current, err := currentLtreePath(view, call)
		return current, "stuntgres: missing ltree path namespace", true, err
	case functions.LtreeLquery:
		current, err := currentLtreeLquery(view, call)
		return current, "stuntgres: missing ltree lquery namespace", true, err
	case functions.OpaqueTypeIO:
		current, err := currentOpaqueTypeIO(view, call)
		return current, "stuntgres: missing opaque I/O namespace", true, err
	}
	if call, installed := citextStringCallOf(node); installed {
		current, err := currentCitextString(view, call)
		return current, "stuntgres: missing citext string namespace", true, err
	}
	if call, installed := citextRegexpCallOf(node); installed {
		current, err := currentCitextRegexp(view, call)
		return current, "stuntgres: missing citext regexp namespace", true, err
	}
	return nil, "", false, nil
}
