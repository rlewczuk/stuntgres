package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

func intarrayQuerySignature(formals [2]*sqltype.Descriptor) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(fmt.Sprintf("%d,%d", formals[0].ID(), formals[1].ID()))
}

func validateCapturedIntarrayQuery(call functions.IntarrayQuery, captured *catalog.Procedure) error {
	if err := call.Validate(); err != nil {
		return err
	}
	invalid := func() error { return fmt.Errorf("stuntgres: invalid captured intarray query declaration") }
	if captured == nil || call.RoutineReference != captured || captured.Revision() == 0 {
		return invalid()
	}
	member := extension.IntarrayQueryProcedureStart + int(call.Operation)
	installation, ok := catalog.OriginInstallation(captured)
	if !ok || installation.Implementation != extension.StockIntarray || !extension.ValidIntarrayMemberCount(len(installation.Members)) ||
		int(call.Member) != member || captured.Origin.Declaration != member {
		return invalid()
	}
	released, ok := installation.Declarations[member].(*catalog.Procedure)
	symbol := extension.IntarrayQueryProcedureSymbol(call.Operation)
	if !ok || released == nil ||
		captured.Implementation != extension.StockIntarray ||
		captured.Builtin != nil || captured.SQL != nil || captured.Foreign != nil ||
		captured.RoutineKind != catalog.FunctionRoutine || !captured.Strict || captured.Volatility != expr.Immutable ||
		captured.Signature != released.Signature || captured.Signature != intarrayQuerySignature(call.Formals) ||
		captured.Result != released.Result || sqltype.ID(captured.Result) != call.Usage.Type.ID() ||
		captured.Parallel != released.Parallel ||
		captured.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: symbol, Binary: "$libdir/_int", HasBinary: true}) ||
		captured.Installed != released.Installed {
		return invalid()
	}
	return nil
}

func validateIntarrayQueryDeclaration(
	view catalog.Read,
	original *catalog.Procedure,
	call functions.IntarrayQuery,
	formals [2]*sqltype.Descriptor,
	result *sqltype.Descriptor,
) (*catalog.Procedure, error) {
	invalid := func() (*catalog.Procedure, error) {
		return nil, fmt.Errorf("stuntgres: invalid stored intarray query authority")
	}
	if call.Ref.Epoch != view.Epoch() {
		return invalid()
	}
	current, symbol, err := currentInstalledProcedure(view, call.Ref, original)
	if err != nil {
		return nil, err
	}
	if current.Implementation != extension.StockIntarray || symbol != extension.IntarrayQueryProcedureSymbol(call.Operation) ||
		current.Origin == nil || current.Origin.Declaration != int(call.Member) {
		return invalid()
	}
	if err := call.Operation.Validate(formals[0], formals[1], result); err != nil {
		return nil, err
	}
	for _, formal := range formals {
		actual, ok := view.LookupType(formal.ID())
		if !ok || actual != formal {
			return invalid()
		}
	}
	actual, ok := view.LookupType(sqltype.ID(current.Result))
	if !ok || actual != result || current.Signature != intarrayQuerySignature(formals) {
		return invalid()
	}
	return current, nil
}

func remapIntarrayQueryRoutine(
	view catalog.Read,
	reader catalog.DefinitionReader,
	captured, original *catalog.Procedure,
	call functions.IntarrayQuery,
	types func(*sqltype.Descriptor) *sqltype.Descriptor,
) error {
	if captured == nil || original == nil || captured.Revision() != original.Revision() {
		return fmt.Errorf("stuntgres: invalid remapped intarray query original")
	}
	if err := validateCapturedIntarrayQuery(call, captured); err != nil {
		return err
	}
	descriptor, _ := catalog.DescriptorAt(view, reader, call.Ref.Address)
	current, ok := descriptor.(*catalog.Procedure)
	if !ok || !routine.SameRoutineDeclaration(current, original) {
		return fmt.Errorf("stuntgres: missing remapped intarray query declaration")
	}
	formals := [2]*sqltype.Descriptor{types(call.Formals[0]), types(call.Formals[1])}
	// An unchanged source generation cannot own a revision from a future root.
	// An imported generation retains its source revision, not the target's.
	if original == captured && formals == call.Formals && original.Revision() > current.Revision() {
		return fmt.Errorf("stuntgres: future intarray query declaration")
	}
	_, err := validateIntarrayQueryDeclaration(view, original, call, formals, types(call.Usage.Type))
	return err
}

func currentIntarrayQuery(view catalog.Read, call functions.IntarrayQuery) (*catalog.Procedure, error) {
	original, _ := call.RoutineReference.(*catalog.Procedure)
	if err := validateCapturedIntarrayQuery(call, original); err != nil {
		return nil, err
	}
	return validateIntarrayQueryDeclaration(view, original, call, call.Formals, call.Usage.Type)
}
