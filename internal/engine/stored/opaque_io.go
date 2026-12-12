package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

func currentOpaqueTypeIO(view catalog.Read, call functions.OpaqueTypeIO) (*catalog.Procedure, error) {
	if err := call.Validate(); err != nil {
		return nil, err
	}
	captured, ok := call.RoutineReference.(*catalog.Procedure)
	if !ok {
		return nil, fmt.Errorf("stuntgres: invalid opaque I/O original")
	}
	if captured.Address() != call.Ref.Address {
		return nil, fmt.Errorf("stuntgres: mismatched opaque I/O reference")
	}
	current, err := routine.ValidateStoredRoutineDescriptor(view, captured)
	if err != nil {
		return nil, err
	}
	installation, ok := catalog.OriginInstallation(current)
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing opaque I/O origin")
	}
	var typeSlot int
	var match bool
	switch current.Implementation {
	case extension.StockIntarray:
		typeSlot, match = 3, call.Datum.IsIntbigGkey()
	case extension.StockPgTrgm:
		typeSlot, match = extension.PgTrgmGtrgmTypeSlot, call.Datum.IsGtrgm()
	case extension.StockHstore:
		typeSlot, match = extension.HstoreGistKeyTypeSlot, call.Datum.IsGhstore()
	case extension.StockLtree:
		typeSlot, match = extension.LtreeGiSTStorageTypeSlot, call.Datum.IsLtreeGiST()
	}
	if !match || typeSlot >= len(installation.Members) || int(call.Member) != current.Origin.Declaration {
		return nil, fmt.Errorf("stuntgres: invalid opaque I/O rendering identity")
	}
	base, ok := view.Type(installation.Members[typeSlot])
	if !ok || base.SQLType == nil || base.SQLType.ID() != call.Datum.ID() || !catalog.SameInstallation(base, installation) {
		return nil, fmt.Errorf("stuntgres: missing opaque I/O type role")
	}
	if err := extension.ValidateTypeOrigin(view, base); err != nil {
		return nil, err
	}
	input, output, installed, err := catalog.InstalledTypeIO(view, base)
	if err != nil {
		return nil, err
	}
	if !installed ||
		(call.Direction == sqltype.TypeIOInput && current != input) ||
		(call.Direction == sqltype.TypeIOOutput && current != output) {
		return nil, fmt.Errorf("stuntgres: invalid opaque I/O role")
	}
	if _, err := extension.ProcedureSymbol(view, current); err != nil {
		return nil, err
	}
	return current, nil
}
