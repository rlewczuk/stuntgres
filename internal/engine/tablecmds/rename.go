package tablecmds

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// Engine.mu and the owner-authorized AX grant are held on entry. Every
// return releases Engine.mu; relabeling never copies or scans row storage.
func RenameRelationAndUnlock(e *core.Engine, scope *core.StatementScope, op *session.Operation, auth core.AuthorizationView, name parser.ObjectName, column, destination string, ifExists, columnRename, allowIndexColumn, only bool, count int) (outcome core.Result, failure error) {
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if count != 0 {
		return fail(fmt.Errorf("stuntgres: got %d arguments, want 0", count))
	}
	ref, err := e.ResolveRelationReference(auth, name, true)
	if err == nil && ref != scope.LockedRef {
		return fail(ids.ErrCatalogReplaced)
	}
	if ifExists && table.RenameMissing(err) {
		return SkipMissingRelationAndUnlock(e, scope, op, name.Parts[len(name.Parts)-1].Text, false)
	}
	if err != nil {
		return fail(err)
	}
	if err = auth.Check(access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
		return fail(err)
	}
	old := scope.LockedDescriptor.(*catalog.Relation)
	defer func() {
		if failure != nil || scope.EventCommand == nil || !scope.EventCommand.CollectDDL {
			return
		}
		tag := "ALTER TABLE"
		switch old.RelationKind {
		case catalog.IndexRelation:
			tag = "ALTER INDEX"
		case catalog.SequenceRelation:
			tag = "ALTER SEQUENCE"
		case catalog.ViewRelation:
			tag = "ALTER VIEW"
		case catalog.MaterializedViewRelation:
			tag = "ALTER MATERIALIZED VIEW"
		case catalog.ForeignRelation:
			tag = "ALTER FOREIGN TABLE"
		}
		address := ref.Address
		if columnRename {
			address.SubID = old.Attributes[old.Index[column]]
		}
		scope.RecordDDLCommand(tag, address)
	}()
	if columnRename && old.RelationKind == catalog.IndexRelation && !allowIndexColumn {
		return fail(analyze.TableKindError(old, "rename"))
	}
	var renamed *catalog.Relation
	if columnRename {
		if old.OfType != (ids.ObjectAddress{}) {
			return fail(sqlstate.New("42809", "cannot rename column of typed table"))
		}
		if catalog.HierarchyRelation(old) {
			return renamePartitionColumnAndUnlock(e, scope, op, auth, old, column, destination, only)
		}
		if err := table.InheritanceColumnGuard(old, column, "rename", parser.Position{}); err != nil {
			return fail(err)
		}
		if catalog.InheritanceParticipant(auth.Catalog, old) {
			return renameInheritanceColumnAndUnlock(e, scope, op, auth, old, column, destination, only)
		}
		if old.RelationKind == catalog.SequenceRelation {
			return fail(&sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42809",
				Message: fmt.Sprintf(`cannot rename columns of relation "%s"`, old.Name()),
				Detail:  "This operation is not supported for sequences.",
			})
		}
		renamed, err = table.RenameColumnCandidate(old, column, destination)
		if err != nil {
			return fail(err)
		}
	} else {
		if err = auth.CheckCreate(e.Catalog.Domain.Ref(ref.Epoch, old.Namespace())); err != nil {
			return fail(err)
		}
		if _, exists := auth.Catalog.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: old.Namespace(), Name: destination}); exists {
			return fail(sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, destination)))
		}
	}
	if old.Revision() == ids.DefinitionRevision(^uint64(0)) {
		return fail(fmt.Errorf("stuntgres: definition revision exhausted"))
	}
	next := *old
	next.ObjectRevision++
	if columnRename {
		next.Columns, next.Index = renamed.Columns, renamed.Index
	} else {
		next.ObjectName = destination
		if old.RelationKind == catalog.SequenceRelation {
			// Relation rename invalidates analyzed sequence source without
			// making every descriptor revision a sequence-plan event.
			next.SequencePlanStamp, err = e.Catalog.RevisionLocked()
			if err != nil {
				return fail(err)
			}
		}
	}
	stage := e.BeginCatalogStage(auth.Catalog)
	stage.AuthorizeLocked(auth, op.Session)
	if !columnRename && old.SQLIndex != nil && old.SQLIndex.Constraint != nil {
		if err = index.StageBackingIndexRename(stage, &next); err != nil {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return core.Result{}, err
		}
	}
	e.Mu.Unlock()
	if scope.ReplacementRead {
		e.ReplacementMu.RUnlock()
		scope.ReplacementRead = false
	}
	defer e.DiscardCatalogStage(stage)
	if err = stage.Replace(&next); err == nil {
		if columnRename {
			target := next.Address()
			target.SubID = next.Attributes[next.Index[destination]]
			err = stage.SepgsqlPostAlter(&next, target, false)
		} else {
			err = stage.SepgsqlRelationNameChange(old, &next)
		}
		if err != nil {
			return core.Result{}, err
		}
		var prepared *core.ValidatedCatalogPublish
		prepared, err = e.ValidateCatalogStage(op.Context(), stage)
		if err == nil {
			_, err = e.PublishCatalogOperation(op, scope, prepared, core.PublishToken{Epoch: ref.Epoch})
		}
	}
	if _, conflict := err.(catalog.Conflict); conflict && !columnRename {
		e.Mu.Lock()
		current := e.StageCatalogBaseLocked(stage)
		winner, exists := current.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: old.Namespace(), Name: destination})
		sameEpoch := current.Epoch() == ref.Epoch
		e.Mu.Unlock()
		if sameEpoch && exists && winner != ref.Address {
			return core.Result{}, sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, destination))
		}
	}
	if err != nil {
		return core.Result{}, err
	}
	scope.CompleteUtility()
	return core.Result{}, nil
}
