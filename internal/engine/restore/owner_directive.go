package restore

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
)

// Restore hook entries for owner directives (SET SESSION AUTHORIZATION).
// A superuser directive after another owner's directive makes that owner the
// owner of the next CREATE; the created domain, range or ordinary table is then
// paired with the ALTER OWNER that follows it.

// beforeRestoreOwnerSnapshot moves the owner directive state into the
// current statement and clears it, so it reaches only the next statement.
func (r *restoreRun) beforeRestoreOwnerSnapshot(_ *session.Operation, _ parser.Statement) (bool, error) {
	r.cur.priorAuthorization, r.cur.ownerForCreate, r.cur.ownerPair = r.owners.lastAuthorization, r.owners.createOwner, r.owners.paired
	r.cur.typeOwnerPair = r.owners.pairedType
	r.owners.pairedType = typedef.RestoredTypeOwner{}
	r.owners.lastAuthorization, r.owners.createOwner = authorization.PrincipalRef{}, authorization.PrincipalRef{}
	r.owners.paired = table.RestoredInheritedOwner{}
	return false, nil
}

// afterRestoreOwnerDirective records the principal an owner directive
// switched to, and the create owner it implies.
func (r *restoreRun) afterRestoreOwnerDirective(op *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	directive, ok := stmt.(*parser.SessionAuthorization)
	if !ok || !directive.OwnerDirective && !directive.Default {
		return nil
	}
	auth, err := core.OperationAuthorization(op)
	if err != nil {
		return err
	}
	actor, err := auth.Roles.Descriptor(auth.State.CurrentUser)
	if err != nil {
		return err
	}
	if actor.Superuser && r.cur.priorAuthorization != (authorization.PrincipalRef{}) && r.cur.priorAuthorization != actor.Ref {
		r.owners.createOwner = r.cur.priorAuthorization
	}
	r.owners.lastAuthorization = actor.Ref
	return nil
}
