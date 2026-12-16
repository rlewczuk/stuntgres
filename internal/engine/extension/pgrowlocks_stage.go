package extension

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

var pgrowlocksOutputs = catalog.NewRoutineOutputs([]ids.OID{27, 28, 16, 1011, 1009, 1007},
	"relname", "locked_row", "locker", "multi", "xids", "modes", "pids")

func pgrowlocksDeclaration() catalog.InstalledRoutineDeclaration {
	return catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: pgrowlocksOutputs}
}

func (p *PgrowlocksProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	oid, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
	proc := &catalog.Procedure{
		ObjectAddress:   address,
		ObjectNamespace: ext.TargetNamespace,
		Extension:       ext.Address(),
		ObjectRevision:  revision,
		ObjectName:      "pgrowlocks",
		Signature:       "25",
		RoutineKind:     catalog.FunctionRoutine,
		Owner:           owner,
		Result:          2249,
		Volatility:      expr.Volatile,
		Strict:          true,
		Installed:       pgrowlocksDeclaration(),
		Display:         cDisplay("pgrowlocks", "pgrowlocks"),
		Implementation:  p,
	}
	if err := stageRoutine(stage, proc, ""); err != nil {
		return err
	}
	ext.Members = []ids.ObjectAddress{address}
	return nil
}
