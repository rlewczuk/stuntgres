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
		if err := call.ValidateStoredProvider(); err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing tcn rendering namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.HstoreJSON); installed {
		current, err := currentHstoreJSON(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing hstore JSON namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.HstoreRecord); installed {
		current, err := currentHstoreRecord(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing hstore record namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.HstoreConstruct); installed {
		current, err := currentHstoreConstruct(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing hstore selected namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.HstoreRows); installed {
		current, err := currentHstoreRows(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing hstore rows namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.PgTrgm); installed {
		current, err := currentPgTrgm(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing pg_trgm rendering namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.HstoreArray); installed {
		current, err := currentHstoreArray(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing hstore array namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.IntarraySort); installed {
		current, err := currentIntarraySort(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing intarray sort namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.IntarraySlice); installed {
		current, err := currentIntarraySlice(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing intarray slice namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.IntarraySet); installed {
		current, err := currentIntarraySet(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing intarray set namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.IntarrayQuery); installed {
		current, err := currentIntarrayQuery(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing intarray query namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.LtreeArray); installed {
		current, err := currentLtreeArray(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing ltree array namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.LtreeLtxtquery); installed {
		current, err := currentLtreeLtxtquery(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing ltree ltxtquery namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.LtreeHierarchy); installed {
		current, err := currentLtreeHierarchy(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing ltree hierarchy namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.LtreePath); installed {
		current, err := currentLtreePath(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing ltree path namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := node.(functions.LtreeLquery); installed {
		current, err := currentLtreeLquery(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing ltree lquery namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := citextStringCallOf(node); installed {
		current, err := currentCitextString(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing citext string namespace")
		}
		spec.Name, spec.Namespace, spec.Quote = current.Name(), namespace.Name(), expr.QuoteIdentifier
		return spec, nil
	}
	if call, installed := citextRegexpCallOf(node); installed {
		current, err := currentCitextRegexp(view, call)
		if err != nil {
			return spec, err
		}
		namespace, ok := view.Namespace(current.Namespace())
		if !ok {
			return spec, fmt.Errorf("stuntgres: missing citext regexp namespace")
		}
		spec.Name = current.Name()
		spec.Namespace = namespace.Name()
		spec.Quote = expr.QuoteIdentifier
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
