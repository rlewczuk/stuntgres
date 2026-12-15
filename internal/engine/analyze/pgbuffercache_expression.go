package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (r installedExtensionRoutine) attachPgBuffercache(call functions.PgBuffercache, ref ids.ObjectRef) (expr.Expr, error) {
	b := r.binder
	if err := extension.ValidatePgBuffercacheIdentity(r.catalog, r.procedure, ref); err != nil {
		return nil, err
	}
	boundary := call
	boundary.RoutineReference = r.procedure
	if err := extension.ValidatePgBuffercacheCall(r.catalog, r.procedure, boundary); err != nil {
		return nil, err
	}
	if err := b.admitInstalledSRF(call.Pos); err != nil {
		return nil, err
	}
	call.Usage = sqltype.DeferredRecord().Usage()
	call.RoutineReference = r.procedure
	b.dependency(ref, r.procedure.Revision())
	return plan.InstalledPgBuffercacheExpr{PgBuffercache: call, RoutineCapture: plan.RoutineCapture{Procedure: r.procedure, Ref: ref}}, nil
}
