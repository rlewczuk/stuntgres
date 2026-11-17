package extension

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

// systemRowsProvider owns the released internal handler declaration. It is not
// a SQL-callable C ABI: analysis obtains a checked logical sampling capability.
type systemRowsProvider struct{ control catalog.ExtensionControl }

var StockSystemRows = &systemRowsProvider{control: catalog.ExtensionControl{
	Version: "1.0", Superuser: true, Trusted: true, Relocatable: true,
	Comment: new("TABLESAMPLE method which accepts number of rows as a limit"),
}}

func (p *systemRowsProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *systemRowsProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.0"}}
}
func (p *systemRowsProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *systemRowsProvider) ValidateProcedure(v catalog.Read, procedure *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, procedure, p)
}
func (p *systemRowsProvider) validateRecipe(v catalog.Read, e *catalog.Extension) error {
	if p != StockSystemRows || !currentManifest(v, e) || e.Name() != "tsm_system_rows" || e.Version != "1.0" || len(e.Members) != 1 {
		return fmt.Errorf("stuntgres: invalid system_rows manifest")
	}
	procedure, ok := v.Procedure(e.Members[0])
	if !ok {
		return fmt.Errorf("stuntgres: missing system_rows handler")
	}
	return p.ValidateProcedure(v, procedure)
}

func (p *systemRowsProvider) Stage(stage Stage, e *catalog.Extension, owner authorization.PrincipalRef) error {
	oid, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	procedure := &catalog.Procedure{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid},
		ObjectNamespace: e.TargetNamespace, Extension: e.Address(), ObjectRevision: revision,
		ObjectName: "system_rows", Signature: "2281", Result: 3310,
		RoutineKind: catalog.FunctionRoutine, Owner: owner, Strict: true, Volatility: expr.Volatile,
		Installed: catalog.InstalledRoutineDeclaration{Parallel: 'u'},
		Display: catalog.RoutineDisplay{
			Language:  catalog.CRoutineLanguage,
			Source:    "tsm_system_rows_handler",
			Binary:    "$libdir/tsm_system_rows",
			HasBinary: true,
		},
		Implementation: p,
	}
	if stage.LookupName(catalog.DescriptorNameKey(procedure)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42723", `function "system_rows" already exists with same argument types`)
	}
	if err := stage.Create(procedure); err != nil {
		return err
	}
	e.Members = []ids.ObjectAddress{procedure.Address()}
	return nil
}
