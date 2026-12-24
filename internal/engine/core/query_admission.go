package core

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/core/explain"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (s *StatementScope) AcquireQueryRelations(statement parser.Statement, authorityStmt parser.Statement, execute bool) error {
	admission, tables, queries, err := analyze.NewLockAdmission(statement, s.Engine().AnalysisHost(s.Op).LookupNamedRelation)
	if err != nil {
		return err
	}
	return s.acquireAdmittedQueryRelations(admission, tables, queries, authorityStmt, execute)
}

func (s *StatementScope) acquireAdmittedQueryRelations(
	admission analyze.LockAdmission,
	tables []*parser.TableReference,
	queries []*parser.Select,
	authorityStmt parser.Statement,
	execute bool,
) error {
	admission.Definition = s.QueryLockAdmission.Definition
	s.QueryLockAdmission = admission
	for i, table := range tables {
		if admission.NamedRelations[table] {
			continue
		}
		mark := admission.TableMark(table)
		selection := &parser.Select{From: table}
		if mark.Mode != 0 {
			selection.Locking = []parser.RowLockClause{{Mode: parser.RowLockClauseMode(analyze.RowLockClause(mark.Mode)), Wait: mark.Wait}}
		}
		if s.prepared.reuse != nil {
			prior, ok := s.prepared.reuse.Sources[table]
			if !ok || prior.Query != admission.RetainedQuery(table) {
				return ids.ErrCatalogReplaced
			}
			s.QueryLockAdmission.TableQueries[table] = analyze.PreparedSource{Query: queries[i], Ref: prior.Ref}
		}
		if err := s.acquireRelationTarget(selection, authorityStmt, execute, true); err != nil {
			return analyze.FutureCTEError(err, admission.FutureCTE[table])
		}
		leaf := &s.QuerySources[len(s.QuerySources)-1]
		// Keep SQL marks in the admission manifest for exact binder validation.
		// pg_sequences drops only effective physical marks during source capture.
		leaf.Mark, leaf.Query, leaf.Table, leaf.Only = mark, queries[i], table, table.Only
		entry := s.QueryLockAdmission.TableQueries[table]
		entry.Query, entry.Ref = queries[i], leaf.Ref
		s.QueryLockAdmission.TableQueries[table] = entry
	}
	return nil
}

// CurrentQuerySourceLocked validates an admitted leaf against catalogView and
// the storage journal changes sees (view.CurrentQuerySource).
func CurrentQuerySourceLocked(e *Engine, catalogView catalog.Read, changes *session.Journal, source exec.Leaf) (*catalog.Relation, error) {
	return view.CurrentQuerySource(catalogView, e.Catalog.Domain, e.Catalog.State.Epoch(), e.PrivateStorageLocked(changes, source.Ref.Address), source)
}

func (s *StatementScope) ValidateQuerySources(leaves []exec.Leaf) error {
	if len(s.mutations) != 0 && len(leaves) != len(s.QuerySources) {
		for _, grant := range s.QuerySources {
			found := false
			for _, leaf := range leaves {
				if leaf.Table != grant.Table {
					continue
				}
				found = true
				if leaf.Ref != grant.Ref || leaf.Relation != grant.Relation || leaf.Storage != grant.Storage || leaf.Mark != grant.Mark || leaf.Only != grant.Only {
					return ids.ErrCatalogReplaced
				}
				break
			}
			if !found {
				return ids.ErrCatalogReplaced
			}
		}
		e := s.Engine()
		catalog := e.PrivateCatalogLocked(s.PendingCatalog())
		for _, leaf := range leaves {
			if _, err := CurrentQuerySourceLocked(e, catalog, s.PendingCatalog(), leaf); err != nil {
				return err
			}
		}
		s.QuerySources = leaves
		return nil
	}
	if len(leaves) != len(s.QuerySources) {
		return ids.ErrCatalogReplaced
	}
	for i, leaf := range leaves {
		grant := s.QuerySources[i]
		if leaf.Ref != grant.Ref || leaf.Relation != grant.Relation || leaf.Storage != grant.Storage || leaf.Mark != grant.Mark || leaf.Only != grant.Only {
			return ids.ErrCatalogReplaced
		}
	}
	if len(s.mutations) != 0 {
		s.QuerySources = leaves
	}
	return nil
}

// Called once with e.mu held: all table roots share this statement frontier.
func (e *Engine) CaptureQuerySourcesRelock(scope *StatementScope, leaves []exec.Leaf, singleton bool) (*exec.Source, error) {
	if scope.authority == nil {
		scope.authority = &exec.Authority{Host: HostOf(scope), RoutineCatalog: scope.RoutineAuth.Catalog}
	}
	if command := scope.rlsCommand; command != nil && command.sources != nil {
		prepared := command.sources
		if len(prepared.leaves) != len(leaves) {
			return nil, ids.ErrCatalogReplaced
		}
		for i, leaf := range leaves {
			prior := prepared.leaves[i]
			if prior.Ref != leaf.Ref ||
				prior.Relation != leaf.Relation ||
				prior.Storage != leaf.Storage ||
				prior.Mark != leaf.Mark ||
				prior.Only != leaf.Only ||
				prior.Principal != leaf.Principal ||
				prior.RuleUpdate != leaf.RuleUpdate ||
				prior.AnalysisOnly != leaf.AnalysisOnly {
				return nil, ids.ErrCatalogReplaced
			}
		}
		prepared.singleton = singleton
		if err := e.materializePolicySourcesLocked(scope); err != nil {
			return nil, err
		}
		source, err := e.capturePreparedQuerySourcesRelock(scope, prepared, scope.QueryLockContext)
		if err == nil {
			err = e.fenceRowSecurityProgramsRelock(scope)
		}
		if err != nil && source != nil {
			e.closeQuerySourceSetRelock(scope.Op.Context(), source, nil)
			source = nil
		}
		return source, err
	}
	var invoker authorization.PrincipalRef
	for _, leaf := range leaves {
		if leaf.Relation.RelationKind == catalog.ViewRelation {
			auth, err := scope.RoutineAuthorizationLocked()
			if err != nil {
				return nil, err
			}
			invoker = auth.State.CurrentUser
			break
		}
	}
	return e.CaptureQuerySourcesForInvokerRelock(scope, leaves, singleton, invoker, plan.RowMark{}, scope.QueryLockContext)
}

// CaptureCommentSnapshotLocked shares one immutable catalog/role pair across
// query providers and completed-row CHECK evaluation. The caller holds e.mu.
func (e *Engine) CaptureCommentSnapshotLocked(scope *StatementScope) error {
	if scope.Inquiry.CommentCatalog.State() == nil {
		scope.Inquiry.CommentCatalog = e.PrivateCatalogLocked(scope.PendingCatalog())
		scope.Inquiry.databaseName = scope.Op.Session.DatabaseName
		scope.Inquiry.commentRoles = e.RoleStore.Read(&e.Catalog.Owner, scope.Inquiry.CommentCatalog, e.OperationRolesLocked(scope.Op))
		if err := e.captureSharedDependencyRootsLocked(scope.Op.Context(), &scope.Inquiry); err != nil {
			return err
		}
	}
	scope.captureLargeObjectOpeningLocked(e)
	scope.Output.ACLItem = scope
	scope.Output.Regrole = scope
	scope.Output.Operator = scope
	scope.Output.Regcollation, scope.Output.Regnamespace = scope, scope
	scope.Output.RegTS = scope
	if scope.Inquiry.DeparsePath == nil {
		auth, err := e.AuthorizationLocked(scope.Op)
		if err != nil {
			return err
		}
		auth.Recapture(scope.Inquiry.CommentCatalog)
		scope.Inquiry.commentRoles = auth.Roles
		scope.Inquiry.deparseAuth = auth
		scope.Inquiry.DeparsePath, err = ReferencePath(auth)
		if err != nil {
			return err
		}
		scope.Inquiry.collationPath, err = LookupPath(auth, analyze.CollationLookup)
		if err != nil {
			return err
		}
	}
	scope.Input.Regrole = regobj.RoleInput{Roles: scope.Inquiry.commentRoles}
	input := captureRegObjectsOnPath(scope.Inquiry.deparseAuth, scope.Inquiry.collationPath)
	scope.Input.Regcollation, scope.Input.Regnamespace = input, input
	return nil
}

func (e *Engine) CaptureCheckCommentSnapshotLocked(scope *StatementScope, relation *catalog.Relation) error {
	for _, column := range relation.Columns {
		if column.Usage.Type.ContainsRegclass() ||
			column.Usage.Type.ContainsOperatorAlias() ||
			column.Usage.Type.ContainsACLItem() ||
			column.Usage.Type.ContainsRegObject() ||
			column.Usage.Type.ContainsRegTS() {
			if err := e.CaptureCommentSnapshotLocked(scope); err != nil {
				return err
			}
			scope.Output.Regclass = scope
			return nil
		}
	}
	for _, definition := range relation.ColumnMeta.Defaults {
		if definition.CatalogSnapshot {
			return e.CaptureCommentSnapshotLocked(scope)
		}
	}
	for _, definition := range relation.ColumnMeta.Generations {
		if definition.CatalogSnapshot {
			return e.CaptureCommentSnapshotLocked(scope)
		}
	}
	for _, check := range relation.Constraints.Check {
		if check.NotEnforced {
			continue
		}
		if check.CommentSnapshot {
			return e.CaptureCommentSnapshotLocked(scope)
		}
	}
	return nil
}

func (e *Engine) CaptureCheckVisibilitySnapshotLocked(scope *StatementScope, relation *catalog.Relation) error {
	for _, check := range relation.Constraints.Check {
		if check.NotEnforced {
			continue
		}
		if check.VisibilitySnapshot {
			return e.captureVisibilitySnapshotLocked(scope)
		}
	}
	return nil
}

func (e *Engine) CaptureQuerySourcesForInvokerRelock(
	scope *StatementScope,
	leaves []exec.Leaf,
	singleton bool,
	invoker authorization.PrincipalRef,
	inherited plan.RowMark,
	locks *exec.LockContext,
) (result *exec.Source, err error) {
	scope.rls.depth++
	prepared, err := e.prepareQuerySourcesRelock(scope, leaves, singleton, invoker, inherited, querySourceTopology{})
	err = e.endRowSecurityAdmissionRelock(scope, err)
	if err != nil {
		return nil, err
	}
	if err = e.materializePolicySourcesLocked(scope); err != nil {
		return nil, err
	}
	result, err = e.capturePreparedQuerySourcesRelock(scope, prepared, locks)
	if err == nil {
		err = e.fenceRowSecurityProgramsRelock(scope)
	}
	if err != nil && result != nil {
		e.closeQuerySourceSetRelock(scope.Op.Context(), result, nil)
		result = nil
	}
	return result, err
}

// Metadata, stored roots and occurrence programs are already admitted. This
// phase only pins the one complete visibility union and builds physical sources.
func (e *Engine) capturePreparedQuerySourcesRelock(scope *StatementScope, prepared *querySourcePreparation, locks *exec.LockContext) (*exec.Source, error) {
	if prepared.consumed {
		return nil, ids.ErrCatalogReplaced
	}
	prepared.consumed = true
	leaves, singleton, inherited := prepared.leaves, prepared.singleton, prepared.inherited
	if locks == nil {
		locks = scope.QueryLockContext
	}
	if err := e.captureStatementSnapshotLocked(scope); err != nil {
		return nil, err
	}
	if scope.TxRef != (ids.TxRef{}) {
		if err := e.enrollQuerySnapshotLocked(scope); err != nil {
			return nil, err
		}
	}
	if scope.Inquiry.visibilityDemand {
		if err := e.captureVisibilitySnapshotLocked(scope); err != nil {
			return nil, err
		}
	}
	if len(leaves) == 0 {
		source := &exec.Source{Locks: locks}
		if singleton {
			source.Kind = exec.SourceSingleton
		}
		borrowQueryAuthority(source, scope)
		return source, nil
	}
	var catalogView *visibility.View
	var err error
	needsView := len(scope.rlsDataRefs) != 0
	if !needsView {
		for _, leaf := range leaves {
			if leaf.Relation.RelationKind == catalog.PartitionedRelation ||
				leaf.Relation.RelationKind == catalog.ForeignRelation && !leaf.Only && catalog.InheritanceHasChildren(scope.Inquiry.CommentCatalog, leaf.Ref.Address) {
				needsView = true
				break
			}
		}
	}
	if needsView {
		catalogView, err = scope.AcquireDataViewsLocked(e, prepared.refs)
		if err != nil {
			return nil, err
		}
	}
	var first *exec.Source
	var sources []*exec.Source
	if len(leaves) > 1 {
		sources = make([]*exec.Source, len(leaves))
	}
	for i, leaf := range leaves {
		if leaf.AnalysisOnly {
			source := &exec.Source{Ref: leaf.Ref, Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Width: len(leaf.Relation.Columns)}}
			borrowQueryAuthority(source, scope)
			if first == nil {
				first = source
			}
			if sources != nil {
				sources[i] = source
			}
			continue
		}
		mark := exec.EffectiveQueryRowMark(leaf.Relation, plan.MergeQueryRowMark(inherited, leaf.Mark))
		var source *exec.Source
		program := prepared.occurrences[i].program
		// The role that checks the relation, behind a view the owner or the
		// invoker of the view, also gives the user mapping.
		mapped := leaf.Principal
		if mapped == (authorization.PrincipalRef{}) {
			mapped = prepared.invoker
		}
		captureForeign := func(child exec.Leaf) (*exec.Source, error) {
			captured, captureErr := e.captureForeignSourceLocked(scope, child.Ref, child.Relation, mapped, nil, mark)
			if captured != nil {
				borrowQueryAuthority(captured, scope)
			}
			return captured, captureErr
		}
		denied := program.Denied()
		if denied {
			source, err = view.CaptureDeniedQuerySource(catalogView, leaf.Ref)
		} else {
			switch leaf.Relation.RelationKind {
			case catalog.SequenceRelation:
				e.markTemporaryAccessLocked(scope, leaf.Ref, temporaryOwnAccess)
				source, err = e.captureSequenceSourceLocked(scope, leaf.Ref, leaf.Relation)
			case catalog.MaterializedViewRelation:
				if !leaf.Relation.Populated {
					err = view.MaterializedViewReadError(leaf.Relation)
				} else {
					source, err = exec.CapturePrefix(catalogView, leaf.Ref)
				}
			case catalog.PartitionedRelation:
				if leaf.Only {
					// Empty virtual prefixes retain the same visibility authority
					// as ordinary hierarchy sources, without opening descendants.
					pin := catalogView.Retain()
					if pin == nil {
						err = fmt.Errorf("stuntgres: visibility view is released")
					} else {
						source = &exec.Source{Kind: exec.SourceInheritance, Ref: leaf.Ref, View: pin, Inheritance: exec.InheritanceRows{
							Segments: []exec.InheritanceQuerySegment{},
						}}
					}
				} else {
					read := prepared.topology
					if read.State() == nil {
						read = partition.CaptureCatalog(scope.Inquiry.CommentCatalog, scope.PartitionRelations, scope.PendingDetachSnapshot())
					}
					source, err = partition.CaptureQueryPrefix(
						read,
						catalogView,
						leaf.Ref,
						leaf.Relation,
						captureForeign,
					)
				}
			case catalog.ForeignRelation:
				if leaf.Only || !catalog.InheritanceHasChildren(scope.Inquiry.CommentCatalog, leaf.Ref.Address) {
					uses := leaf.Uses
					if uses == nil {
						uses = []int{}
					}
					source, err = e.captureForeignSourceLocked(scope, leaf.Ref, leaf.Relation, mapped, uses, mark)
				} else {
					source, err = table.CaptureInheritanceQueryPrefix(
						scope.inheritanceRead(scope.Inquiry.CommentCatalog),
						catalogView,
						leaf,
						scope.Op.Session.SessionToken,
						captureForeign,
					)
				}
			case catalog.TableRelation:
				read := prepared.topology
				if read.State() == nil {
					read = scope.inheritanceRead(scope.Inquiry.CommentCatalog)
				}
				source, err = table.CaptureInheritanceQueryPrefix(
					read,
					catalogView,
					leaf,
					scope.Op.Session.SessionToken,
					captureForeign,
				)
				if err == nil && program == nil {
					err = e.captureTableQueryIndexesLocked(scope, leaf, source, mark, catalogView, locks, len(leaves) == 1)
					if err != nil {
						source.Close()
						source = nil
					}
				}
			case catalog.ViewRelation:
				admitted := prepared.occurrences[i].view
				if admitted == nil {
					err = ids.ErrCatalogReplaced
					break
				}
				var inputs *exec.Source
				inputs, err = e.captureStoredSourceRelock(scope, admitted, locks)
				if err == nil {
					source = &exec.Source{
						Ref:       leaf.Ref,
						Authority: scope.authority,
						Locks:     locks,
						Nested: exec.NestedQuery{
							Root:      admitted.root,
							Inputs:    inputs,
							Inherited: mark,
						},
						Barrier: admitted.definition.Barrier(),
						Kind:    exec.SourceMaterialized,
						Flat: exec.FlatRows{
							Width: len(admitted.root.Schema()),
						},
					}
					if locks != nil {
						occurrences := exec.QueryTreeOccurrences(admitted.root, inputs, nil)
						source.Lineage = &exec.QueryLockLineage{
							Root:   admitted.root,
							Inputs: inputs,
							Stage: &exec.Source{Kind: exec.SourceMaterialized, Identity: exec.SourceIdentity{
								Occurrences: occurrences,
							}},
						}
					}
				}
			default:
				// Recursive view opening consumes the lock, including failures.
				// A nonnil empty slice means this occurrence consumes presence
				// only, unlike nil's full-projection callers.
				uses := leaf.DemandedColumns()
				capture := true
				if leaf.Relation.RelationKind == catalog.CatalogRelation {
					var rejects bool
					rejects, err = scope.catalogKeep.RejectsInput(scope.Op.Context(), scope.Input, scope.Output, leaves, i, mark, locks)
					if err != nil {
						break
					}
					capture = !rejects
				}
				var functionStats *catalogrt.FunctionStatsDemand
				if leaf.Relation.Address().ObjectID == pgcatalog.StatUserFunctionsOID {
					functionStats = &prepared.occurrences[i].functionStats
					capture = functionStats.ReadInput
				}
				var keep pgcatalog.Keep
				var keepFromRoot bool
				if capture && leaf.Relation.RelationKind == catalog.CatalogRelation && leaf.Relation.Address().ObjectID == pgcatalog.ClassOID && scope.catalogKeep != nil {
					keep, keepFromRoot, err = e.pgClassRootKeepRelock(scope, leaves, i, mark, locks)
					if err != nil {
						break
					}
				}
				if !keepFromRoot {
					keep = scope.catalogKeep.Keep(scope.Op.Context(), scope.Input, scope.Output, leaves, i, mark, locks)
				}
				source, err = e.openRelationSourceAndUnlock(scope, openRelationSourceAndUnlockInput{
					Ref:                     leaf.Ref,
					Mark:                    mark,
					Locks:                   locks,
					OutputUses:              uses,
					Keep:                    keep,
					Capture:                 capture,
					SuppressScalarStatsRead: scope.catalogKeep.ScalarStatsReadSuppressed(leaves, i, mark),
					FunctionStats:           functionStats,
				})
				e.Mu.Lock()
			}
		}
		if err != nil {
			e.closeQuerySourceSetRelock(scope.Op.Context(), first, sources)
			return nil, err
		}
		if !denied && (leaf.Relation.RelationKind == catalog.TableRelation || leaf.Relation.RelationKind == catalog.PartitionedRelation) {
			e.initializeTemporarySourceLocked(scope, source)
		}
		if program == nil && !denied && (leaf.Relation.RelationKind == catalog.TableRelation || leaf.Relation.RelationKind == catalog.PartitionedRelation) {
			partition.CapturePruner(
				partition.CaptureCatalog(scope.inheritanceRead(scope.Inquiry.CommentCatalog), scope.PartitionRelations, scope.PendingDetachSnapshot()),
				leaf.Relation,
				source,
				scope.Op.ConstraintExclusion,
			)
		}
		if !denied {
			e.captureReadSourcesLocked(scope, source)
		}
		source.RowSecurity.Program = program
		plannerStore := e.Storage.Relations[leaf.Ref.Address]
		if plannerStore == nil {
			plannerStore = e.PrivateStorageLocked(scope.PendingCatalog(), leaf.Ref.Address)
		}
		source.Planner.Rows = explain.PlannerSourceRows(plannerStore)
		source.Planner.Columns = len(leaf.Relation.Columns)
		borrowQueryAuthority(source, scope)
		source.Identity.Occurrence = i
		source.Locks = locks
		if locks != nil && source.Lineage == nil {
			exec.CaptureQueryLockLeaves(locks, leaf, source, mark)
		}
		if i == 0 {
			first = source
		}
		if sources != nil {
			sources[i] = source
		}
	}
	if first == nil {
		return nil, fmt.Errorf("stuntgres: missing query source manifest")
	}
	first.Sources = sources
	return first, nil
}

// Source teardown can enter foreign provider code. Detach the captured set
// while locked, then release all provider resources outside Engine.mu.
func (e *Engine) closeQuerySourceSetRelock(ctx context.Context, first *exec.Source, sources []*exec.Source) {
	e.Mu.Unlock()
	if first != nil {
		_ = exec.FinishForeignSources(ctx, first)
		first.Close()
	}
	for _, source := range sources {
		if source != nil && source != first {
			_ = exec.FinishForeignSources(ctx, source)
			source.Close()
		}
	}
	e.Mu.Lock()
}

// deparseCapture is the deparse capture of a statement: the catalog and role
// capture, authorization view and search paths that deparse and visibility
// functions read. A cursor keeps the capture of its DECLARE and installs it on
// each FETCH. Data only: it declares no methods.
type deparseCapture struct {
	CommentCatalog         catalog.Read
	commentRoles           authorization.Read
	deparseAuth            AuthorizationView
	databaseName           string // Captured with CommentCatalog, including a legitimate empty name.
	DeparsePath            []ids.ObjectAddress
	collationPath          []ids.ObjectAddress
	visibilityCatalog      catalog.Read
	visibilityRelationPath []ids.ObjectAddress
	visibilityOtherPath    []ids.ObjectAddress
}

// inquirySnapshot is the statement's catalog-inquiry snapshot: comment, deparse,
// visibility, namespace and shared-dependency roots captured at one frontier.
// It is a value group; only multi-database root inventories need separate backing.
type inquirySnapshot struct {
	deparseCapture
	// Retained with the catalog/role pair, never refreshed by source opening.
	// The common single-database case needs no separate slice allocation.
	sharedDependencySingle    [1]catalogrt.SharedDependencyDatabase
	sharedDependencyDatabases []catalogrt.SharedDependencyDatabase
	visibilityDemand          bool
	CurrentSchemaResult       sqltype.Value
	searchPathResults         [2]sqltype.Value
}

// queryIndexCaptureLocked captures operation metadata from the same published
// engine state and mutex window as the statement's visibility prefix.
func (e *Engine) queryIndexCaptureLocked(scope *StatementScope) index.HashCapture {
	return index.HashCapture{
		Eligible:  scope.implicit && scope.StatementCatalog() == nil,
		Live:      e.Catalog.State,
		Relations: e.Storage.Relations,
		Roots:     e.Storage.IndexRoots,
		Commit:    e.Visibility.CommitSeq(),
		Factory:   scope,
	}
}

// captureQueryIndexesLocked captures roots from one published engine state
// under the same mutex window as visibility-prefix capture.
func (e *Engine) captureQueryIndexesLocked(in index.HashCapture, scope *StatementScope, leaf exec.Leaf, source *exec.Source, mark plan.RowMark, single bool) error {
	if err := index.CaptureHashIndexesLocked(in, leaf, source, mark); err != nil {
		return err
	}
	if err := index.CaptureLogicalIndexesLocked(in, leaf, source, mark); err != nil {
		return err
	}
	if err := index.CaptureLtreeArrayGiSTIndexesLocked(in, leaf, source, mark); err != nil {
		return err
	}
	if !scope.PlannerMethods.NoIndexScan && scope.PendingCatalog() == nil && !scope.QueryLockContext.RowMarked() &&
		source.View != nil && source.View.Catalog().CatalogOwner() == &e.Catalog.Owner {
		if err := index.CaptureBtreeXIDIndexesLocked(in, leaf, source, mark, scope.PlannerMethods.NoSeqScan); err != nil {
			return err
		}
	}
	if single && scope.PlannerMethods.NoSeqScan && !scope.PlannerMethods.NoIndexScan {
		return index.CaptureBtreeGiSTIndexesLocked(in, leaf, source, mark)
	}
	return nil
}

func (e *Engine) captureTableQueryIndexesLocked(scope *StatementScope, leaf exec.Leaf, source *exec.Source, mark plan.RowMark, catalogView *visibility.View, locks *exec.LockContext, single bool) error {
	in := e.queryIndexCaptureLocked(scope)
	if source.View == nil || source.Inheritance.Segments != nil {
		in.Roots = nil // No capture applies.
	} else {
		in.Roots = index.TableIndexRoots(source.View.Catalog(), in.Roots, leaf.Ref.Address)
	}
	if err := e.captureQueryIndexesLocked(in, scope, leaf, source, mark, single); err != nil {
		return err
	}
	if !scope.PlannerMethods.NoIndexScan && source.Ref == leaf.Ref && source.Inheritance.Segments == nil {
		source.Heap.BtreeLookup = index.CaptureBtreeLookupLocked(in, leaf, source.View, e.Storage.RelationMetadata[leaf.Ref.Address])
	}
	if source.Inheritance.Segments == nil {
		source.Heap.PartialMask = e.capturePartialMaskLocked(scope, leaf, catalogView, mark)
	}
	if single && source.Heap.PartialMask == nil && !locks.RowMarked() && scope.PendingCatalog() == nil && scope.catalogKeep != nil {
		query := exec.TrigramQueryFor(scope.catalogKeep.Root, scope.PlannerMethods)
		if query.Source != nil && query.Source.Ref == leaf.Ref {
			index.CaptureTrigramIndexesLocked(in, leaf, source, mark)
		}
	}
	return nil
}

// targetLookup is what a B-tree lookup of the target of UPDATE or DELETE needs.
// It holds only immutable values, so it has nothing to release.
type targetLookup struct {
	capture exec.BtreeLookupCapture
	planner exec.SourcePlanner
}

// captureTargetLookupLocked captures the indexes for the target scan of an
// UPDATE without FROM or a DELETE without USING. The caller holds Engine.Mu
// since it captured dataView.
func (e *Engine) captureTargetLookupLocked(scope *StatementScope, b *analyze.Binding, dataView *visibility.View) targetLookup {
	predicate, joined := b.Predicate, b.Delete.Using != nil
	if b.Update != nil {
		predicate, joined = b.Update.Predicate, b.Update.From != nil
	}
	if predicate == nil || joined || b.CurrentOf != "" || scope.PlannerMethods.NoIndexScan ||
		len(scope.InheritedTargets) != 0 || scope.Command.RLS.TargetDenied || scope.Command.RLS.Old != nil {
		return targetLookup{}
	}
	in := e.queryIndexCaptureLocked(scope)
	in.Roots = index.TableIndexRoots(dataView.Catalog(), in.Roots, b.Ref.Address)
	leaf := exec.Leaf{Ref: b.Ref, Relation: b.Relation, Storage: b.Storage}
	return targetLookup{
		capture: index.CaptureBtreeLookupLocked(in, leaf, dataView, e.Storage.RelationMetadata[b.Ref.Address]),
		planner: exec.SourcePlanner{
			Costs: scope.Op.PlannerCosts, ScanFraction: 1,
			Rows: explain.PlannerSourceRows(e.Storage.Relations[b.Ref.Address]),
		},
	}
}

// install gives source, which holds the rows of the captured view, the lookup.
func (l targetLookup) install(source *exec.Source) {
	if len(l.capture.Indexes) != 0 {
		source.Heap.BtreeLookup, source.Planner = l.capture, l.planner
	}
}

func borrowQueryAuthority(s *exec.Source, scope *StatementScope) {
	s.Planner.Costs = scope.Op.PlannerCosts
	s.Planner.ScanFraction = 1
	s.Authority = scope.authority
	if binding := scope.sqlRoutineDemandOrZero().binding; binding != nil && s.Manifest.Recipe == nil {
		// Borrow the same original frozen action manifest for runtime demand.
		// Nested stored views install their own consumer/manifest separately.
		s.Manifest.Checks = binding.Dependencies
	}
	s.Host = nil
	if s.Authority == nil {
		s.Host = HostOf(scope)
	}
}

func (e *Engine) captureSequenceSourceLocked(scope *StatementScope, ref ids.ObjectRef, relation *catalog.Relation) (*exec.Source, error) {
	g := e.SequenceGeneratorLocked(scope, ref.Address)
	if g == nil {
		return nil, fmt.Errorf("stuntgres: sequence state missing")
	}
	i := relation.Columns[0].Usage.Type
	last, _ := sqltype.Integer(i, g.Last)
	log, _ := sqltype.Integer(i, 0)
	scope.recordSequencePageAccess(ref)
	return &exec.Source{
		Kind:      exec.SourceAnonymous,
		Ref:       ref,
		Anonymous: [][]sqltype.Value{{last, log, sqltype.Boolean(relation.Columns[2].Usage.Type, g.Called)}},
		Sequence:  true,
	}, nil
}

// sharedDependencyRootsLocked captures every registered database's current
// catalog root (using current for e) sorted ascending by database OID.
// Caller holds Engine.Mu.
func (e *Engine) sharedDependencyRootsLocked(ctx context.Context, current catalog.Read) ([]catalogrt.SharedDependencyDatabase, error) {
	roots := make([]catalogrt.SharedDependencyDatabase, 0, len(e.Cluster.Targets))
	for _, target := range e.Cluster.Targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		view := target.Catalog.Current()
		if target == e {
			view = current
		}
		roots = append(roots, catalogrt.SharedDependencyDatabase{
			Database: target.Catalog.DatabaseAddress().ObjectID,
			Catalog:  view,
			Current:  target == e,
		})
	}
	if len(roots) > 1 {
		slices.SortFunc(roots, func(a, b catalogrt.SharedDependencyDatabase) int {
			return cmp.Compare(a.Database, b.Database)
		})
	}
	return roots, nil
}

// captureSharedDependencyRootsLocked shares the inquiry's acquisition frontier.
// The caller holds the common cluster mutex; no source may recapture peers later.
func (e *Engine) captureSharedDependencyRootsLocked(ctx context.Context, inquiry *inquirySnapshot) error {
	if len(e.Cluster.Targets) == 1 {
		for _, target := range e.Cluster.Targets {
			if err := ctx.Err(); err != nil {
				return err
			}
			view := target.Catalog.Current()
			if target == e {
				view = inquiry.CommentCatalog
			}
			inquiry.sharedDependencySingle[0] = catalogrt.SharedDependencyDatabase{
				Database: target.Catalog.DatabaseAddress().ObjectID,
				Catalog:  view,
				Current:  target == e,
			}
		}
		return nil
	}
	roots, err := e.sharedDependencyRootsLocked(ctx, inquiry.CommentCatalog)
	if err != nil {
		return err
	}
	inquiry.sharedDependencyDatabases = roots
	return nil
}
