package tablecmds

import (
	"fmt"
	"maps"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// This interpreter is reachable only inside the isolated Restore engine.
func RestoreIndexStorage(e *core.Engine, op *session.Operation, raw *parser.Update) error {
	name, attribute, properties, err := table.RestoreIndexStorageSyntax(raw)
	if err != nil {
		return err
	}
	if err := op.Context().Err(); err != nil {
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
	next, epoch, err := planIndexStorageRestoreLocked(e, op, auth, name, attribute, properties)
	if err != nil || next == nil {
		e.Mu.Unlock()
		return err
	}
	return PublishRestoreRepairAndUnlock(e, op, auth, next, epoch)
}

// planIndexStorageRestoreLocked checks the trusted restore authority and
// builds the index candidate with the restored column storage and name. A nil
// candidate with a nil error means there is nothing to publish.
// Engine.Mu is held on entry and on every return.
func planIndexStorageRestoreLocked(
	e *core.Engine,
	op *session.Operation,
	auth core.AuthorizationView,
	name parser.ObjectName,
	attribute int32,
	properties table.RestoredIndexStorage,
) (*catalog.Relation, ids.CatalogEpoch, error) {
	if e.Import.Targets == nil ||
		auth.CatalogOwner != &e.Catalog.Owner ||
		auth.Session != op.Session ||
		auth.RoleRecord != e.RoleStore.Published ||
		auth.Catalog.CatalogOwner() == nil ||
		auth.Catalog.CatalogOwner().Domain != e.Catalog.Domain ||
		auth.Catalog.State() != e.Catalog.State ||
		auth.Catalog.Epoch() != e.Catalog.State.Epoch() {
		return nil, 0, fmt.Errorf("stuntgres: invalid trusted restore index storage authority")
	}
	bootstrap, err := auth.Roles.Descriptor(auth.State.Authenticated)
	if err != nil || !bootstrap.Superuser {
		return nil, 0, fmt.Errorf("stuntgres: invalid trusted restore index storage authority")
	}
	ref, err := e.ResolveRelationReference(auth, name, false)
	if err != nil {
		return nil, 0, err
	}
	old := auth.Catalog.MustRelation(ref.Address)
	slot := old.IndexForAttribute(attribute)
	if old.SQLIndex == nil || slot < 0 {
		return nil, 0, sqlstate.New("0A000", table.RestoreIndexStorageBoundary)
	}
	next := old
	if properties.SetStorage {
		next = old.WithColumnStorage(slot, properties.ColumnStorage)
	}
	if properties.Rename && old.Columns[slot].Name != properties.Name {
		if other, exists := old.Index[properties.Name]; exists && other != slot {
			return nil, 0, sqlstate.New("42701", fmt.Sprintf(`column "%s" of relation "%s" already exists`, properties.Name, old.Name()))
		}
		copy := *next
		next = &copy
		next.Columns = slices.Clone(old.Columns)
		next.Index = maps.Clone(old.Index)
		delete(next.Index, old.Columns[slot].Name)
		next.Columns[slot].Name = properties.Name
		next.Index[properties.Name] = slot
	}
	if next == old {
		return nil, 0, nil
	}
	if err := table.BumpAlterRevision(old, next); err != nil {
		return nil, 0, err
	}
	return next, ref.Epoch, nil
}
