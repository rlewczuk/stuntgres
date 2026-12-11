package analyze

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func (r installedExtensionRoutine) attachDblinkNotify(call functions.DblinkNotify, ref ids.ObjectRef) (expr.Expr, error) {
	b, p := r.binder, r.procedure
	if err := extension.ValidateDblinkIdentity(r.catalog, p, ref); err != nil {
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
	outputs := p.OutputDeclaration()
	if outputs == nil || outputs.Len() != 3 {
		return nil, fmt.Errorf("stuntgres: invalid dblink_get_notify declaration")
	}
	var members [3]sqltype.CompositeMember
	for i := range members {
		members[i] = sqltype.CompositeMember{
			Attribute: int32(i + 1), Name: outputs.Name(outputs.Inputs() + i),
			Usage: b.Type(sqltype.ID(outputs.Type(i))).Usage(),
		}
	}
	shape, err := sqltype.RecordShape(members[:])
	if err != nil {
		return nil, err
	}
	call.Usage, call.RoutineReference = shape.Usage(), p
	if err := extension.ValidateDblinkNotifyCall(r.catalog, p, call); err != nil {
		return nil, err
	}
	b.dependency(ref, p.Revision())
	return plan.InstalledDblinkNotifyExpr{DblinkNotify: call, RoutineCapture: plan.RoutineCapture{Procedure: p, Ref: ref}}, nil
}
