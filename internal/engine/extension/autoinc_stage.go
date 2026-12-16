package extension

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

func (p *autoincProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	oid, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
	d := &catalog.Procedure{ObjectAddress: address, ObjectNamespace: ext.TargetNamespace, Extension: ext.Address(), ObjectRevision: revision,
		ObjectName: "autoinc", RoutineKind: catalog.FunctionRoutine, Owner: owner, Result: 2279, Volatility: expr.Volatile,
		Installed: catalog.InstalledRoutineDeclaration{Parallel: 'u'},
		Display:   cDisplay("autoinc", "autoinc"), Implementation: p}
	if err := stageRoutine(stage, d, "SQL statement \"CREATE FUNCTION autoinc()\nRETURNS trigger\nAS '$libdir/autoinc'\nLANGUAGE C\"\nextension script file \"autoinc--1.0.sql\", near line 6"); err != nil {
		return err
	}
	ext.Members = []ids.ObjectAddress{address}
	return nil
}
