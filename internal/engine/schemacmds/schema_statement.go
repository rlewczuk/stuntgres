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

// schemaStatement is what the schema pipeline knows about one statement
// type beyond staging it.
type schemaStatement struct {
	mutation   definitionMutation
	retirement schemaRetirement
	drop       schemaDrop
	// identity: ALTER DOMAIN or TYPE RENAME and SET SCHEMA lock the type and
	// recheck it under current authority.
	identity bool
	// typedSource: DROP TYPE and DROP DOMAIN drop the sources of typed tables.
	typedSource bool
}

// dropMode is the drop behavior for dependency discovery.
func (k schemaStatement) dropMode() parser.DropMode {
	if k.drop == dropRestrict {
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

// schemaStatementOf classifies stmt for the schema pipeline. Every statement
// type that needs more than staging and publication is listed here once.
func schemaStatementOf(stmt parser.Statement) schemaStatement {
	switch s := stmt.(type) {
	case *parser.Subscription:
		if s.Action != "create" && s.Action != "drop" {
			return schemaStatement{mutation: definitionAltered}
		}
		return schemaStatement{mutation: definitionReplaced}
	case *parser.Publication:
		if s.Action != parser.PublicationActionCreate && s.Action != parser.PublicationActionDrop {
			return schemaStatement{mutation: definitionAltered}
		}
		return schemaStatement{mutation: definitionReplaced}
	case *parser.AlterLanguage,
		*parser.AlterParser,
		*parser.AlterTemplate,
		*parser.AlterStatisticsTarget,
		*parser.AlterStatisticsRename,
		*parser.AlterStatisticsSchema,
		*parser.AlterCollation,
		*parser.AlterConversion,
		*parser.AlterDictionary,
		*parser.AlterConfiguration,
		*parser.AlterEventTrigger:
		return schemaStatement{mutation: definitionAltered}
	case *parser.CreateLanguage, *parser.CreateTransform, *parser.CreateFunction, *parser.DropEventTrigger:
		return schemaStatement{mutation: definitionReplaced}
	case *parser.AlterDomain, *parser.AlterType:
		return schemaStatement{identity: true}
	case *parser.AlterOperatorFamily:
		if s.Action == parser.AlterOperatorFamilyActionDrop {
			return schemaStatement{drop: dropRestrict}
		}
	case *parser.DropSchema:
		if s.Cascade {
			return schemaStatement{drop: dropCascade}
		}
		return schemaStatement{drop: dropRestrict}
	case *parser.DropLanguage:
		return schemaStatement{mutation: definitionReplaced, retirement: retirementRoots, drop: dropOf(s.Mode)}
	case *parser.DropTransform:
		return schemaStatement{mutation: definitionReplaced, retirement: retirementRoots, drop: dropOf(s.Mode)}
	case *parser.DropRoutine:
		return schemaStatement{mutation: definitionReplaced, retirement: retirementRoots, drop: dropOf(s.Mode)}
	case *parser.DropAccessMethod:
		return schemaStatement{retirement: retirementProviders, drop: dropOf(s.Mode)}
	case *parser.DropOperatorFamily:
		return schemaStatement{retirement: retirementProviders, drop: dropOf(s.Mode)}
	case *parser.DropOperatorClass:
		return schemaStatement{retirement: retirementProviders, drop: dropOf(s.Mode)}
	case *parser.DropTemplate:
		return schemaStatement{mutation: definitionReplaced, drop: dropOf(s.Mode)}
	case *parser.DropDictionary:
		return schemaStatement{mutation: definitionReplaced, drop: dropOf(s.Mode)}
	case *parser.DropConfiguration:
		return schemaStatement{mutation: definitionReplaced, drop: dropOf(s.Mode)}
	case *parser.DropParser:
		return schemaStatement{mutation: definitionReplaced, drop: dropOf(s.Mode)}
	case *parser.DropCollation:
		return schemaStatement{mutation: definitionReplaced, drop: dropOf(s.Mode)}
	case *parser.DropConversion:
		return schemaStatement{mutation: definitionReplaced, drop: dropOf(s.Mode)}
	case *parser.DropStatistics:
		return schemaStatement{mutation: definitionReplaced, drop: dropOf(s.Mode)}
	case *parser.DropCast:
		return schemaStatement{mutation: definitionReplaced, drop: dropOf(s.Mode)}
	case *parser.DropOperator:
		return schemaStatement{drop: dropOf(s.Mode)}
	case *parser.DropType:
		return schemaStatement{typedSource: true, drop: dropOf(s.Mode)}
	case *parser.DropDomain:
		return schemaStatement{typedSource: true, drop: dropOf(s.Mode)}
	}
	return schemaStatement{}
}
