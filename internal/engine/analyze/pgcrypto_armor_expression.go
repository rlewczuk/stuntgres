package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"

	"stuntgres/internal/sqlstate"
)

func (r installedExtensionRoutine) attachPgpArmorHeaders(call functions.PgpArmorHeaders, ref ids.ObjectRef) (expr.Expr, error) {
	b := r.binder
	if err := extension.ValidatePgpArmorHeadersIdentity(r.catalog, r.procedure, ref); err != nil {
		return nil, err
	}
	if b.Params.ExecuteParameters {
		return nil, expr.ErrorAt("0A000", "set-returning functions are not allowed in EXECUTE parameters", call.Pos)
	}
	if b.Consumer.PolicyConsumer && b.Query.Frame == 0 {
		return nil, sqlstate.New("0A000", "set-returning functions are not allowed in policy expressions")
	}
	if err := b.AdmitSetReturning(call.Pos); err != nil {
		return nil, err
	}
	b.dependency(ref, r.procedure.Revision())
	call.RoutineReference = r.procedure
	return plan.InstalledPgpArmorHeadersExpr{PgpArmorHeaders: call, RoutineCapture: plan.RoutineCapture{Procedure: r.procedure, Ref: ref}}, nil
}
