package schemacmds

import "stuntgres/internal/parser"

// definitionMutation says how admitDefinitionMutation treats a schema
// statement after its first staging.
type definitionMutation uint8

const (
	// definitionUnadmitted: the first stage is final; nothing is locked or
	// staged again.
	definitionUnadmitted definitionMutation = iota
	// definitionReplaced: the definitions the stage replaces or removes are
	// locked, and the statement is staged again when authority moved meanwhile.
	definitionReplaced
	// definitionAltered: as definitionReplaced, and the definitions the
	// statement resolved as its targets are locked and must keep their names.
	definitionAltered
)

// schemaRetirement is the lock step a DROP takes before dependency discovery.
type schemaRetirement uint8

const (
	retirementNone schemaRetirement = iota
	// retirementRoots: acquireRoutineRetirementRoots holds the captured roots.
	retirementRoots
	// retirementProviders: admitDefinitionRetirement holds the targets and
	// stages again against the complete provider graph.
	retirementProviders
)

// schemaDrop is the drop behavior a schema statement gives dependency
// discovery, and whether a published drop reports what it cascaded to.
type schemaDrop uint8

const (
	// dropImplicit: not a DROP; dependency discovery cascades, no notice.
	dropImplicit schemaDrop = iota
	dropRestrict
	// dropCascade: CASCADE, with the cascade notice.
	dropCascade
)

// dropMode is the drop behavior for dependency discovery.
func (k *schemaStatementSpec) dropMode() parser.DropMode {
	if k.Drop == dropRestrict {
		return parser.DropRestrict
	}
	return parser.DropCascade
}

func dropOf(mode parser.DropMode) schemaDrop {
	if mode == parser.DropCascade {
		return dropCascade
	}
	return dropRestrict
}
