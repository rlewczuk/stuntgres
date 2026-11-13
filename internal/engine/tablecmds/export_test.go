package tablecmds

import (
	"stuntgres/internal/engine/table"
)

// Exported names of tablecmds internals for the external tests in this
// directory.

var (
	AdmitInheritanceRelationship         = admitInheritanceRelationship
	AlterInheritanceDefaultAndUnlock     = alterInheritanceDefaultAndUnlock
	AlterInheritanceAndUnlock            = alterInheritanceAndUnlock
	BindCreateDefaults                   = bindCreateDefaults
	FinishAlterPhysical                  = finishAlterPhysical
	BindCreateGenerations                = bindCreateGenerations
	TransformIndexExpression             = transformIndexExpression
	CompleteIndexExpression              = completeIndexExpression
	TransformIndexPredicate              = transformIndexPredicate
	CompleteIndexPredicate               = completeIndexPredicate
	DropDiscoveryInput                   = dropDiscoveryInput
	ForeignKeysOrZero                    = foreignKeysOrZero
	HoldsColumnDropGrant                 = holdsColumnDropGrant
	IdentityCandidate                    = identityCandidate
	InheritancePlan                      = inheritancePlan
	InheritedAlterActions                = inheritedAlterActions
	PrepareAlterTableActions             = prepareAlterTableActions
	PrepareColumnDrop                    = prepareColumnDrop
	PreparedDropOf                       = preparedDropOf
	RenameInheritanceColumnAndUnlock     = renameInheritanceColumnAndUnlock
	RenameInheritanceConstraintAndUnlock = renameInheritanceConstraintAndUnlock
	RetiredBase                          = retiredBase
	ScopeDropsOrZero                     = scopeDropsOrZero
	StageAddedUnique                     = stageAddedUnique
	StageAlterIdentityTypes              = stageAlterIdentityTypes
	StageDroppedConstraintIndexes        = stageDroppedConstraintIndexes
	StageRowSecurityFlagsAndUnlock       = stageRowSecurityFlagsAndUnlock
	TableStage                           = tableStage
)

// NewPreparedIdentityDrop is a prepared identity DROP that projects drop.
func NewPreparedIdentityDrop(drop *table.DropPreparation) *preparedIdentityDrop {
	return &preparedIdentityDrop{drop: drop}
}

// AlterForeignKeyWorklist exposes the immutable scheduled work, not a catalog
// mutation or scan hook, to the composed owner's structural invariant tests.
func AlterForeignKeyWorklist(work AlterTablePhysical) ([]table.AlterForeignKeyScan, bool) {
	return work.foreignKeyHistory, work.changedValues
}
