package schemacmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/publication"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/subscription"
	"stuntgres/internal/engine/typecmds"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// schemaPreStage says which statement shape needs work before the ordinary
// locked stage is opened.
type schemaPreStage uint8

const (
	preStageGeneric schemaPreStage = iota
	preStageDictionary
	preStageDropSchema
	preStageCollationTwoPhase
)

// schemaStageContext is the one staging view shared by every schema-statement
// hook. Engine.Mu is held whenever a hook receives it.
type schemaStageContext struct {
	Engine      *core.Engine
	Op          *session.Operation
	Input       sqltype.InputEnvironment
	Output      sqltype.OutputEnvironment
	Auth        core.AuthorizationView
	Stage       *core.CatalogStage
	DDLHost     core.DDLHost
	TypeHost    typecmds.TypeHost
	RoutineHost RoutineHost
	SchemaHost  SchemaHost
}

// schemaStatementSpec is everything the schema pipeline knows about one
// statement type beyond its SQL payload: classification, staging mode and
// hooks.
type schemaStatementSpec struct {
	Mutation                      definitionMutation
	Retirement                    schemaRetirement
	Drop                          schemaDrop
	Identity                      bool
	TypedSource                   bool
	Stage                         func(*schemaStageContext, parser.Statement) error
	PreStage                      schemaPreStage
	Created                       func(*core.Engine, *core.CatalogStage) ids.ObjectRef
	CreatesProviders              bool
	IsCreateSchema                bool
	PublicationTopology           bool
	DetachedRestage               bool
	AlterConfigurationAccessShare bool
	CompleteDictionary            func(extension.DictionaryHost, core.AuthorizationView, parser.Statement) error
}

var (
	// Statistics.
	specAlterStatisticsRename = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageAlterStatisticsRenameLocked,
	}
	specAlterStatisticsSchema = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageAlterStatisticsSchemaLocked,
	}
	specAlterStatisticsTarget = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageAlterStatisticsTargetLocked,
	}
	specCreateStatistics = schemaStatementSpec{
		Stage:   stageCreateStatisticsLocked,
		Created: createdStatisticsObject,
	}
	specDropStatisticsRestrict = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropRestrict,
		Stage:    stageDropStatisticsLocked,
	}
	specDropStatisticsCascade = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropCascade,
		Stage:    stageDropStatisticsLocked,
	}

	// Text search parsers and configurations.
	specCreateParser = schemaStatementSpec{
		Stage: stageCreateParserLocked,
	}
	specAlterParser = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageAlterParserLocked,
	}
	specDropParserRestrict = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropRestrict,
		Stage:    stageDropParserLocked,
	}
	specDropParserCascade = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropCascade,
		Stage:    stageDropParserLocked,
	}
	specCreateConfiguration = schemaStatementSpec{
		Stage: stageCreateConfigurationLocked,
	}
	specAlterConfiguration = schemaStatementSpec{
		Mutation:                      definitionAltered,
		Stage:                         stageAlterConfigurationLocked,
		AlterConfigurationAccessShare: true,
	}
	specDropConfigurationRestrict = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropRestrict,
		Stage:    stageDropConfigurationLocked,
	}
	specDropConfigurationCascade = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropCascade,
		Stage:    stageDropConfigurationLocked,
	}

	// Logical replication.
	specSubscriptionCreateDrop = schemaStatementSpec{
		Mutation: definitionReplaced,
		Stage:    stageSubscriptionLocked,
	}
	specSubscriptionAlter = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageSubscriptionLocked,
	}
	specPublicationCreateDrop = schemaStatementSpec{
		Mutation:            definitionReplaced,
		PublicationTopology: true,
		Stage:               stagePublicationLocked,
	}
	specPublicationAlter = schemaStatementSpec{
		Mutation:            definitionAltered,
		PublicationTopology: true,
		Stage:               stagePublicationLocked,
	}

	// Event triggers.
	specCreateEventTrigger = schemaStatementSpec{
		Stage: stageEventTriggerLocked,
	}
	specAlterEventTrigger = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageEventTriggerLocked,
	}
	specDropEventTrigger = schemaStatementSpec{
		Mutation: definitionReplaced,
		Stage:    stageEventTriggerLocked,
	}

	// Text search templates and dictionaries.
	specCreateTemplate = schemaStatementSpec{
		Stage: stageCreateTemplateLocked,
	}
	specAlterTemplate = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageAlterTemplateLocked,
	}
	specDropTemplateRestrict = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropRestrict,
		Stage:    stageDropTemplateLocked,
	}
	specDropTemplateCascade = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropCascade,
		Stage:    stageDropTemplateLocked,
	}
	specCreateDictionary = schemaStatementSpec{
		PreStage:           preStageDictionary,
		Stage:              stageCreateDictionaryLocked,
		CompleteDictionary: completeCreateDictionaryLocked,
	}
	specAlterDictionary = schemaStatementSpec{
		Mutation:           definitionAltered,
		PreStage:           preStageDictionary,
		Stage:              stageAlterDictionaryLocked,
		DetachedRestage:    true,
		CompleteDictionary: completeAlterDictionaryLocked,
	}
	specDropDictionaryRestrict = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropRestrict,
		Stage:    stageDropDictionaryLocked,
	}
	specDropDictionaryCascade = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropCascade,
		Stage:    stageDropDictionaryLocked,
	}

	// Access methods.
	specCreateAccessMethod = schemaStatementSpec{
		Stage: stageCreateAccessMethodLocked,
	}
	specDropAccessMethodRestrict = schemaStatementSpec{
		Retirement: retirementProviders,
		Drop:       dropRestrict,
		Stage:      stageDropAccessMethodLocked,
	}
	specDropAccessMethodCascade = schemaStatementSpec{
		Retirement: retirementProviders,
		Drop:       dropCascade,
		Stage:      stageDropAccessMethodLocked,
	}

	// Transforms, casts and routines.
	specCreateTransform = schemaStatementSpec{
		Mutation: definitionReplaced,
		Stage:    stageCreateTransformLocked,
	}
	specDropTransformRestrict = schemaStatementSpec{
		Mutation:   definitionReplaced,
		Retirement: retirementRoots,
		Drop:       dropRestrict,
		Stage:      stageDropTransformLocked,
	}
	specDropTransformCascade = schemaStatementSpec{
		Mutation:   definitionReplaced,
		Retirement: retirementRoots,
		Drop:       dropCascade,
		Stage:      stageDropTransformLocked,
	}
	specCreateCast = schemaStatementSpec{
		Stage: stageCreateCastLocked,
	}
	specDropCastRestrict = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropRestrict,
		Stage:    stageDropCastLocked,
	}
	specDropCastCascade = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropCascade,
		Stage:    stageDropCastLocked,
	}
	specCreateAggregate = schemaStatementSpec{
		Stage: stageCreateAggregateLocked,
	}
	specCreateFunction = schemaStatementSpec{
		Mutation: definitionReplaced,
		Stage:    stageCreateFunctionLocked,
	}
	specCreateLanguage = schemaStatementSpec{
		Mutation: definitionReplaced,
		Stage:    stageCreateLanguageLocked,
	}
	specAlterLanguage = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageAlterLanguageLocked,
	}
	specDropLanguageRestrict = schemaStatementSpec{
		Mutation:   definitionReplaced,
		Retirement: retirementRoots,
		Drop:       dropRestrict,
		Stage:      stageDropLanguageLocked,
	}
	specDropLanguageCascade = schemaStatementSpec{
		Mutation:   definitionReplaced,
		Retirement: retirementRoots,
		Drop:       dropCascade,
		Stage:      stageDropLanguageLocked,
	}
	specAlterRoutine = schemaStatementSpec{
		Stage: stageAlterRoutineLocked,
	}
	specDropRoutineRestrict = schemaStatementSpec{
		Mutation:   definitionReplaced,
		Retirement: retirementRoots,
		Drop:       dropRestrict,
		Stage:      stageDropRoutineLocked,
	}
	specDropRoutineCascade = schemaStatementSpec{
		Mutation:   definitionReplaced,
		Retirement: retirementRoots,
		Drop:       dropCascade,
		Stage:      stageDropRoutineLocked,
	}

	// Composites, collations and conversions.
	specCreateComposite = schemaStatementSpec{
		Stage: stageCreateCompositeLocked,
	}
	specCreateCollation = schemaStatementSpec{
		PreStage: preStageCollationTwoPhase,
		Stage:    stageCreateCollationLocked,
	}
	specAlterCollation = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageAlterCollationLocked,
	}
	specDropCollationRestrict = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropRestrict,
		Stage:    stageDropCollationLocked,
	}
	specDropCollationCascade = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropCascade,
		Stage:    stageDropCollationLocked,
	}
	specCreateConversion = schemaStatementSpec{
		Stage: stageCreateConversionLocked,
	}
	specAlterConversion = schemaStatementSpec{
		Mutation: definitionAltered,
		Stage:    stageAlterConversionLocked,
	}
	specDropConversionRestrict = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropRestrict,
		Stage:    stageDropConversionLocked,
	}
	specDropConversionCascade = schemaStatementSpec{
		Mutation: definitionReplaced,
		Drop:     dropCascade,
		Stage:    stageDropConversionLocked,
	}

	// Operator families, classes and operators.
	specCreateOperatorFamily = schemaStatementSpec{
		Stage: stageCreateOperatorFamilyLocked,
	}
	specAlterOperatorFamily = schemaStatementSpec{
		Stage: stageAlterOperatorFamilyLocked,
	}
	specAlterOperatorFamilyDrop = schemaStatementSpec{
		Drop:  dropRestrict,
		Stage: stageAlterOperatorFamilyLocked,
	}
	specDropOperatorFamilyRestrict = schemaStatementSpec{
		Retirement: retirementProviders,
		Drop:       dropRestrict,
		Stage:      stageDropOperatorFamilyLocked,
	}
	specDropOperatorFamilyCascade = schemaStatementSpec{
		Retirement: retirementProviders,
		Drop:       dropCascade,
		Stage:      stageDropOperatorFamilyLocked,
	}
	specCreateOperatorClass = schemaStatementSpec{
		Stage: stageCreateOperatorClassLocked,
	}
	specAlterOperatorClass = schemaStatementSpec{
		Stage: stageAlterOperatorClassLocked,
	}
	specDropOperatorClassRestrict = schemaStatementSpec{
		Retirement: retirementProviders,
		Drop:       dropRestrict,
		Stage:      stageDropOperatorClassLocked,
	}
	specDropOperatorClassCascade = schemaStatementSpec{
		Retirement: retirementProviders,
		Drop:       dropCascade,
		Stage:      stageDropOperatorClassLocked,
	}
	specCreateOperator = schemaStatementSpec{
		Stage: stageCreateOperatorLocked,
	}
	specAlterOperator = schemaStatementSpec{
		Stage: stageAlterOperatorLocked,
	}
	specDropOperatorRestrict = schemaStatementSpec{
		Drop:  dropRestrict,
		Stage: stageDropOperatorLocked,
	}
	specDropOperatorCascade = schemaStatementSpec{
		Drop:  dropCascade,
		Stage: stageDropOperatorLocked,
	}

	// Domains and types.
	specCreateDomain = schemaStatementSpec{
		Stage:   stageCreateDomainLocked,
		Created: createdDomainObject,
	}
	specAlterDomain = schemaStatementSpec{
		Identity: true,
		Stage:    stageAlterDomainLocked,
	}
	specDropDomainRestrict = schemaStatementSpec{
		TypedSource: true,
		Drop:        dropRestrict,
		Stage:       stageDropDomainLocked,
	}
	specDropDomainCascade = schemaStatementSpec{
		TypedSource: true,
		Drop:        dropCascade,
		Stage:       stageDropDomainLocked,
	}
	specAlterType = schemaStatementSpec{
		Identity: true,
		Stage:    stageAlterTypeLocked,
	}
	specDropTypeRestrict = schemaStatementSpec{
		TypedSource: true,
		Drop:        dropRestrict,
		Stage:       stageDropTypeLocked,
	}
	specDropTypeCascade = schemaStatementSpec{
		TypedSource: true,
		Drop:        dropCascade,
		Stage:       stageDropTypeLocked,
	}

	// Schemas.
	specCreateSchema = schemaStatementSpec{
		Stage:            stageCreateSchemaLocked,
		IsCreateSchema:   true,
		CreatesProviders: true,
	}
	specAlterSchema = schemaStatementSpec{
		Stage: stageAlterSchemaLocked,
	}
	specDropSchemaRestrict = schemaStatementSpec{
		PreStage: preStageDropSchema,
		Drop:     dropRestrict,
		Stage:    stageDropSchemaLocked,
	}
	specDropSchemaCascade = schemaStatementSpec{
		PreStage: preStageDropSchema,
		Drop:     dropCascade,
		Stage:    stageDropSchemaLocked,
	}
)

// schemaSpecOf returns the spec of every accepted schema statement. It is the
// single statement-type switch of the schema pipeline; an unknown statement
// returns (nil, false).
func schemaSpecOf(stmt parser.Statement) (*schemaStatementSpec, bool) {
	switch s := stmt.(type) {
	case *parser.AlterStatisticsRename:
		return &specAlterStatisticsRename, true
	case *parser.AlterStatisticsSchema:
		return &specAlterStatisticsSchema, true
	case *parser.AlterStatisticsTarget:
		return &specAlterStatisticsTarget, true
	case *parser.CreateStatistics:
		return &specCreateStatistics, true
	case *parser.DropStatistics:
		if s.Mode == parser.DropCascade {
			return &specDropStatisticsCascade, true
		}
		return &specDropStatisticsRestrict, true
	case *parser.CreateParser:
		return &specCreateParser, true
	case *parser.AlterParser:
		return &specAlterParser, true
	case *parser.DropParser:
		if s.Mode == parser.DropCascade {
			return &specDropParserCascade, true
		}
		return &specDropParserRestrict, true
	case *parser.CreateConfiguration:
		return &specCreateConfiguration, true
	case *parser.AlterConfiguration:
		return &specAlterConfiguration, true
	case *parser.DropConfiguration:
		if s.Mode == parser.DropCascade {
			return &specDropConfigurationCascade, true
		}
		return &specDropConfigurationRestrict, true
	case *parser.Subscription:
		if s.Action != "create" && s.Action != "drop" {
			return &specSubscriptionAlter, true
		}
		return &specSubscriptionCreateDrop, true
	case *parser.Publication:
		if s.Action != parser.PublicationActionCreate && s.Action != parser.PublicationActionDrop {
			return &specPublicationAlter, true
		}
		return &specPublicationCreateDrop, true
	case *parser.CreateEventTrigger:
		return &specCreateEventTrigger, true
	case *parser.AlterEventTrigger:
		return &specAlterEventTrigger, true
	case *parser.DropEventTrigger:
		return &specDropEventTrigger, true
	case *parser.CreateTemplate:
		return &specCreateTemplate, true
	case *parser.AlterTemplate:
		return &specAlterTemplate, true
	case *parser.DropTemplate:
		if s.Mode == parser.DropCascade {
			return &specDropTemplateCascade, true
		}
		return &specDropTemplateRestrict, true
	case *parser.CreateDictionary:
		return &specCreateDictionary, true
	case *parser.AlterDictionary:
		return &specAlterDictionary, true
	case *parser.DropDictionary:
		if s.Mode == parser.DropCascade {
			return &specDropDictionaryCascade, true
		}
		return &specDropDictionaryRestrict, true
	case *parser.CreateAccessMethod:
		return &specCreateAccessMethod, true
	case *parser.DropAccessMethod:
		if s.Mode == parser.DropCascade {
			return &specDropAccessMethodCascade, true
		}
		return &specDropAccessMethodRestrict, true
	case *parser.CreateTransform:
		return &specCreateTransform, true
	case *parser.DropTransform:
		if s.Mode == parser.DropCascade {
			return &specDropTransformCascade, true
		}
		return &specDropTransformRestrict, true
	case *parser.CreateCast:
		return &specCreateCast, true
	case *parser.DropCast:
		if s.Mode == parser.DropCascade {
			return &specDropCastCascade, true
		}
		return &specDropCastRestrict, true
	case *parser.CreateComposite:
		return &specCreateComposite, true
	case *parser.CreateCollation:
		return &specCreateCollation, true
	case *parser.AlterCollation:
		return &specAlterCollation, true
	case *parser.DropCollation:
		if s.Mode == parser.DropCascade {
			return &specDropCollationCascade, true
		}
		return &specDropCollationRestrict, true
	case *parser.CreateConversion:
		return &specCreateConversion, true
	case *parser.AlterConversion:
		return &specAlterConversion, true
	case *parser.DropConversion:
		if s.Mode == parser.DropCascade {
			return &specDropConversionCascade, true
		}
		return &specDropConversionRestrict, true
	case *parser.CreateAggregate:
		return &specCreateAggregate, true
	case *parser.CreateFunction:
		return &specCreateFunction, true
	case *parser.CreateLanguage:
		return &specCreateLanguage, true
	case *parser.AlterLanguage:
		return &specAlterLanguage, true
	case *parser.DropLanguage:
		if s.Mode == parser.DropCascade {
			return &specDropLanguageCascade, true
		}
		return &specDropLanguageRestrict, true
	case *parser.AlterRoutine:
		return &specAlterRoutine, true
	case *parser.DropRoutine:
		if s.Mode == parser.DropCascade {
			return &specDropRoutineCascade, true
		}
		return &specDropRoutineRestrict, true
	case *parser.CreateOperatorFamily:
		return &specCreateOperatorFamily, true
	case *parser.AlterOperatorFamily:
		if s.Action == parser.AlterOperatorFamilyActionDrop {
			return &specAlterOperatorFamilyDrop, true
		}
		return &specAlterOperatorFamily, true
	case *parser.DropOperatorFamily:
		if s.Mode == parser.DropCascade {
			return &specDropOperatorFamilyCascade, true
		}
		return &specDropOperatorFamilyRestrict, true
	case *parser.CreateOperatorClass:
		return &specCreateOperatorClass, true
	case *parser.AlterOperatorClass:
		return &specAlterOperatorClass, true
	case *parser.DropOperatorClass:
		if s.Mode == parser.DropCascade {
			return &specDropOperatorClassCascade, true
		}
		return &specDropOperatorClassRestrict, true
	case *parser.CreateOperator:
		return &specCreateOperator, true
	case *parser.AlterOperator:
		return &specAlterOperator, true
	case *parser.DropOperator:
		if s.Mode == parser.DropCascade {
			return &specDropOperatorCascade, true
		}
		return &specDropOperatorRestrict, true
	case *parser.CreateDomain:
		return &specCreateDomain, true
	case *parser.AlterDomain:
		return &specAlterDomain, true
	case *parser.DropDomain:
		if s.Mode == parser.DropCascade {
			return &specDropDomainCascade, true
		}
		return &specDropDomainRestrict, true
	case *parser.AlterType:
		return &specAlterType, true
	case *parser.DropType:
		if s.Mode == parser.DropCascade {
			return &specDropTypeCascade, true
		}
		return &specDropTypeRestrict, true
	case *parser.CreateSchema:
		return &specCreateSchema, true
	case *parser.AlterSchema:
		return &specAlterSchema, true
	case *parser.DropSchema:
		if s.Cascade {
			return &specDropSchemaCascade, true
		}
		return &specDropSchemaRestrict, true
	}
	return nil, false
}

func stageAlterStatisticsRenameLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageRenameStatistics(c.SchemaHost, c.Auth, stmt.(*parser.AlterStatisticsRename))
}

func stageAlterStatisticsSchemaLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageStatisticsNamespace(c.SchemaHost, c.Auth, stmt.(*parser.AlterStatisticsSchema))
}

func stageAlterStatisticsTargetLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageAlterStatisticsTarget(c.SchemaHost, c.Auth, stmt.(*parser.AlterStatisticsTarget))
}

func stageCreateStatisticsLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageCreateStatistics(c.SchemaHost, c.Auth, stmt.(*parser.CreateStatistics), c.Input)
}

func stageDropStatisticsLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageDropStatistics(c.SchemaHost, c.Auth, stmt.(*parser.DropStatistics))
}

func stageCreateParserLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageCreateParser(c.SchemaHost, c.Auth, stmt.(*parser.CreateParser))
}

func stageAlterParserLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageAlterParser(c.SchemaHost, c.Auth, stmt.(*parser.AlterParser))
}

func stageDropParserLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageDropParser(c.SchemaHost, c.Auth, stmt.(*parser.DropParser))
}

func stageCreateConfigurationLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageCreateConfiguration(c.SchemaHost, c.Auth, stmt.(*parser.CreateConfiguration))
}

func stageAlterConfigurationLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageAlterConfiguration(c.SchemaHost, c.Auth, stmt.(*parser.AlterConfiguration))
}

func stageDropConfigurationLocked(c *schemaStageContext, stmt parser.Statement) error {
	return schemadef.StageDropConfiguration(c.SchemaHost, c.Auth, stmt.(*parser.DropConfiguration))
}

func stageSubscriptionLocked(c *schemaStageContext, stmt parser.Statement) error {
	return subscription.Stage(c.DDLHost, c.Auth, stmt.(*parser.Subscription))
}

func stagePublicationLocked(c *schemaStageContext, stmt parser.Statement) error {
	return publication.Stage(publicationHost{c.DDLHost}, c.Auth, stmt.(*parser.Publication), c.Input)
}

func stageEventTriggerLocked(c *schemaStageContext, stmt parser.Statement) error {
	if err := routine.StageEventTrigger(c.DDLHost, c.Auth, stmt); err != nil {
		return err
	}
	if _, create := stmt.(*parser.CreateEventTrigger); !create && len(c.Stage.DomainBases) != 0 {
		if scope := core.ActiveScopeOfLease(c.Op.Lease); scope.UsesCatalogOverlay() {
			c.Stage.FinishAuthority = c.Auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
		}
	}
	return nil
}

func stageCreateTemplateLocked(c *schemaStageContext, stmt parser.Statement) error {
	return extension.StageCreateTemplate(c.SchemaHost, c.Auth, stmt.(*parser.CreateTemplate))
}

func stageAlterTemplateLocked(c *schemaStageContext, stmt parser.Statement) error {
	return extension.StageAlterTemplate(c.SchemaHost, c.Auth, stmt.(*parser.AlterTemplate))
}

func stageDropTemplateLocked(c *schemaStageContext, stmt parser.Statement) error {
	return extension.StageDropTemplate(c.SchemaHost, c.Auth, stmt.(*parser.DropTemplate))
}

func stageCreateDictionaryLocked(c *schemaStageContext, stmt parser.Statement) error {
	return extension.StageCreateDictionary(c.SchemaHost, c.Auth, stmt.(*parser.CreateDictionary))
}

func stageAlterDictionaryLocked(c *schemaStageContext, stmt parser.Statement) error {
	return extension.StageAlterDictionary(c.SchemaHost, c.Auth, stmt.(*parser.AlterDictionary))
}

func stageDropDictionaryLocked(c *schemaStageContext, stmt parser.Statement) error {
	return extension.StageDropDictionary(c.SchemaHost, c.Auth, stmt.(*parser.DropDictionary))
}

func stageCreateAccessMethodLocked(c *schemaStageContext, stmt parser.Statement) error {
	return index.StageCreateAccessMethod(c.RoutineHost, c.Auth, stmt.(*parser.CreateAccessMethod))
}

func stageDropAccessMethodLocked(c *schemaStageContext, stmt parser.Statement) error {
	return index.StageDropAccessMethod(c.RoutineHost, c.Auth, stmt.(*parser.DropAccessMethod))
}

func stageCreateTransformLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageCreateTransform(c.Op.Context(), c.RoutineHost, c.Auth, stmt.(*parser.CreateTransform))
}

func stageDropTransformLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageDropTransform(c.RoutineHost, c.Auth, stmt.(*parser.DropTransform))
}

func stageCreateCastLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageCreateCast(c.RoutineHost, c.Auth, stmt.(*parser.CreateCast))
}

func stageDropCastLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageDropCast(c.RoutineHost, c.Auth, stmt.(*parser.DropCast))
}

func stageCreateCompositeLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageCreateCompositeLocked(c.TypeHost, c.Auth, stmt.(*parser.CreateComposite))
}

func stageCreateCollationLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageCreateCollationLocked(c.TypeHost, c.Auth, stmt.(*parser.CreateCollation))
}

func stageAlterCollationLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageAlterCollationLocked(c.TypeHost, c.Auth, stmt.(*parser.AlterCollation))
}

func stageDropCollationLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageDropCollationLocked(c.TypeHost, c.Auth, stmt.(*parser.DropCollation))
}

func stageCreateConversionLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageCreateConversionLocked(c.TypeHost, c.Auth, stmt.(*parser.CreateConversion))
}

func stageAlterConversionLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageAlterConversionLocked(c.TypeHost, c.Auth, stmt.(*parser.AlterConversion))
}

func stageDropConversionLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageDropConversionLocked(c.TypeHost, c.Auth, stmt.(*parser.DropConversion))
}

func stageCreateAggregateLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageCreateAggregate(c.RoutineHost, c.Auth, stmt.(*parser.CreateAggregate), c.Input)
}

func stageCreateFunctionLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageCreateFunction(c.RoutineHost, c.Auth, stmt.(*parser.CreateFunction), c.Input)
}

func stageCreateLanguageLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageCreateLanguage(c.RoutineHost, c.Auth, stmt.(*parser.CreateLanguage))
}

func stageAlterLanguageLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageAlterLanguage(c.RoutineHost, c.Auth, stmt.(*parser.AlterLanguage))
}

func stageDropLanguageLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageDropLanguage(c.RoutineHost, c.Auth, stmt.(*parser.DropLanguage))
}

func stageAlterRoutineLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageAlterRoutine(c.RoutineHost, c.Auth, stmt.(*parser.AlterRoutine))
}

func stageDropRoutineLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageDropRoutine(c.RoutineHost, c.Auth, stmt.(*parser.DropRoutine))
}

func stageCreateOperatorFamilyLocked(c *schemaStageContext, stmt parser.Statement) error {
	return index.StageCreateOperatorFamily(c.RoutineHost, c.Auth, stmt.(*parser.CreateOperatorFamily))
}

func stageAlterOperatorFamilyLocked(c *schemaStageContext, stmt parser.Statement) error {
	return index.StageAlterOperatorFamily(c.RoutineHost, c.Auth, stmt.(*parser.AlterOperatorFamily))
}

func stageDropOperatorFamilyLocked(c *schemaStageContext, stmt parser.Statement) error {
	return index.StageDropOperatorFamily(c.RoutineHost, c.Auth, stmt.(*parser.DropOperatorFamily))
}

func stageCreateOperatorClassLocked(c *schemaStageContext, stmt parser.Statement) error {
	return index.StageCreateOperatorClass(c.RoutineHost, c.Auth, stmt.(*parser.CreateOperatorClass))
}

func stageAlterOperatorClassLocked(c *schemaStageContext, stmt parser.Statement) error {
	return index.StageAlterOperatorClass(c.RoutineHost, c.Auth, stmt.(*parser.AlterOperatorClass))
}

func stageDropOperatorClassLocked(c *schemaStageContext, stmt parser.Statement) error {
	return index.StageDropOperatorClass(c.RoutineHost, c.Auth, stmt.(*parser.DropOperatorClass))
}

func stageCreateOperatorLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageCreateOperator(c.RoutineHost, c.Auth, stmt.(*parser.CreateOperator))
}

func stageAlterOperatorLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageAlterOperator(c.RoutineHost, c.Auth, stmt.(*parser.AlterOperator))
}

func stageDropOperatorLocked(c *schemaStageContext, stmt parser.Statement) error {
	return routine.StageDropOperator(c.RoutineHost, c.Auth, stmt.(*parser.DropOperator))
}

func stageCreateDomainLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageCreateDomainLocked(c.TypeHost, c.Auth, stmt.(*parser.CreateDomain), c.Input, c.Output)
}

func stageAlterDomainLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageAlterDomainIdentityLocked(c.TypeHost, c.Auth, stmt.(*parser.AlterDomain))
}

func stageDropDomainLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageDropDomainLocked(c.TypeHost, c.Auth, stmt.(*parser.DropDomain))
}

func stageAlterTypeLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageAlterTypeIdentityLocked(c.TypeHost, c.Auth, stmt.(*parser.AlterType))
}

func stageDropTypeLocked(c *schemaStageContext, stmt parser.Statement) error {
	return typedef.StageDropTypeLocked(c.TypeHost, c.Auth, stmt.(*parser.DropType))
}

func stageCreateSchemaLocked(c *schemaStageContext, stmt parser.Statement) error {
	staged, err := schemadef.StageCreateSchema(c.SchemaHost, c.Auth, stmt.(*parser.CreateSchema), c.Input)
	if err != nil || !staged {
		c.Stage = nil
	}
	return err
}

func stageAlterSchemaLocked(c *schemaStageContext, stmt parser.Statement) error {
	staged, err := schemadef.StageAlterSchema(c.DDLHost, c.Auth, stmt.(*parser.AlterSchema))
	if err != nil || !staged {
		c.Stage = nil
	}
	return err
}

func stageDropSchemaLocked(c *schemaStageContext, stmt parser.Statement) error {
	s := stmt.(*parser.DropSchema)
	manifest, err := schemadef.CaptureSchemaDrop(c.DDLHost, c.Auth, s)
	if err != nil {
		return err
	}
	staged, err := schemadef.StageDropSchema(c.SchemaHost, c.Auth, s, manifest)
	if err != nil || !staged {
		c.Stage = nil
	}
	return err
}

func completeCreateDictionaryLocked(
	host extension.DictionaryHost,
	auth core.AuthorizationView,
	stmt parser.Statement,
) error {
	return extension.StageCreateDictionary(host, auth, stmt.(*parser.CreateDictionary))
}

func completeAlterDictionaryLocked(
	host extension.DictionaryHost,
	auth core.AuthorizationView,
	stmt parser.Statement,
) error {
	return extension.StageAlterDictionary(host, auth, stmt.(*parser.AlterDictionary))
}

func createdDomainObject(e *core.Engine, stage *core.CatalogStage) ids.ObjectRef {
	for address, typ := range catalog.OfKind[*catalog.Type](stage.Descriptors()) {
		if typ.SQLType.IsDomain() && stage.Base.Get(address) == nil {
			return e.Catalog.Domain.Ref(stage.Base.Epoch(), address)
		}
	}
	return ids.ObjectRef{}
}

func createdStatisticsObject(e *core.Engine, stage *core.CatalogStage) ids.ObjectRef {
	for address := range catalog.OfKind[*catalog.Statistics](stage.Descriptors()) {
		if stage.Base.Get(address) == nil {
			return e.Catalog.Domain.Ref(stage.Base.Epoch(), address)
		}
	}
	return ids.ObjectRef{}
}
