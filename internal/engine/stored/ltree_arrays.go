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

func validateCapturedLtreeArray(call functions.LtreeArray, captured *catalog.Procedure) error {
	if err := call.Validate(); err != nil {
		return err
	}
	symbol := extension.LtreeArrayProcedureSymbol(call.Operation)
	signature := catalog.ProcedureSignature(fmt.Sprintf("%d,%d", call.Formals[0].ID(), call.Formals[1].ID()))
	if captured == nil ||
		call.RoutineReference != captured ||
		captured.Revision() == 0 ||
		call.Ref.Address != captured.Address() ||
		captured.Implementation != extension.StockLtree ||
		captured.Builtin != nil ||
		captured.SQL != nil ||
		captured.Foreign != nil ||
		captured.RoutineKind != catalog.FunctionRoutine ||
		!captured.Strict ||
		captured.Volatility != expr.Immutable ||
		captured.Signature != signature ||
		sqltype.ID(captured.Result) != call.Usage.Type.ID() ||
		captured.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: symbol, Binary: "$libdir/ltree", HasBinary: true}) ||
		captured.Installed != (catalog.InstalledRoutineDeclaration{}) {
		return fmt.Errorf("stuntgres: invalid captured ltree array declaration")
	}
	return nil
}

func validateLtreeArrayDeclaration(
	view catalog.Read,
	original *catalog.Procedure,
	call functions.LtreeArray,
	types func(*sqltype.Descriptor) *sqltype.Descriptor,
) (*catalog.Procedure, error) {
	invalid := func() (*catalog.Procedure, error) {
		return nil, fmt.Errorf("stuntgres: invalid stored ltree array authority")
	}
	if call.Ref.Epoch != view.Epoch() {
		return invalid()
	}
	current, symbol, err := currentInstalledProcedure(view, call.Ref, original)
	if err != nil {
		return nil, err
	}
	if current.Implementation != extension.StockLtree || symbol != extension.LtreeArrayProcedureSymbol(call.Operation) {
		return invalid()
	}
	if err := extension.StockLtree.ValidateProcedure(view, current); err != nil {
		return nil, err
	}
	operation, ok := extension.LtreeArrayProcedure(view, current)
	if !ok || operation != call.Operation {
		return invalid()
	}
	installation, ok := catalog.OriginInstallation(current)
	if !ok ||
		int(call.Member) != extension.LtreeArrayProcedureStart+int(call.Operation) ||
		current.Origin.Declaration != int(call.Member) ||
		installation.Members[call.Member] != current.Address() {
		return invalid()
	}
	for i, formal := range call.Formals {
		mapped := types(formal)
		actual, ok := view.LookupType(mapped.ID())
		if !ok || actual != mapped || types(call.Args[i].ResultUsage().Type) != mapped {
			return invalid()
		}
	}
	result, ok := view.LookupType(sqltype.ID(current.Result))
	if !ok || result != types(call.Usage.Type) || call.Operation.Validate(types(call.Formals[0]), types(call.Formals[1]), result) != nil {
		return invalid()
	}
	signature := catalog.ProcedureSignature(fmt.Sprintf("%d,%d", types(call.Formals[0]).ID(), types(call.Formals[1]).ID()))
	if current.Signature != signature {
		return invalid()
	}
	return current, nil
}

func remapLtreeArrayRoutine(
	view catalog.Read,
	reader catalog.DefinitionReader,
	captured, original *catalog.Procedure,
	call functions.LtreeArray,
	types func(*sqltype.Descriptor) *sqltype.Descriptor,
) error {
	if captured == nil || original == nil || captured.Revision() != original.Revision() {
		return fmt.Errorf("stuntgres: invalid remapped ltree array original")
	}
	source := call
	source.Ref.Address = captured.Address()
	if err := validateCapturedLtreeArray(source, captured); err != nil {
		return err
	}
	descriptor, _ := catalog.DescriptorAt(view, reader, call.Ref.Address)
	current, ok := descriptor.(*catalog.Procedure)
	if !ok || !routine.SameRoutineDeclaration(current, original) {
		return fmt.Errorf("stuntgres: missing remapped ltree array declaration")
	}
	_, err := validateLtreeArrayDeclaration(view, original, call, types)
	return err
}

func currentLtreeArray(view catalog.Read, call functions.LtreeArray) (*catalog.Procedure, error) {
	original, ok := call.RoutineReference.(*catalog.Procedure)
	if !ok {
		return nil, fmt.Errorf("stuntgres: invalid ltree array original")
	}
	if err := validateCapturedLtreeArray(call, original); err != nil {
		return nil, err
	}
	return validateLtreeArrayDeclaration(view, original, call, func(t *sqltype.Descriptor) *sqltype.Descriptor { return t })
}
