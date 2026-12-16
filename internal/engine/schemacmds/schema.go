package schemacmds

import (
	"fmt"
	"slices"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/publication"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/subscription"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/engine/typecmds"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// ExecuteSchema runs the schema-element statements: CREATE, ALTER and DROP
// SCHEMA, TYPE, DOMAIN, COLLATION and CONVERSION, CREATE LANGUAGE, ALTER
// DOMAIN RENAME and SET SCHEMA, and the access method, cast, operator,
// operator family and class and routine DDL. It stages under Engine.Mu,
// admits the definition mutation and retirement with it released, and
// publishes one catalog stage.
func ExecuteSchema(
	scope *core.StatementScope,
	stmt parser.Statement,
	count int,
) (outcome core.Result, err error) {
	defer scope.CompleteUtilityOnSuccess(&err)
	e := scope.Engine()
	op := scope.Op
	input := scope.Input
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	if schema, ok := stmt.(*parser.CreateSchema); ok {
		for _, table := range schema.Tables {
			if table.PartitionOf != nil {
				return core.Result{}, expr.ErrorAt("0A000", "partition definitions in CREATE SCHEMA are unsupported", table.PartitionOf.Pos)
			}
			if table.PartitionBy != nil {
				return core.Result{}, expr.ErrorAt("0A000", "partition definitions in CREATE SCHEMA are unsupported", table.PartitionBy.Pos)
			}
		}
	}
	noticeMark := len(op.Notices)
	stage, err := stageSchemaStatement(scope, stmt, input, noticeMark)
	if err != nil || stage == nil {
		return core.Result{}, err
	}
	kind := schemaStatementOf(stmt)
	stage, err = admitDefinitionMutation(scope, stage, stmt, input, noticeMark)
	if err == nil && kind.retirement == retirementProviders {
		stage, err = admitDefinitionRetirement(scope, stage, stmt, input)
	}
	if err != nil {
		e.DiscardCatalogStage(stage)
		return core.Result{}, err
	}
	created := createdSchemaObject(e, stage, stmt)
	defer e.DiscardCatalogStage(stage)
	if kind.retirement == retirementRoots {
		if err := acquireRoutineRetirementRoots(scope, stage); err != nil {
			return core.Result{}, err
		}
	}
	if kind.identity {
		if err := admitTypeIdentity(scope, stage, stmt); err != nil {
			return core.Result{}, err
		}
	}
	if err := tablecmds.AcquireTypedSources(scope, stage, kind.typedSource); err != nil {
		return core.Result{}, err
	}
	var removedRelations []ids.ObjectAddress
	for address, removal := range stage.Removals() {
		if _, ok := removal.Descriptor.(*catalog.Relation); ok {
			removedRelations = append(removedRelations, address)
		}
	}
	for ref := range stage.SelectedDropRoots() {
		if _, relation := stage.Base.Relation(ref.Address); relation && !slices.Contains(removedRelations, ref.Address) {
			removedRelations = append(removedRelations, ref.Address)
		}
	}
	slices.SortFunc(removedRelations, ids.CompareObjectID)
	for _, address := range removedRelations {
		ref := e.Catalog.Domain.Ref(stage.Base.Epoch(), address)
		if err := scope.AcquireSequence(ref, lock.AccessExclusive, true); err != nil {
			return core.Result{}, err
		}
	}
	roots := stage.DomainTargets
	if len(removedRelations) != 0 {
		roots = append(slices.Clone(roots), removedRelations...)
	}
	drop := core.StageDropProvider(op.Context(), stage, scope, nil, nil)
	dependencies, err := drop.PrepareExpressionDependencies(roots, kind.dropMode(), ids.ObjectAddress{})
	if err != nil {
		return core.Result{}, err
	}
	if err = stage.ApplySelectedDropRoots(dependencies); err != nil {
		return core.Result{}, err
	}
	if err = drop.ApplyExpressionDependencies(dependencies); err != nil {
		return core.Result{}, err
	}
	if err := drop.ApplyOwnedExpressionDependencies(dependencies); err != nil {
		return core.Result{}, err
	}
	stage.Drop.SchemaCascadeNames = append(stage.Drop.SchemaCascadeNames, stage.Drop.CascadeNames...)
	for a := range stage.Removals() {
		if r, ok := stage.Base.Relation(a); ok && r.RelationKind == catalog.SequenceRelation {
			if err := scope.AcquireSequence(e.Catalog.Domain.Ref(stage.Base.Epoch(), a), lock.AccessExclusive, true); err != nil {
				return core.Result{}, err
			}
		}
	}
	if _, ok := stmt.(*parser.CreateSchema); ok {
		if err := scope.AcquireDefinitionProviders(stage); err != nil {
			return core.Result{}, err
		}
	}
	scope.ReleaseReplacementRead()
	prepared, err := e.ValidateCatalogStage(op.Context(), stage)
	if err != nil {
		return core.Result{}, err
	}
	_, err = e.PublishCatalogOperation(op, scope, prepared, core.PublishToken{Epoch: stage.Base.Epoch()})
	if creation, ok := stmt.(*parser.CreateSchema); ok && creation.IfNotExists && err != nil {
		skipped, failure := skipConcurrentSchema(scope, stage, creation, err)
		if skipped {
			return core.Result{}, nil
		}
		err = failure
	}
	if err == nil {
		for _, ns := range catalog.OfKind[*catalog.Namespace](stage.Descriptors()) {
			if !ns.TemporaryToast && ns.Temporary == op.Session.SessionToken {
				op.Session.TemporaryNamespace = ns.Address()
			}
		}
		if kind.drop == dropCascade {
			view.EmitCascade(op, stage.Drop.SchemaCascadeNames)
		}
	}
	if err != nil {
		return core.Result{}, err
	}
	return core.Result{Created: created}, nil
}

// ExecuteAlterDomain routes ALTER DOMAIN RENAME and SET SCHEMA through the
// schema statements and the remaining actions to typecmds.
func ExecuteAlterDomain(scope *core.StatementScope, s *parser.AlterDomain, count int) (core.Result, error) {
	if s.Action == parser.DomainRename || s.Action == parser.DomainSetSchema {
		return ExecuteSchema(scope, s, count)
	}
	return typecmds.ExecuteAlterDomain(scope, s, count)
}

// stageSchemaStatement builds the first catalog stage of stmt. Dictionaries
// compile their shipped resources with Engine.Mu released, DROP SCHEMA admits
// its manifest first, and CREATE COLLATION takes the collation catalog lock
// between its two locked phases. A nil stage without error means there is
// nothing to publish.
func stageSchemaStatement(
	scope *core.StatementScope,
	stmt parser.Statement,
	input sqltype.InputEnvironment,
	noticeMark int,
) (*core.CatalogStage, error) {
	e := scope.Engine()
	op := scope.Op
	switch s := stmt.(type) {
	case *parser.CreateDictionary, *parser.AlterDictionary:
		return StageDictionaryDetached(e, op, stmt)
	case *parser.DropSchema:
		manifest, err := acquireSchemaDrop(scope, s)
		if err != nil {
			return nil, err
		}
		e.Mu.Lock()
		stage, err := stageSchemaDropLocked(e, op, s, manifest)
		e.Mu.Unlock()
		return stage, err
	case *parser.CreateCollation:
		e.Mu.Lock()
		stage, plan, err := prepareCollationCreateLocked(e, op, s)
		e.Mu.Unlock()
		if err != nil || !plan.NeedsCatalogLock() {
			e.DiscardCatalogStage(stage)
			return nil, err
		}
		// Only the protected cross-encoding/insertion phase waits. Preparation
		// retains the original exact-key absence for concurrent index errors.
		if err = acquireCollationCatalog(scope, stage.Base); err != nil {
			op.Notices = op.Notices[:noticeMark]
			e.DiscardCatalogStage(stage)
			return nil, err
		}
		e.Mu.Lock()
		stage, err = completeCollationCreateLocked(e, op, stage, &plan)
		e.Mu.Unlock()
		if err != nil {
			op.Notices = op.Notices[:noticeMark]
			e.DiscardCatalogStage(stage)
			return nil, err
		}
		return stage, nil
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return stageSchemaLocked(e, op, stmt, input, scope.Output)
}

// createdSchemaObject is the fresh domain or statistics object stmt created.
// Restore pairs ownership with this actual identity; it never resolves an
// arbitrary later object by name.
func createdSchemaObject(e *core.Engine, stage *core.CatalogStage, stmt parser.Statement) ids.ObjectRef {
	switch stmt.(type) {
	case *parser.CreateDomain:
		for address, typ := range catalog.OfKind[*catalog.Type](stage.Descriptors()) {
			if typ.SQLType.IsDomain() && stage.Base.Get(address) == nil {
				return e.Catalog.Domain.Ref(stage.Base.Epoch(), address)
			}
		}
	case *parser.CreateStatistics:
		for address := range catalog.OfKind[*catalog.Statistics](stage.Descriptors()) {
			if stage.Base.Get(address) == nil {
				return e.Catalog.Domain.Ref(stage.Base.Epoch(), address)
			}
		}
	}
	return ids.ObjectRef{}
}

// admitTypeIdentity locks the type that ALTER DOMAIN or ALTER TYPE renames or
// moves, and a composite's backing relation for RENAME, then rechecks under
// current authority that both are unchanged and that the actor owns the type.
// The identity stager records its exact source before companion displacement.
// Identity authority has no scalar heap resource.
func admitTypeIdentity(scope *core.StatementScope, stage *core.CatalogStage, stmt parser.Statement) error {
	e := scope.Engine()
	op := scope.Op
	source := stage.DomainBases[0]
	ref := e.Catalog.Domain.Ref(stage.Base.Epoch(), source.Address())
	if err := scope.AcquireSequence(ref, lock.TypeExclusive, true); err != nil {
		return err
	}
	// Composite RENAME owns its actual backing relation, just as the
	// relation rename owner does. SET SCHEMA only mutates tuple metadata.
	backing := ids.ObjectAddress{}
	if identity, ok := stmt.(*parser.AlterType); ok && !identity.SetSchema {
		typ := source.(*catalog.Type)
		if typ.SQLType.IsComposite() {
			backing = typ.OwningRelation
			if err := scope.AcquireSequence(e.Catalog.Domain.Ref(ref.Epoch, backing), lock.AccessExclusive, true); err != nil {
				return err
			}
		}
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	current, err := e.AuthorizationLocked(op)
	if err == nil && (current.Catalog.Epoch() != ref.Epoch || current.Catalog.Get(ref.Address) != source) {
		err = ids.ErrCatalogReplaced
	}
	if err == nil && backing != (ids.ObjectAddress{}) && current.Catalog.Get(backing) != stage.Base.Get(backing) {
		err = ids.ErrCatalogReplaced
	}
	if err == nil {
		err = current.Check(access.Requirement{Object: ref, OwnerOnly: true})
	}
	return err
}

// Preparation owns the normal candidate, including any newly materialized TEMP
// namespace. No collation OID or provider instance is allocated before admission.
func prepareCollationCreateLocked(
	e *core.Engine,
	op *session.Operation,
	stmt *parser.CreateCollation,
) (*core.CatalogStage, typedef.CollationCreatePlan, error) {
	auth, err := schemaAuthorizationLocked(e, op)
	if err != nil {
		return nil, typedef.CollationCreatePlan{}, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	plan, err := typedef.PrepareCreateCollationLocked(typecmds.NewTypeHost(e, op, stage), auth, stmt)
	return stage, plan, err
}

func completeCollationCreateLocked(
	e *core.Engine,
	op *session.Operation,
	prepared *core.CatalogStage,
	plan *typedef.CollationCreatePlan,
) (*core.CatalogStage, error) {
	auth, err := schemaAuthorizationLocked(e, op)
	if err != nil {
		return prepared, err
	}
	if auth.Catalog.Domain() != prepared.Base.Domain() || auth.Catalog.Epoch() != prepared.Base.Epoch() {
		return prepared, ids.ErrCatalogReplaced
	}
	stage := prepared
	if auth.Catalog.State() != prepared.Base.State() {
		stage = e.BeginCatalogStage(auth.Catalog)
		for _, descriptor := range prepared.Descriptors() {
			if err = stage.Create(descriptor); err != nil {
				e.DiscardCatalogStage(stage)
				return prepared, err
			}
		}
		e.DiscardCatalogStage(prepared)
	}
	stage.AuthorizeLocked(auth, op.Session)
	host := typecmds.NewTypeHost(e, op, stage)
	err = typedef.StagePreparedCollationLocked(host, auth, plan)
	return stage, err
}

// schemaAuthorizationLocked supplies the same current authority and early
// context/actor gates to both ordinary schema staging and admitted schema DROP.
func schemaAuthorizationLocked(e *core.Engine, op *session.Operation) (core.AuthorizationView, error) {
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return core.AuthorizationView{}, err
	}
	if err := op.Context().Err(); err != nil {
		return core.AuthorizationView{}, err
	}
	if _, err := auth.Roles.Descriptor(auth.State.CurrentUser); err != nil {
		return core.AuthorizationView{}, err
	}
	return auth, nil
}

// stageSchemaDropLocked recaptures authority, validates the whole admitted
// manifest and constructs its exact target stage without an unlocked handoff.
func stageSchemaDropLocked(e *core.Engine, op *session.Operation, stmt *parser.DropSchema, manifest schemadef.SchemaDropManifest) (*core.CatalogStage, error) {
	auth, err := schemaAuthorizationLocked(e, op)
	if err != nil {
		return nil, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	if staged, err := schemadef.StageDropSchema(newSchemaHost(e, op, stage), auth, stmt, manifest); err != nil || !staged {
		return nil, err
	}
	return stage, nil
}

// stageSchemaLocked stages one schema-element statement in a new catalog
// stage, entering and returning under Engine.Mu. Routine setting normalization
// may suspend this same command stack without locks before exact readmission.
func stageSchemaLocked(
	e *core.Engine,
	op *session.Operation,
	stmt parser.Statement,
	input sqltype.InputEnvironment,
	output sqltype.OutputEnvironment,
) (*core.CatalogStage, error) {
	auth, err := schemaAuthorizationLocked(e, op)
	if err != nil {
		return nil, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	host := core.DDLHost{E: e, Op: op, CatalogStage: stage}
	typeHost, routineHost, schemaHost := typecmds.TypeHost{TableHost: tablecmds.TableHost{DDLHost: host}}, RoutineHost{host}, SchemaHost{host}
	switch s := stmt.(type) {
	case *parser.AlterStatisticsRename:
		err = schemadef.StageRenameStatistics(schemaHost, auth, s)
	case *parser.AlterStatisticsSchema:
		err = schemadef.StageStatisticsNamespace(schemaHost, auth, s)
	case *parser.AlterStatisticsTarget:
		err = schemadef.StageAlterStatisticsTarget(schemaHost, auth, s)
	case *parser.CreateStatistics:
		err = schemadef.StageCreateStatistics(schemaHost, auth, s, input)
	case *parser.DropStatistics:
		err = schemadef.StageDropStatistics(schemaHost, auth, s)
	case *parser.CreateParser:
		err = schemadef.StageCreateParser(schemaHost, auth, s)
	case *parser.AlterParser:
		err = schemadef.StageAlterParser(schemaHost, auth, s)
	case *parser.DropParser:
		err = schemadef.StageDropParser(schemaHost, auth, s)
	case *parser.CreateConfiguration:
		err = schemadef.StageCreateConfiguration(schemaHost, auth, s)
	case *parser.AlterConfiguration:
		err = schemadef.StageAlterConfiguration(schemaHost, auth, s)
	case *parser.DropConfiguration:
		err = schemadef.StageDropConfiguration(schemaHost, auth, s)
	case *parser.Subscription:
		err = subscription.Stage(host, auth, s)
	case *parser.Publication:
		err = publication.Stage(publicationHost{host}, auth, s, input)
	case *parser.CreateEventTrigger, *parser.AlterEventTrigger, *parser.DropEventTrigger:
		if err = routine.StageEventTrigger(host, auth, stmt); err != nil {
			return nil, err
		}
		if _, create := stmt.(*parser.CreateEventTrigger); !create && len(stage.DomainBases) != 0 {
			if scope := core.ActiveScopeOfLease(op.Lease); scope.UsesCatalogOverlay() {
				stage.FinishAuthority = auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
			}
		}
	case *parser.CreateTemplate:
		err = extension.StageCreateTemplate(schemaHost, auth, s)
	case *parser.AlterTemplate:
		err = extension.StageAlterTemplate(schemaHost, auth, s)
	case *parser.DropTemplate:
		err = extension.StageDropTemplate(schemaHost, auth, s)
	case *parser.CreateDictionary:
		err = extension.StageCreateDictionary(schemaHost, auth, s)
	case *parser.AlterDictionary:
		err = extension.StageAlterDictionary(schemaHost, auth, s)
	case *parser.DropDictionary:
		err = extension.StageDropDictionary(schemaHost, auth, s)
	case *parser.CreateAccessMethod:
		err = index.StageCreateAccessMethod(routineHost, auth, s)
	case *parser.DropAccessMethod:
		err = index.StageDropAccessMethod(routineHost, auth, s)
	case *parser.CreateTransform:
		err = routine.StageCreateTransform(op.Context(), routineHost, auth, s)
	case *parser.DropTransform:
		err = routine.StageDropTransform(routineHost, auth, s)
	case *parser.CreateCast:
		err = routine.StageCreateCast(routineHost, auth, s)
	case *parser.DropCast:
		err = routine.StageDropCast(routineHost, auth, s)
	case *parser.CreateComposite:
		err = typedef.StageCreateCompositeLocked(typeHost, auth, s)
	case *parser.CreateCollation:
		err = typedef.StageCreateCollationLocked(typeHost, auth, s)
	case *parser.AlterCollation:
		err = typedef.StageAlterCollationLocked(typeHost, auth, s)
	case *parser.DropCollation:
		err = typedef.StageDropCollationLocked(typeHost, auth, s)
	case *parser.CreateConversion:
		err = typedef.StageCreateConversionLocked(typeHost, auth, s)
	case *parser.AlterConversion:
		err = typedef.StageAlterConversionLocked(typeHost, auth, s)
	case *parser.DropConversion:
		err = typedef.StageDropConversionLocked(typeHost, auth, s)
	case *parser.CreateAggregate:
		err = routine.StageCreateAggregate(routineHost, auth, s, input)
	case *parser.CreateFunction:
		err = routine.StageCreateFunction(routineHost, auth, s, input)
	case *parser.CreateLanguage:
		err = routine.StageCreateLanguage(routineHost, auth, s)
	case *parser.AlterLanguage:
		err = routine.StageAlterLanguage(routineHost, auth, s)
	case *parser.DropLanguage:
		err = routine.StageDropLanguage(routineHost, auth, s)
	case *parser.AlterRoutine:
		err = routine.StageAlterRoutine(routineHost, auth, s)
	case *parser.DropRoutine:
		err = routine.StageDropRoutine(routineHost, auth, s)
	case *parser.CreateOperatorFamily:
		err = index.StageCreateOperatorFamily(routineHost, auth, s)
	case *parser.AlterOperatorFamily:
		err = index.StageAlterOperatorFamily(routineHost, auth, s)
	case *parser.DropOperatorFamily:
		err = index.StageDropOperatorFamily(routineHost, auth, s)
	case *parser.CreateOperatorClass:
		err = index.StageCreateOperatorClass(routineHost, auth, s)
	case *parser.AlterOperatorClass:
		err = index.StageAlterOperatorClass(routineHost, auth, s)
	case *parser.DropOperatorClass:
		err = index.StageDropOperatorClass(routineHost, auth, s)
	case *parser.CreateOperator:
		err = routine.StageCreateOperator(routineHost, auth, s)
	case *parser.AlterOperator:
		err = routine.StageAlterOperator(routineHost, auth, s)
	case *parser.DropOperator:
		err = routine.StageDropOperator(routineHost, auth, s)
	case *parser.CreateDomain:
		err = typedef.StageCreateDomainLocked(typeHost, auth, s, input, output)
	case *parser.AlterDomain:
		err = typedef.StageAlterDomainIdentityLocked(typeHost, auth, s)
	case *parser.DropDomain:
		err = typedef.StageDropDomainLocked(typeHost, auth, s)
	case *parser.AlterType:
		err = typedef.StageAlterTypeIdentityLocked(typeHost, auth, s)
	case *parser.DropType:
		err = typedef.StageDropTypeLocked(typeHost, auth, s)
	case *parser.CreateSchema:
		if staged, err := schemadef.StageCreateSchema(schemaHost, auth, s, input); err != nil || !staged {
			return nil, err
		}
	case *parser.AlterSchema:
		if staged, err := schemadef.StageAlterSchema(host, auth, s); err != nil || !staged {
			return nil, err
		}
	case *parser.DropSchema:
		manifest, err := schemadef.CaptureSchemaDrop(host, auth, s)
		if err != nil {
			return nil, err
		}
		if staged, err := schemadef.StageDropSchema(schemaHost, auth, s, manifest); err != nil || !staged {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("stuntgres: invalid schema statement")
	}
	if err != nil {
		return nil, err
	}
	return stage, nil
}
