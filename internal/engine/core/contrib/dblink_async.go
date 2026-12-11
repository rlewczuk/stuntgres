package contrib

import (
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
)

// ValidateDblinkAsync checks current installed declaration and caller EXECUTE
// authority for dblink_send_query, dblink_is_busy and dblink_cancel_query.
func ValidateDblinkAsync[A Authority](auth A, n plan.InstalledDblinkAsyncExpr) error {
	if err := dblinkRoutineAuthority(auth, n.Procedure, n.Ref); err != nil {
		return err
	}
	view := auth.Access().Catalog
	current, _ := view.Procedure(n.Ref.Address)
	call := n.DblinkAsync
	call.RoutineReference = current
	return extension.ValidateDblinkAsyncCall(view, current, call)
}

// ValidateDblinkGetResult checks current installed declaration and caller
// EXECUTE authority for dblink_get_result, retaining its record descriptor.
func ValidateDblinkGetResult[A Authority](auth A, n plan.InstalledDblinkGetResultExpr) error {
	if err := dblinkRoutineAuthority(auth, n.Procedure, n.Ref); err != nil {
		return err
	}
	view := auth.Access().Catalog
	current, _ := view.Procedure(n.Ref.Address)
	call := n.DblinkGetResult
	call.RoutineReference = current
	return extension.ValidateDblinkGetResultCall(view, current, call)
}
