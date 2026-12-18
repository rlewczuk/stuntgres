package table

import "stuntgres/internal/parser"

type alterActionCategory uint32

const (
	alterCategoryMetadata alterActionCategory = 1 << iota
	alterCategoryCluster
	alterCategoryColumnStatistics
	alterCategoryColumnStorage
	alterCategoryValidation
	alterCategoryRelationship
	alterCategoryRelationOptions
	alterCategoryReplicaIdentity
	alterCategoryRuleModes
	alterCategoryTriggerModes
)

// AlterActionFacts classifies one ALTER TABLE action list in a single pass.
type AlterActionFacts struct {
	MetadataOnly           bool
	ClusterOnly            bool
	ColumnStatisticsOnly   bool
	ColumnStorageOnly      bool
	ValidationOnly         bool
	HasRelationshipActions bool
	RelationshipOnly       bool
	HasRelationOptions     bool
	RelationOptionsOnly    bool
	ReplicaIdentityOnly    bool
	RuleModesOnly          bool
	TriggerModesOnly       bool
}

// ClassifyAlterActions computes every action-list predicate from one pass.
// Actions may carry several categories; an all-of predicate requires every
// action to carry that category, and MetadataOnly also accepts an empty list.
func ClassifyAlterActions(actions []parser.AlterTableAction) AlterActionFacts {
	var union, intersection alterActionCategory
	for i, action := range actions {
		categories := alterActionCategories(action.Action)
		union |= categories
		if i == 0 {
			intersection = categories
		} else {
			intersection &= categories
		}
	}
	nonEmpty := len(actions) != 0
	all := func(category alterActionCategory) bool {
		return nonEmpty && intersection&category != 0
	}
	return AlterActionFacts{
		MetadataOnly:           !nonEmpty || intersection&alterCategoryMetadata != 0,
		ClusterOnly:            all(alterCategoryCluster),
		ColumnStatisticsOnly:   all(alterCategoryColumnStatistics),
		ColumnStorageOnly:      all(alterCategoryColumnStorage),
		ValidationOnly:         all(alterCategoryValidation),
		HasRelationshipActions: union&alterCategoryRelationship != 0,
		RelationshipOnly:       all(alterCategoryRelationship),
		HasRelationOptions:     union&alterCategoryRelationOptions != 0,
		RelationOptionsOnly:    all(alterCategoryRelationOptions),
		ReplicaIdentityOnly:    all(alterCategoryReplicaIdentity),
		RuleModesOnly:          all(alterCategoryRuleModes),
		TriggerModesOnly:       all(alterCategoryTriggerModes),
	}
}

func alterActionCategories(kind parser.AlterTableActionKind) alterActionCategory {
	var categories alterActionCategory
	switch kind {
	case parser.SetLogged,
		parser.SetUnlogged,
		parser.SetAccessMethod,
		parser.SetRelationOptions,
		parser.ResetRelationOptions,
		parser.ClusterOn,
		parser.SetWithoutCluster,
		parser.SetWithoutOIDs,
		parser.SetColumnStatistics,
		parser.SetColumnOptions,
		parser.ResetColumnOptions,
		parser.SetStorage,
		parser.SetCompression:
		categories |= alterCategoryMetadata
	}
	switch kind {
	case parser.ClusterOn, parser.SetWithoutCluster, parser.SetWithoutOIDs:
		categories |= alterCategoryCluster
	}
	if ColumnStatisticsAction(kind) {
		categories |= alterCategoryColumnStatistics
	}
	if ColumnStorageAction(kind) {
		categories |= alterCategoryColumnStorage
	}
	if kind == parser.ValidateConstraint {
		categories |= alterCategoryValidation
	}
	if RelationshipAction(kind) {
		categories |= alterCategoryRelationship
	}
	if RelationOptionsAction(kind) {
		categories |= alterCategoryRelationOptions
	}
	if kind == parser.SetReplicaIdentity {
		categories |= alterCategoryReplicaIdentity
	}
	if RuleModeAction(kind) {
		categories |= alterCategoryRuleModes
	}
	if TriggerModeAction(kind) {
		categories |= alterCategoryTriggerModes
	}
	return categories
}
