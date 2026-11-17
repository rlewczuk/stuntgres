package tablecmds

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
)

// alterTableRun is the state one ALTER TABLE action list accumulates after
// admission: its inputs, the facts captured under Engine.Mu, the candidate
// relation and stage, and what the passes collected for the physical phase.
// It lives in one AlterTableAndUnlock call.
type alterTableRun struct {
	e                   *core.Engine
	scope               *core.StatementScope
	op                  *session.Operation
	auth                core.AuthorizationView
	ref                 ids.ObjectRef
	old                 *catalog.Relation
	preparation         table.AlterTablePreparation
	destination         ids.ObjectRef
	prepared            []table.AlterTypePreparation
	validityOnly        bool
	changes             *session.Journal
	relationshipOnly    bool
	physicalRows        bool
	original            *storage.Relation
	store               *storage.Relation
	shape               session.StorageChange
	frontier            ids.CommitSeq
	snapshot            visibility.Root
	snapshotExists      bool
	grantCatalog        *catalog.State
	columnDropPath      []ids.ObjectAddress
	stage               *core.CatalogStage
	next                *catalog.Relation
	stagedModes         *catalog.Relation
	definition          *table.InheritancePreparedNode
	transformations     []index.ColumnTransformation
	pendingChecks       []table.AlterTypeCheck
	pendingIndexes      []table.AlterTypeIndex
	typeChecks          []catalog.CheckConstraint
	addedChecks         []catalog.CheckConstraint
	addedIndexes        []ids.ObjectAddress
	foreignKeyHistory   []table.AlterForeignKeyScan
	validatedChecks     []catalog.CheckConstraint
	validatedNotNull    []catalog.NotNullConstraint
	additions           []table.AddedColumn
	replacements        []int32
	attachments         []index.UsingIndexAttachment
	hasAttachments      bool
	hasForeignKeys      bool
	hasValidations      bool
	hasRuleModes        bool
	hasTriggerModes     bool
	hasCluster          bool
	hasColumnStorage    bool
	hasColumnStatistics bool
	hasReplicaIdentity  bool
	materializedOptions bool
	finish              table.AlterFinish
	storedReplacements  []int32
	changedValues       bool
	previousCatalog     *session.Journal
	typeIndex           int
	attachmentIndex     int
}

// captureLocked records, under Engine.Mu, the journal, fences and storage
// facts the unlocked phases work from. It neither takes nor releases Mu.
func (r *alterTableRun) captureLocked(actions []parser.AlterTableAction) error {
	var err error
	r.validityOnly = table.ValidationOnly(actions) || table.ColumnStorageOnly(actions) || table.ColumnStatisticsOnly(actions) || table.ReplicaIdentityOnly(actions)
	r.changes = r.scope.PendingCatalog()
	if r.scope.Inheritance.Alter == nil {
		r.changes = r.changes.Clone()
	}
	for _, capture := range foreignKeysOrZero(r.scope).ValidationKeys {
		if r.e.PrivateStorageLocked(r.changes, capture.Target.Address) != capture.Storage {
			return ids.ErrCatalogReplaced
		}
		if r.validityOnly {
			r.changes.AddFence(session.NewStorageIdentityFence(capture.Target.Address, r.e.Storage.Relations[capture.Target.Address]))
		} else {
			r.changes.AddFence(session.NewStorageReadFence(capture.Target.Address, r.e.Storage.Relations[capture.Target.Address]))
		}
		for _, source := range []*catalog.Relation{capture.Parent, capture.Provider} {
			if source == nil || r.auth.Catalog.Get(source.Address()) != source {
				return ids.ErrCatalogReplaced
			}
			if _, recorded := r.changes.Originals[source.Address()]; !recorded {
				r.changes.Originals[source.Address()] = r.e.Catalog.State.Get(source.Address())
			}
		}
	}
	r.relationshipOnly = table.RelationshipOnly(actions)
	// Virtual partition nodes share the candidate/provider/publication pipeline,
	// but have no heap. The inheritance plan visits physical descendants with
	// their own storage, validators and journal fences.
	r.physicalRows = r.old.RelationKind.Stored() && !table.MetadataOnlyActions(actions)
	r.grantCatalog = r.e.Catalog.State
	if !r.relationshipOnly && r.physicalRows {
		r.original = r.e.Storage.Relations[r.ref.Address]
		r.store = r.e.PrivateStorageLocked(r.changes, r.ref.Address)
		if r.store == nil {
			return fmt.Errorf("stuntgres: relation storage is missing")
		}
		exists := false
		if r.changes != nil {
			r.shape, exists = r.changes.Storage[r.ref.Address]
		}
		if !exists {
			r.shape = session.StorageChange{
				Original:           r.original,
				Root:               r.original.Versions,
				Ends:               r.original.Ends,
				ObservedVisibility: r.original.Visibility,
				ObservedAuxiliary:  r.original.Auxiliary,
				Generation:         r.original.Generation,
				Replacement:        r.store,
				Relation:           r.old,
			}
		}
		if r.validityOnly {
			r.changes.AddFence(session.NewStorageIdentityFence(r.ref.Address, r.original))
		} else {
			r.changes.AddFence(session.NewStorageReadFence(r.ref.Address, r.original))
		}
		r.frontier = r.e.Visibility.CommitSeq()
		r.snapshot, r.snapshotExists = r.scope.Owner.Roots[r.ref.Address]
	}
	for _, action := range actions {
		if action.Action == parser.DropColumn {
			r.columnDropPath, err = core.ReferencePath(r.auth)
			if err != nil {
				return err
			}
			break
		}
	}
	return nil
}

func (r *alterTableRun) beginCandidate(actions []parser.AlterTableAction) {
	r.next = r.old
	if state := r.scope.Inheritance.Alter; state != nil && state.Descendant {
		r.stagedModes, _ = state.Stage.Get(r.old.Address()).(*catalog.Relation)
	}
	r.definition = inheritancePreparedNode(r.scope)
	r.hasAttachments = false
	r.hasForeignKeys = len(foreignKeysOrZero(r.scope).AlterKeys) != 0
	r.hasValidations = slices.ContainsFunc(actions, func(a parser.AlterTableAction) bool {
		return a.Action == parser.ValidateConstraint || parser.IsAlterConstraint(a.Action)
	})
	r.hasRuleModes = slices.ContainsFunc(actions, func(a parser.AlterTableAction) bool { return table.RuleModeAction(a.Action) })
	r.hasTriggerModes = slices.ContainsFunc(actions, func(a parser.AlterTableAction) bool { return table.TriggerModeAction(a.Action) })
	r.hasCluster = slices.ContainsFunc(actions, func(a parser.AlterTableAction) bool {
		return a.Action == parser.ClusterOn || a.Action == parser.SetWithoutCluster
	})
	r.hasColumnStorage = slices.ContainsFunc(actions, func(a parser.AlterTableAction) bool { return table.ColumnStorageAction(a.Action) })
	r.hasColumnStatistics = slices.ContainsFunc(actions, func(a parser.AlterTableAction) bool { return table.ColumnStatisticsAction(a.Action) })
	r.hasReplicaIdentity = slices.ContainsFunc(actions, func(a parser.AlterTableAction) bool { return a.Action == parser.SetReplicaIdentity })
	r.materializedOptions = false
	for _, action := range actions {
		r.hasAttachments = r.hasAttachments || action.Action == parser.AddUsingIndex
		r.materializedOptions = r.materializedOptions || r.old.RelationKind == catalog.MaterializedViewRelation && table.RelationOptionsAction(action.Action)
	}
}
