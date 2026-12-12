package contrib

import (
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
)

// ValidateDblinkCursor checks current installed declaration and caller EXECUTE
// authority for dblink_open and dblink_close.
func ValidateDblinkCursor[A Authority](auth A, n plan.InstalledDblinkCursorExpr) error {
	if err := dblinkRoutineAuthority(auth, n.Procedure, n.Ref); err != nil {
		return err
	}
	view := auth.Access().Catalog
	current, _ := view.Procedure(n.Ref.Address)
	call := n.DblinkCursor
	call.RoutineReference = current
	return extension.ValidateDblinkCursorCall(view, current, call)
}

// ValidateDblinkFetch checks current installed declaration and caller EXECUTE
// authority for dblink_fetch, retaining its record descriptor.
func ValidateDblinkFetch[A Authority](auth A, n plan.InstalledDblinkFetchExpr) error {
	if err := dblinkRoutineAuthority(auth, n.Procedure, n.Ref); err != nil {
		return err
	}
	view := auth.Access().Catalog
	current, _ := view.Procedure(n.Ref.Address)
	call := n.DblinkFetch
	call.RoutineReference = current
	return extension.ValidateDblinkFetchCall(view, current, call)
}
