package core

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
)

// RestoreBrinWidth operates only on Restore's isolated stage. The ordinary
// admitted owner frame executes keys outside Engine.mu; the target engine is
// untouched until Restore's existing final replacement publication.
func RestoreBrinWidth(e *Engine, op *session.Operation, record index.BrinWidthReplay) (failure error) {
	if err := record.Validate(); err != nil {
		return err
	}
	scope, err := e.StartStatement(op)
	if err != nil {
		return err
	}
	defer func() { failure = scope.Finish(failure) }()
	if err := scope.Gate(&parser.Insert{}); err != nil {
		return err
	}
	e.Mu.Lock()
	namespace := e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: record.Schema})
	address := e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: namespace, Name: record.Name})
	descriptor, ok := e.Catalog.State.Relation(address)
	var parent *catalog.Relation
	var stored *storage.Relation
	var old *storage.IndexRoot
	var snapshot storage.Relation
	if !e.IsRestoreStage() || !ok || descriptor.SQLIndex == nil || descriptor.SQLIndex.Method != catalog.BrinMethod {
		err = fmt.Errorf("stuntgres: invalid BRIN effective width target %s", record.Qualified())
	} else {
		parent, _ = e.Catalog.State.Relation(descriptor.SQLIndex.Parent)
		stored, old = e.Storage.Relations[descriptor.SQLIndex.Parent], e.Storage.IndexRoots[address]
		if parent == nil || stored == nil || old == nil || old.Brin == nil {
			err = fmt.Errorf("stuntgres: missing BRIN effective width storage")
		} else {
			snapshot = *stored
			snapshot.IndexSource = stored.IndexIdentity()
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	if old.Brin.EffectivePagesPerRange != record.Width || len(snapshot.Versions) != 0 || len(old.Brin.Ranges) != 0 {
		var root *storage.IndexRoot
		err = scope.WithMaintenanceOwner(parent, func(evaluation *exec.Context) error {
			var err error
			root, err = index.BuildBrinIndexRoot(evaluation, parent, index.BrinBuildWidth(descriptor, record.Width), &snapshot, true, nil)
			return err
		})
		if err != nil {
			return err
		}
		e.Mu.Lock()
		if e.Catalog.State.Get(address) != descriptor || e.Storage.Relations[parent.Address()] != stored || e.Storage.IndexRoots[address] != old || stored.Generation != snapshot.Generation || stored.Ends != snapshot.Ends || len(stored.Versions) != len(snapshot.Versions) {
			err = catalog.Conflict{}
		} else if err = op.Context().Err(); err == nil {
			e.Storage.InstallIndexRootLocked(address, root)
		}
		e.Mu.Unlock()
		if err != nil {
			return err
		}
	}
	scope.CompleteUtility()
	return nil
}
