package tablecmds

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// Restore alone calls this interpreter, against its isolated catalog. It is not
// an UPDATE execution path and never grants writable access to catalog sources.
func RestoreAttributeRank(e *core.Engine, op *session.Operation, raw *parser.Update) error {
	name, column, rank, err := table.RestoreAttributeRankSyntax(raw)
	if err != nil {
		return err
	}
	if err = op.Context().Err(); err != nil {
		return err
	}
	auth, err := core.OperationAuthorization(op)
	if err != nil {
		return err
	}
	actor, err := auth.Roles.Descriptor(auth.State.CurrentUser)
	if err != nil {
		return err
	}
	if !actor.Superuser {
		return sqlstate.New("42501", "permission denied for table pg_attribute")
	}
	e.Mu.Lock()
	next, epoch, err := planAttributeRankLocked(e, op, auth, name, column, rank)
	if err != nil || next == nil {
		e.Mu.Unlock()
		return err
	}
	return PublishRestoreRepairAndUnlock(e, op, auth, next, epoch)
}

// planAttributeRankLocked checks the trusted restore authority and builds the
// relation candidate with the restored attribute rank. A nil candidate with a
// nil error means there is nothing to publish.
// Engine.Mu is held on entry and on every return.
func planAttributeRankLocked(
	e *core.Engine,
	op *session.Operation,
	auth core.AuthorizationView,
	name parser.ObjectName,
	column string,
	rank int16,
) (*catalog.Relation, ids.CatalogEpoch, error) {
	if e.Import.Targets == nil ||
		auth.CatalogOwner != &e.Catalog.Owner ||
		auth.Session != op.Session ||
		auth.RoleRecord != e.RoleStore.Published ||
		auth.Catalog.CatalogOwner() == nil ||
		auth.Catalog.CatalogOwner().Domain != e.Catalog.Domain ||
		auth.Catalog.State() != e.Catalog.State ||
		auth.Catalog.Epoch() != e.Catalog.State.Epoch() {
		return nil, 0, fmt.Errorf("stuntgres: invalid trusted restore attribute rank authority")
	}
	bootstrap, err := auth.Roles.Descriptor(auth.State.Authenticated)
	if err != nil || !bootstrap.Superuser {
		return nil, 0, fmt.Errorf("stuntgres: invalid trusted restore attribute rank authority")
	}
	ref, err := e.ResolveRelationReference(auth, name, false)
	if err != nil {
		return nil, 0, err
	}
	next, err := table.AttributeRankCandidate(auth.Catalog, ref, column, rank)
	if err != nil || next == nil {
		return nil, 0, err
	}
	return next, ref.Epoch, nil
}
