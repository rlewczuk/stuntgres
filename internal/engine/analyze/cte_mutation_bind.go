package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// The existing command binders share a single statement expression binder.
// Parameter finishing, dependencies and source occurrence ordinals stay outer.
func bindMutationCommand(binder *Binder, auth Authority, requiredRef ids.ObjectRef, statement parser.Statement) (Binding, error) {
	b := Binding{}
	switch s := statement.(type) {
	case *parser.Insert:
		var err error
		b.Ref, err = binder.Host.AdmittedReference(auth, s.Name, requiredRef)
		if err != nil {
			return b, err
		}
		if b.Ref != requiredRef {
			return b, ids.ErrCatalogReplaced
		}
		b.Relation = auth.ReadCatalog().MustRelation(b.Ref.Address)
		if b.Relation.RelationKind == catalog.CompositeRelation {
			return b, typedef.CompositeOpenError(b.Relation, s.Name.Parts[0].Pos)
		}
		if b.Relation.RelationKind == catalog.IndexRelation {
			return b, TableKindError(b.Relation, "insert into")
		}
		binder.Target.InsertTarget = b.Relation
		if binder.Target.RuleNamespace != nil || binder.Consumer.frozenDefinition {
			// Reserve a mutation lexical frame without exposing INSERT's target.
			binder.Query.Frame = 1
			// SELECT frame allocation stays monotonic across stored modifiers.
		}
		if binder.Host.ReplayInsertAuthority() && len(b.Relation.ColumnMeta.Identities) != 0 && s.Override != parser.OverrideSystem {
			return b, sqlstate.New("0A000", "restore identity rows require OVERRIDING SYSTEM VALUE")
		}
		if !b.Relation.VirtualView {
			b.Storage = binder.Host.AuthorizationStorage(auth, b.Ref.Address)
			if b.Storage == nil && b.Relation.RelationKind == catalog.TableRelation {
				return b, fmt.Errorf("stuntgres: relation storage is missing")
			}
		}
		if s.Source != nil && s.Source.Select != nil && binder.capturesReleaseQuery() {
			// The released INSERT-SELECT transform moves the rule's pseudo
			// entries into the SELECT. The mutation itself starts at target 1.
			state := binder.releaseState()
			if state.ruleOwner {
				state.rtable, state.ruleOwner = nil, false
			}
		}
		binder.prepareReleaseMutation(b.Relation, b.Ref, s.Alias.Text, false, releaseInsertPerm)
		// The write target is a diagnostic candidate, never an input row.
		target := RelationNamespace(auth.ReadCatalog(), b.Relation, b.Ref, QueryTargetLeaf)
		target.Qualifiers[0].LateralForbidden = true
		if s.Alias.Text != "" {
			target.Qualifiers[0].Name, target.Qualifiers[0].Alias = s.Alias.Text, s.Alias.Text
		}
		binder.Query.Hidden = append(binder.Query.Hidden, target.Qualifiers[0])
		if err := bindInsertInput(&b, binder, auth, s); err != nil {
			return b, err
		}
		if binder.capturesReleaseQuery() {
			state := binder.releaseState()
			var failure error
			state.insertTargets, state.insertFrom, failure = binder.releaseInsertTargets(&b, s.DefaultValues)
			state.fail(failure)
		}
		if err := bindInsertConflict(&b, binder, auth, s.Conflict); err != nil {
			return b, err
		}
		if err := bindInsertConflictUpdate(&b, binder, s); err != nil {
			return b, err
		}
		if err := bindInsertReturning(&b, binder, auth, s); err != nil {
			return b, err
		}
	case *parser.Merge:
		if binder.capturesReleaseQuery() {
			binder.releaseState().mergeTarget = true
		}
		if err := bindMerge(&b, binder, auth, requiredRef, s); err != nil {
			return b, err
		}
		active := false
		replica := auth.RuleReplica()
		if err := b.Relation.VisitRules(func(rule catalog.RuleFact) error { active = active || rule.Mode.Fires(replica); return nil }); err != nil {
			return b, err
		}
		if active {
			return b, &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "0A000",
				Message:             fmt.Sprintf(`cannot execute MERGE on relation "%s"`, b.Relation.Name()),
				Detail:              "MERGE is not supported for relations with rules.",
			}
		}
	case *parser.Delete:
		var err error
		b.Ref, err = binder.Host.AdmittedReference(auth, s.Name, requiredRef)
		if err != nil {
			return b, err
		}
		if b.Ref != requiredRef {
			return b, ids.ErrCatalogReplaced
		}
		b.Relation = auth.ReadCatalog().MustRelation(b.Ref.Address)
		if b.Relation.RelationKind == catalog.CompositeRelation {
			return b, typedef.CompositeOpenError(b.Relation, s.Name.Parts[0].Pos)
		}
		if b.Relation.RelationKind == catalog.IndexRelation {
			return b, TableKindError(b.Relation, "delete from")
		}
		if !b.Relation.VirtualView {
			b.Storage = binder.Host.AuthorizationStorage(auth, b.Ref.Address)
			if b.Storage == nil && b.Relation.RelationKind == catalog.TableRelation {
				return b, fmt.Errorf("stuntgres: relation storage is missing")
			}
		}
		binder.Target.Relation, binder.Target.Ref = b.Relation, b.Ref
		if s.CurrentOf != nil {
			b.CurrentOf = s.CurrentOf.Text
		}
		binder.Target.deleteTarget, binder.Target.Name, binder.Target.alias = true, b.Relation.Name(), s.Alias.Text
		binder.Query.Auth = auth
		binder.prepareReleaseMutation(b.Relation, b.Ref, s.Alias.Text, !s.Only, releaseDeletePerm)
		target := binder.mutationTargetNamespace()
		binder.Query.Hidden = append(binder.Query.Hidden, target.Qualifiers[0])
		if s.Using != nil {
			var sources QueryNamespace
			binder.Target.deleteUsingSources = true
			b.Delete.Using, sources, err = binder.BindFrom(s.Using)
			binder.Target.deleteUsingSources = false
			if err != nil {
				return b, err
			}
			b.Delete.SourceWidth = len(sources.Frame)
			target, err = combineQueryNamespace(target, rebaseQueryNamespace(sources, len(b.Relation.Columns)))
			if err != nil {
				return b, err
			}
		}
		binder.Query.Namespace = &target
		binder.Clause.AggregateClause = "DELETE"
		if s.Where != nil {
			b.Predicate, err = binder.Bind(s.Where, ExpressionPolicy{Context: FilterContext})
			if err != nil {
				return b, err
			}
		}
		if s.Returning != nil {
			b.Returning, err = binder.BindReturning(s.Returning, ReturningDelete)
			if err != nil {
				return b, err
			}
		}
	case *parser.Update:
		var err error
		b.Ref, err = binder.Host.AdmittedReference(auth, s.Name, requiredRef)
		if err != nil {
			return b, err
		}
		if b.Ref != requiredRef {
			return b, ids.ErrCatalogReplaced
		}
		b.Relation = auth.ReadCatalog().MustRelation(b.Ref.Address)
		if b.Relation.RelationKind == catalog.CompositeRelation {
			return b, typedef.CompositeOpenError(b.Relation, s.Name.Parts[0].Pos)
		}
		if b.Relation.RelationKind == catalog.IndexRelation {
			return b, TableKindError(b.Relation, "change")
		}
		if !b.Relation.VirtualView && b.Relation.RelationKind == catalog.CatalogRelation &&
			!GuardedCatalogRelation(b.Relation) && !PGDatabaseDatistemplateUpdate(b.Relation, s) {
			return b, TableKindError(b.Relation, "change")
		}
		if !b.Relation.VirtualView {
			b.Storage = binder.Host.AuthorizationStorage(auth, b.Ref.Address)
			if b.Storage == nil && b.Relation.RelationKind == catalog.TableRelation {
				return b, fmt.Errorf("stuntgres: relation storage is missing")
			}
		}
		binder.Query.Auth = auth
		binder.prepareReleaseMutation(b.Relation, b.Ref, s.Alias.Text, !s.Only, releaseUpdatePerm)
		if err = bindUpdate(&b, binder, s); err != nil {
			return b, err
		}
		b.QuerySources = binder.Query.Sources
	}
	b.UsedColumns = binder.Target.Uses
	b.SystemAttributeRead = binder.Target.SystemAttributeRead
	b.SystemColumns = binder.Target.SystemColumns
	b.WholeRowRead = binder.Target.WholeRowRead
	b.SubqueryDemand = binder.Query.subqueryDemand
	b.VisibilitySnapshot = binder.Consumer.VisibilitySnapshot
	b.ExportRoots = binder.Consumer.ExportRoots
	if b.Relation != nil {
		switch statement.(type) {
		case *parser.Insert, *parser.Update, *parser.Merge:
			if err := binder.CaptureRetainedWriteInput(nil, b.Relation.ColumnMeta.Generations, b.Relation.Constraints.Check); err != nil {
				return b, err
			}
		}
	}
	b.QuerySources = binder.Query.Sources
	if binder.capturesReleaseQuery() {
		state := binder.releaseState()
		definitions := binder.cte.statementCTEs
		if state.mutationCTE {
			definitions = state.mutationDefinitions
		}
		release, err := binder.captureReleaseMutation(&b, statement, definitions)
		if err != nil {
			return b, err
		}
		b.ReleaseTree = release
	}
	if binder.Target.RuleNamespace == nil {
		if err := binder.Host.BindViewWrite(&b, auth, statement); err != nil {
			return b, err
		}
	}
	binder.Query.Sources = b.QuerySources
	if b.ViewWrite != nil {
		destination := b.ViewWrite.Base()
		generations, checks := destination.ColumnMeta.Generations, destination.Constraints.Check
		if b.ViewWrite.LogicalTrigger() {
			generations, checks = nil, nil
		}
		if err := binder.CaptureRetainedWriteInput(b.Insert.Defaults, generations, checks); err != nil {
			return b, err
		}
	}
	// Stored-view grafts add real source/visibility demands outside the scalar
	// binder. Retain them in both this command and the statement accumulators.
	binder.Query.subqueryDemand = binder.Query.subqueryDemand || b.SubqueryDemand
	binder.Consumer.VisibilitySnapshot = binder.Consumer.VisibilitySnapshot || b.VisibilitySnapshot
	binder.Consumer.ExportRoots = binder.Consumer.ExportRoots || b.ExportRoots
	b.SubqueryDemand = binder.Query.subqueryDemand
	b.VisibilitySnapshot = binder.Consumer.VisibilitySnapshot
	b.ExportRoots = binder.Consumer.ExportRoots
	if binder.Consumer.frozenDefinition {
		// Capture and presentation must share the same normalized syntax:
		// named routine formals are typed parameters, never missing columns.
		switch syntax := statement.(type) {
		case *parser.Merge:
			syntax.Source = binder.normalizeInListFrom(syntax.Source)
		case *parser.Update:
			syntax.From = binder.normalizeInListFrom(syntax.From)
		case *parser.Delete:
			syntax.Using = binder.normalizeInListFrom(syntax.Using)
		case *parser.Insert:
			if syntax.Source != nil && syntax.Source.Values != nil {
				syntax.Source.Values = binder.normalizeInListValues(syntax.Source.Values)
			}
		}
	}
	if binder.cte.scanOrdinal != 0 {
		// Mutation FROM/USING/source roots are executable without being SELECT
		// query registrations. Activate only their genuinely reached CTE leaves;
		// the incumbent walk excludes unused analysis-only definition edges.
		if b.Query != nil {
			activateCTESources(b.Query.Root, b.QuerySources)
		}
		if b.Update != nil {
			activateCTESources(b.Update.From, b.QuerySources)
		}
		activateCTESources(b.Delete.Using, b.QuerySources)
		if b.Merge != nil {
			activateCTESources(b.Merge.Source, b.QuerySources)
		}
	}
	return b, nil
}

// Only auxiliary commands need save/restore; ordinary DML keeps its existing
// inline binding path. Lexical CTEs and all statement accumulators are shared.
func (b *Binder) bindCTEMutation(statement parser.Statement) (Binding, error) {
	relation, ref, insertTarget := b.Target.Relation, b.Target.Ref, b.Target.InsertTarget
	updateParameters, updateInputs := b.Params.UpdateParameters, b.Params.updateInputParameters
	deleteTarget, deleteSources := b.Target.deleteTarget, b.Target.deleteUsingSources
	mergeWhenFrame, mergeInput := b.Target.mergeWhenFrame, b.Target.mergeInput
	targetName, targetAlias, uses := b.Target.Name, b.Target.alias, b.Target.Uses
	returningRead := b.Target.returningReadRequired
	systemRead := b.Target.SystemAttributeRead
	systemColumns := b.Target.SystemColumns
	wholeRowRead := b.Target.WholeRowRead
	subqueries, visibility := b.Query.subqueryDemand, b.Consumer.VisibilitySnapshot
	exportRoots := b.Consumer.ExportRoots
	singleInsert := b.Clause.stringSingleInsert
	restoreQuery := b.EnterQuery(true)
	defer func() {
		restoreQuery()
		b.Target.Relation, b.Target.Ref, b.Target.InsertTarget = relation, ref, insertTarget
		b.Params.UpdateParameters, b.Params.updateInputParameters = updateParameters, updateInputs
		b.Target.deleteTarget, b.Target.deleteUsingSources = deleteTarget, deleteSources
		b.Target.mergeWhenFrame, b.Target.mergeInput = mergeWhenFrame, mergeInput
		b.Target.Name, b.Target.alias, b.Target.Uses = targetName, targetAlias, uses
		b.Target.returningReadRequired = returningRead
		b.Target.SystemAttributeRead = systemRead
		b.Target.SystemColumns = systemColumns
		b.Target.WholeRowRead = wholeRowRead
		b.Query.subqueryDemand, b.Consumer.VisibilitySnapshot = subqueries, visibility
		b.Consumer.ExportRoots = exportRoots
		b.Clause.stringSingleInsert = singleInsert
	}()
	b.Target.Relation, b.Target.Ref, b.Target.InsertTarget = nil, ids.ObjectRef{}, nil
	b.Params.UpdateParameters, b.Params.updateInputParameters = false, nil
	b.Target.deleteTarget, b.Target.deleteUsingSources, b.Target.mergeInput = false, false, false
	b.Target.mergeWhenFrame = 0
	b.Target.Name, b.Target.alias, b.Target.Uses = "", "", nil
	b.Target.returningReadRequired, b.Query.subqueryDemand, b.Consumer.VisibilitySnapshot = false, false, false
	b.Target.SystemAttributeRead = false
	b.Target.SystemColumns = nil
	b.Target.WholeRowRead = false
	b.Consumer.ExportRoots = false
	b.Clause.stringSingleInsert = false
	b.Query.Frame = 0 // Installed mutation/RETURNING row frames are frame 1.
	oldCTEs := len(b.cte.bindings)
	defer func() { b.cte.bindings = b.cte.bindings[:oldCTEs] }()
	var definitions []*plan.CTEDefinition
	if written := parser.StatementWith(statement); len(written) != 0 {
		var err error
		definitions, err = b.bindCTEDefinitions(written, parser.StatementWithRecursive(statement))
		if err != nil {
			return Binding{}, err
		}
	}
	if b.capturesReleaseQuery() {
		state := b.releaseState()
		state.mutationCTE, state.mutationDefinitions = true, definitions
	}
	var required ids.ObjectRef
	if b.Query.lockAdmission != nil {
		for _, target := range b.Query.lockAdmission.MutationTargets {
			if target.Statement == statement {
				required = target.Ref
				break
			}
		}
	}
	if required.Domain() == nil {
		var name parser.ObjectName
		switch s := statement.(type) {
		case *parser.Insert:
			name = s.Name
		case *parser.Update:
			name = s.Name
		case *parser.Delete:
			name = s.Name
		case *parser.Merge:
			name = s.Name
		}
		var err error
		required, err = b.Host.ResolveReference(b.Query.Auth, name)
		if err != nil {
			return Binding{}, err
		}
	}
	return bindMutationCommand(b, b.Query.Auth, required, statement)
}
