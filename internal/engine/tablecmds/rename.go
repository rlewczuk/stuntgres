package tablecmds

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// RenameRelationAndUnlockInput carries the arguments of RenameRelationAndUnlock.
type RenameRelationAndUnlockInput struct {
	Name             parser.ObjectName
	Column           string
	Destination      string
	IfExists         bool
	ColumnRename     bool
	AllowIndexColumn bool
	Only             bool
	Count            int
}

// RenameColumnAndUnlock renames a column through RenameRelationAndUnlock.
func RenameColumnAndUnlock(scope *core.StatementScope, auth core.AuthorizationView, s *parser.AlterTableRenameColumn, count int) (core.Result, error) {
	return RenameRelationAndUnlock(scope, auth, RenameRelationAndUnlockInput{
		Name:         s.Name,
		Column:       s.Column.Text,
		Destination:  s.NewName.Text,
		IfExists:     s.IfExists,
		ColumnRename: true,
		Only:         s.Only,
		Count:        count,
	})
}

// RenameTableAndUnlock renames a relation through RenameRelationAndUnlock.
func RenameTableAndUnlock(scope *core.StatementScope, auth core.AuthorizationView, s *parser.AlterTableRenameTable, count int) (core.Result, error) {
	return RenameRelationAndUnlock(scope, auth, RenameRelationAndUnlockInput{
		Name:        s.Name,
		Destination: s.NewName.Text,
		IfExists:    s.IfExists,
		Count:       count,
	})
}

// Engine.mu and the owner-authorized AX grant are held on entry. Every
// return releases Engine.mu; relabeling never copies or scans row storage.
func RenameRelationAndUnlock(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	in RenameRelationAndUnlockInput,
) (outcome core.Result, failure error) {
	e := scope.Engine()
	op := scope.Op
	column := in.Column
	columnRename := in.ColumnRename
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if in.Count != 0 {
		return fail(fmt.Errorf("stuntgres: got %d arguments, want 0", in.Count))
	}
	ref, err := e.ResolveRelationReference(auth, in.Name, true)
	if err == nil && ref != scope.LockedRef {
		return fail(ids.ErrCatalogReplaced)
	}
	if in.IfExists && table.RenameMissing(err) {
		return SkipMissingRelationAndUnlock(scope, in.Name.Parts[len(in.Name.Parts)-1].Text, false)
	}
	if err != nil {
		return fail(err)
	}
	if err = auth.Check(access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
		return fail(err)
	}
	old := scope.LockedDescriptor.(*catalog.Relation)
	if catalog.IsCatalogIndex(old) || catalog.IsCatalogIndexParent(old) {
		if err := table.AlterTableLookupKind(old); err != nil {
			return fail(err)
		}
	}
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
	if columnRename && old.RelationKind == catalog.IndexRelation && !in.AllowIndexColumn {
		return fail(analyze.TableKindError(old, "rename"))
	}
	var renamed *catalog.Relation
	if columnRename {
		if old.OfType != (ids.ObjectAddress{}) {
			return fail(sqlstate.New("42809", "cannot rename column of typed table"))
		}
		if catalog.HierarchyRelation(old) {
			return renamePartitionColumnAndUnlock(scope, auth, old, column, in.Destination, in.Only)
		}
		if err := table.InheritanceColumnGuard(old, column, "rename", parser.Position{}); err != nil {
			return fail(err)
		}
		if catalog.InheritanceParticipant(auth.Catalog, old) {
			return renameInheritanceColumnAndUnlock(scope, auth, old, column, in.Destination, in.Only)
		}
		if old.RelationKind == catalog.SequenceRelation {
			return fail(&sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42809",
				Message: fmt.Sprintf(`cannot rename columns of relation "%s"`, old.Name()),
				Detail:  "This operation is not supported for sequences.",
			})
		}
		renamed, err = table.RenameColumnCandidate(old, column, in.Destination)
		if err != nil {
			return fail(err)
		}
	} else {
		if err = auth.CheckCreate(e.Catalog.Domain.Ref(ref.Epoch, old.Namespace())); err != nil {
			return fail(err)
		}
		if _, exists := auth.Catalog.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: old.Namespace(), Name: in.Destination}); exists {
			return fail(sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, in.Destination)))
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
		next.ObjectName = in.Destination
		if old.RelationKind == catalog.SequenceRelation {
			// Relation rename invalidates analyzed sequence source without
			// making every descriptor revision a sequence-plan event.
			next.SequencePlanStamp, err = e.Catalog.RevisionLocked()
			if err != nil {
				return fail(err)
			}
		}
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	if !columnRename && old.SQLIndex != nil && old.SQLIndex.Constraint != nil {
		if err = index.StageBackingIndexRename(stage, &next); err != nil {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return core.Result{}, err
		}
	}
	e.Mu.Unlock()
	scope.ReleaseReplacementRead()
	defer e.DiscardCatalogStage(stage)
	if err = stage.Replace(&next); err == nil {
		if columnRename {
			target := next.Address()
			target.SubID = next.Attributes[next.Index[in.Destination]]
			err = stage.SepgsqlPostAlter(&next, target, false)
		} else {
			err = stage.SepgsqlRelationNameChange(old, &next)
		}
		if err != nil {
			return core.Result{}, err
		}
		err = e.ValidateAndPublishCatalogStage(scope, stage, ref.Epoch)
	}
	if _, conflict := err.(catalog.Conflict); conflict && !columnRename {
		e.Mu.Lock()
		current := e.StageCatalogBaseLocked(stage)
		winner, exists := current.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: old.Namespace(), Name: in.Destination})
		sameEpoch := current.Epoch() == ref.Epoch
		e.Mu.Unlock()
		if sameEpoch && exists && winner != ref.Address {
			return core.Result{}, sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, in.Destination))
		}
	}
	if err != nil {
		return core.Result{}, err
	}
	scope.CompleteUtility()
	return core.Result{}, nil
}
