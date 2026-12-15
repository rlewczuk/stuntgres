package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
)

func (r installedExtensionRoutine) attachPgpArmorHeaders(call functions.PgpArmorHeaders, ref ids.ObjectRef) (expr.Expr, error) {
	b := r.binder
	if err := extension.ValidatePgpArmorHeadersIdentity(r.catalog, r.procedure, ref); err != nil {
		return nil, err
	}
	if err := b.admitInstalledSRF(call.Pos); err != nil {
		return nil, err
	}
	b.dependency(ref, r.procedure.Revision())
	call.RoutineReference = r.procedure
	return plan.InstalledPgpArmorHeadersExpr{PgpArmorHeaders: call, RoutineCapture: plan.RoutineCapture{Procedure: r.procedure, Ref: ref}}, nil
}
