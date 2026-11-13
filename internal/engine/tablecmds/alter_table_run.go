package tablecmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/visibility"
)

// alterTableRun is the state one ALTER TABLE action list accumulates after
// admission: its inputs, the facts captured under Engine.Mu, the candidate
// relation and stage, and what the passes collected for the physical phase.
// It lives in one AlterTableLocked call.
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
