package exec

import (
	"errors"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
)

// storedInstalledRoutine checks that an installed wrapper still holds the
// procedure it captured: call, the routine reference of the wrapper's
// metadata, is that procedure, and ref addresses it and is valid in the domain
// catalog. It returns the domain catalog and the current stored descriptor of
// the procedure. invalid is the wrapper's diagnostic for a failed check.
func storedInstalledRoutine(
	c *Context,
	procedure *catalog.Procedure,
	call expr.RoutineReference,
	ref ids.ObjectRef,
	invalid string,
) (catalog.Read, *catalog.Procedure, error) {
	view := preparation.DomainCatalog(c)
	if procedure == nil || call != procedure || ref.Address != procedure.Address() || !preparation.StoredReferenceValid(view, c.RoutineConsumer, ref) {
		return catalog.Read{}, nil, errors.New(invalid)
	}
	current, err := routine.ValidateStoredRoutineDescriptor(view, procedure)
	if err != nil {
		return catalog.Read{}, nil, err
	}
	return view, current, nil
}

// admitInstalledRoutine admits the captured procedure of an installed routine
// for execution: it checks the procedure against the routine dependencies of
// the running recipe and returns the admission access with the current
// descriptor of the procedure.
func admitInstalledRoutine(c *Context, procedure *catalog.Procedure) (RoutineAccess, *catalog.Procedure, error) {
	auth, dependencies, err := RoutineAdmissionAuthority(c)
	if err != nil {
		return RoutineAccess{}, nil, err
	}
	if err := CheckRecipeRoutineDescriptor(c, auth, dependencies, procedure); err != nil {
		return RoutineAccess{}, nil, err
	}
	current, err := routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, procedure)
	if err != nil {
		return RoutineAccess{}, nil, err
	}
	return auth, current, nil
}
