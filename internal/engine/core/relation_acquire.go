package core

import (
	"errors"
	"fmt"
	"strconv"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/explain"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func ordinaryLockPolicy(op *session.Operation) lock.Policy {
	return lock.Policy{
		TimeoutSlot:       &op.LockWait,
		Timeout:           op.LockTimeout,
		DeadlockDelay:     op.DeadlockDelay,
		StatementDeadline: op.StatementDeadline,
		Source:            op.SourceContext,
	}
}

// Resolve original authority before waiting; never resolve a replacement by name.
func (s *StatementScope) AcquireRelation(stmt parser.Statement, execute bool) (err error) {
	if _, ordinaryView := stmt.(*parser.CreateView); ordinaryView {
		restoreRelations := s.installNamedRelations(nil)
		defer restoreRelations()
	}
	if explanation, ok := stmt.(*parser.Explain); ok {
		// Describe and effective ANALYZE FALSE retain metadata-only authority.
		// Invalid options also cannot acquire execution rights; their diagnostics
		// remain after child semantic analysis at the normal Execute boundary.
		childExecute := false
		if execute {
			options, optionErr := explain.ValidateOptions(explanation, s.Op.EffectiveSettings().OverexplainLoaded())
			s.explainAdmission = &explainAdmission{options: options, err: optionErr}
			childExecute = optionErr == nil && options.Analyze
		}
		return s.AcquireRelation(explanation.Statement, childExecute)
	}
	// A stored definition is bound on a copy (analyze.Describe). Admission is
	// keyed by syntax, so the copy is what gets admitted.
	if analyze.StoresDefinition(stmt) {
		copied := analyze.DefinitionCopy{Written: stmt, Bound: parser.CopyStatement(stmt)}
		s.QueryLockAdmission.Definition, stmt = copied, copied.Bound
	}
	if detach, ok := stmt.(*parser.AlterTableDetachPartition); execute && ok && detach.Mode == parser.DetachConcurrent {
		if err := s.concurrentUtilityEligibility("ALTER TABLE ... DETACH CONCURRENTLY", "transaction block"); err != nil {
			return err
		}
	}
	// Every root, including nested PL and SQL-demand roots, captures its name
	// environment before admission can wait. Lexical activations own this state.
	if err := s.selectPreparedAnalysis(stmt); err != nil {
		return err
	}
	if execute {
		if err := s.parallelExecutionEligibility(stmt); err != nil {
			return err
		}
	}
	// Nested routine commands enter here without the public Describe/Execute
	// wrappers. A fresh transaction must acquire its stable snapshot before
	// analysis/source capture, including after a PL transaction boundary.
	// The existing phase classifier keeps utilities such as SET TRANSACTION
	// snapshot-free and leaves read-committed selection at data admission.
	if s.snap.current == nil {
		if err := s.snapshotAnalysisPhase(stmt); err != nil {
			return err
		}
	}
	foreignDeclaration := false
	if foreign, ok := stmt.(*parser.ForeignDDL); ok {
		foreignDeclaration = foreign.Kind == "table"
		if foreign.Kind == "table" && foreign.Action == "alter" {
			stmt = fdw.AlterAdmission(foreign)
		} else if foreign.Kind == "table" && foreign.Action == "create" {
			stmt = foreign.Table
		} else {
			return nil
		}
	}
	if view, ok := stmt.(*parser.CreateView); ok && parser.HasModifyingCTE(view.Query) {
		if !execute {
			return nil
		}
		if err := s.acquireCTEMutations(stmt, execute); err != nil {
			return err
		}
		return s.prepareViewCreation(view)
	}
	if parser.HasModifyingCTE(dml.StatementCTERoot(stmt)) {
		return s.acquireCTEMutations(stmt, execute)
	}
	if merge, ok := stmt.(*parser.Merge); ok {
		if err := analyze.ValidateMergeReachability(merge); err != nil {
			return err
		}
	}
	switch stmt.(type) {
	case *parser.Cluster:
		// The executor owns MAINTAIN-before-wait and per-target admission.
		return nil
	case *parser.Truncate:
		if !execute {
			return nil
		}
		return s.acquireTruncate(stmt.(*parser.Truncate))
	case *parser.RefreshMaterializedView:
		if !execute {
			return nil
		}
		return s.acquireMaterializedRefresh(stmt.(*parser.RefreshMaterializedView))
	case *parser.DropIndex, *parser.AlterIndex, *parser.Reindex:
		if !execute {
			return nil
		}
		return s.acquireIndexMaintenance(stmt)
	}
	if lock, ok := stmt.(*parser.LockTable); ok {
		if !execute {
			return nil
		}
		return s.acquireExplicitLocks(lock)
	}
	defer func() {
		if err == nil {
			_, err = s.AcquireViewSources(false)
		}
		if err == nil && s.admissionWaited {
			e := s.Engine()
			e.Mu.Lock()
			auth, authErr := s.statementAuthorizationLocked(stmt)
			err = authErr
			if err == nil {
				err = s.ValidateAdmissionNamesLocked(auth)
			}
			e.Mu.Unlock()
		}
	}()
	if creation, ok := stmt.(*parser.CreateTable); ok && execute {
		if creation.PartitionOf != nil {
			// Select the active utility pair before relation waits, outside
			// Engine.mu so SSI can wait safely, and only after the existing
			// execution restrictions. DEFAULT integrity validation separately
			// uses its grant-time frontier.
			if err := s.readOnlyUtilityEligibility(creation); err != nil {
				return err
			}
			if err := s.executionEligibility(creation); err != nil {
				return err
			}
			// Bounds are still unbound at this required prewait utility cut.
			// Preserve canonical later binding/error timing, as for direct CTAS.
			s.snap.exportRootDemand = true
			if err := s.snapshotDataPhaseForUtility(creation); err != nil {
				return err
			}
		}
		if !foreignDeclaration {
			if err := s.acquireForeignKeyCreation(creation); err != nil {
				return err
			}
		}
	}
	if alteration, ok := stmt.(*parser.AlterTable); ok && execute && !foreignDeclaration {
		if err := s.acquireAlterForeignKeys(alteration); err != nil {
			return err
		}
	}
	if view, ok := stmt.(*parser.CreateView); ok {
		if !execute {
			return nil
		}
		if err := s.AcquireQueryRelations(view.Query, stmt, execute); err != nil {
			return err
		}
		if err := s.prepareViewCreation(view); err != nil {
			return err
		}
		if view.Replace {
			return s.acquireRelationTarget(view, stmt, execute, false)
		}
		return nil
	}
	if creation, ok := stmt.(*parser.CreateQueryTable); ok {
		return s.AcquireQueryRelations(creation.Query, stmt, execute)
	}
	if declaration, ok := stmt.(*parser.DeclareCursor); ok {
		return s.AcquireQueryRelations(declaration.Query, declaration.Query, execute)
	}
	if sel, ok := stmt.(*parser.Select); ok {
		return s.AcquireQueryRelations(sel, stmt, execute)
	}
	if copy, ok := stmt.(*parser.Copy); ok && copy.Query != nil {
		return s.AcquireQueryRelations(copy.Query, copy.Query, execute)
	}
	if insert, ok := stmt.(*parser.Insert); ok {
		if err := s.acquireRelationTarget(stmt, stmt, execute, false); err != nil {
			return err
		}
		// PostgreSQL validates explicit target identifiers before opening the
		// source, so a blocked/missing source cannot mask a bad target list.
		if err := analyze.BindInsertTargets(s.LockedDescriptor.(*catalog.Relation), insert.Targets, nil); err != nil {
			return err
		}
		return s.AcquireQueryRelations(stmt, stmt, execute)
	}
	if _, ok := stmt.(*parser.CreateRule); ok {
		if !execute {
			return nil
		}
		// Only the event precedes qualification analysis. viewcmds.ExecuteRule
		// admits each action after the preceding canonical binding completes.
		return s.acquireRelationTarget(stmt, stmt, true, false)
	}
	switch stmt.(type) {
	case *parser.CreatePolicy, *parser.AlterPolicy:
		if !execute {
			return nil
		}
		if err := s.acquireRelationTarget(stmt, stmt, execute, false); err != nil {
			return err
		}
		return s.AcquireQueryRelations(stmt, stmt, execute)
	case *parser.Update, *parser.Delete, *parser.Merge:
		if err := s.acquireRelationTarget(stmt, stmt, execute, false); err != nil {
			return err
		}
		if err := s.acquireInheritedMutationTargets(stmt); err != nil {
			return err
		}
		return s.AcquireQueryRelations(stmt, stmt, execute)
	}
	return s.acquireRelationTarget(stmt, stmt, execute, false)
}

// relationTargetEntries decide the relation a statement targets; each
// statement kind belongs to one package's entry.
var relationTargetEntries = []table.TargetEntry{view.TargetAdmission, table.TargetAdmission, dml.TargetAdmission, fdw.TargetAdmission}

// AcquireRelationTarget admits the relation stmt targets for family code.
// The body stays acquireRelationTarget: read-only reference fixtures wait on
// that frame.
func (s *StatementScope) AcquireRelationTarget(stmt, authorityStmt parser.Statement, execute, source bool) error {
	return s.acquireRelationTarget(stmt, authorityStmt, execute, source)
}

func (s *StatementScope) acquireRelationTarget(stmt, authorityStmt parser.Statement, execute, source bool) error {
	target, ok, err := table.AdmitTarget(relationTargetEntries, stmt, execute)
	if err != nil || !ok {
		return err
	}
	name, mode, ownerOnly, rename := target.Name, target.Mode, target.OwnerOnly, target.Rename
	if !source && parser.ModifyingStatement(stmt) && len(name.Parts) == 1 {
		if _, named := s.Engine().AnalysisHost(s.Op).LookupNamedRelation(name.Parts[0].Text); named {
			return sqlstate.New("0A000", fmt.Sprintf(`relation "%s" cannot be the target of a modifying statement`, name.Parts[0].Text))
		}
	}
	policy := ordinaryLockPolicy(s.Op)
	e := s.Engine()
	e.Mu.Lock()
	if s.TxRef.Epoch() != e.Catalog.State.Epoch() {
		e.Mu.Unlock()
		return ids.ErrCatalogReplaced
	}
	admitted, err := s.admitRelationTargetLocked(stmt, authorityStmt, target, source)
	e.Mu.Unlock()
	ref := admitted.ref
	// Catalog provider validation may call Reset; ALTER must not retain a
	// replacement read admission across validation or publication.
	if ownerOnly && s.ReplacementRead {
		e.ReplacementMu.RUnlock()
		s.ReplacementRead = false
	}
	if err != nil {
		return err
	}
	if rename && ref.Domain() == nil {
		return nil
	}
	if admitted.typedSourceRef.Domain() != nil {
		if err := s.AcquireSequence(admitted.typedSourceRef, lock.AccessShare, false); err != nil {
			return err
		}
	}
	if _, reading := stmt.(*parser.Select); !reading {
		if err = s.acquirePartitionAncestors(ref); err != nil {
			return err
		}
	}
	request, err := e.Locks.StartAcquire(s.executionContext(), s.LockTicket, lock.Resource{ObjectRef: ref}, mode, policy)
	if errors.Is(err, lock.ErrUnavailable) {
		relationName := name.Parts[0].Text
		if len(name.Parts) == 2 {
			relationName += "." + name.Parts[1].Text
		}
		return sqlstate.New("55P03", fmt.Sprintf("could not obtain lock on relation \"%s\"", relationName))
	}
	if request != nil {
		s.admissionWaited = true
		if s.ReplacementRead {
			e.ReplacementMu.RUnlock()
			s.ReplacementRead = false
		}
		err = request.Wait()
	}
	if err != nil {
		return s.relationLockWaitError(err, stmt, authorityStmt, mode, execute, name)
	}
	if err = s.acquireTargetDescendants(stmt, ref); err != nil {
		return err
	}
	s.Owner.Mu.Lock()
	implicit := s.Owner.State == session.TxImplicit
	txref := s.Owner.Ref
	s.Owner.Mu.Unlock()
	if implicit && !ownerOnly && !s.ReplacementRead {
		e.ReplacementMu.RLock()
		s.ReplacementRead = true
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	descriptor, err := s.installRelationTargetLocked(stmt, authorityStmt, target, admitted, txref, source)
	if err != nil {
		return err
	}
	return s.recheckRelationTargetAuthorityLocked(stmt, authorityStmt, target, ref, descriptor)
}

// relationTargetAdmission is what the admission window decides about a
// relation target before its lock is requested.
type relationTargetAdmission struct {
	ref                        ids.ObjectRef
	definitionStamp            ids.DefinitionRevision
	materializedAlterAuthority *catalog.Relation
	typedSourceRef             ids.ObjectRef
}

// admitRelationTargetLocked authorizes the statement, resolves its target
// relation by name and checks the target's authority, recording what the
// install after the lock wait revalidates.
func (s *StatementScope) admitRelationTargetLocked(
	stmt, authorityStmt parser.Statement,
	target table.Target,
	source bool,
) (relationTargetAdmission, error) {
	e := s.Engine()
	var admitted relationTargetAdmission
	auth, parentAuth, err := s.authorizeRelationTargetLocked(stmt, authorityStmt)
	retained := false
	if err == nil {
		admitted.ref, auth, retained, err = s.resolveRelationTargetLocked(stmt, target, auth, parentAuth, source)
	}
	if target.Rename && target.IfExists && table.RenameMissing(err) {
		err = nil
	}
	if err == nil {
		err = s.checkRelationTargetAuthorityLocked(stmt, target, admitted.ref, auth, parentAuth)
	}
	if err == nil && admitted.ref.Domain() != nil {
		admitted.definitionStamp, admitted.materializedAlterAuthority, err = s.captureRelationTargetDefinitionLocked(
			stmt, target.Name, admitted.ref, retained, auth, source)
	}
	if attachment, ok := stmt.(*parser.AlterTableOf); ok && attachment.Type != nil && err == nil {
		var source *catalog.Relation
		_, source, err = table.ResolveTypedSource(DDLHost{E: e, Op: s.Op}, auth, *attachment.Type)
		if err == nil {
			admitted.typedSourceRef = e.Catalog.Domain.Ref(auth.Catalog.Epoch(), source.Address())
		}
	}
	if raw, ok := stmt.(*parser.AlterTable); ok && err == nil {
		err = s.captureInheritanceRelationshipsLocked(auth, raw, admitted.ref)
	}
	return admitted, err
}

// authorizeRelationTargetLocked returns the statement's authorization and the
// authorization a partition parent is checked with.
func (s *StatementScope) authorizeRelationTargetLocked(stmt, authorityStmt parser.Statement) (AuthorizationView, AuthorizationView, error) {
	e := s.Engine()
	auth, err := s.statementAuthorizationLocked(authorityStmt)
	parentAuth := auth
	if err == nil {
		err = view.PolicyPreflight(s.Op, auth.View, stmt, true)
	}
	if _, attaching := stmt.(*parser.AlterTableAttachPartition); attaching && err == nil {
		parentAuth, err = e.PartitionAttachAuthorization(s.Op, auth)
	}
	if creation, ok := stmt.(*parser.CreateTable); ok && err == nil {
		parentAuth, err = e.PartitionParentAuthorization(s.Op, auth, creation)
		if err == nil {
			err = s.checkPartitionCreationNamespaceLocked(auth, creation)
		}
	}
	return auth, parentAuth, err
}

// resolveRelationTargetLocked resolves the target relation: a retained
// reference, the relation CREATE OR REPLACE VIEW replaces, or a name lookup.
// It returns the authorization recaptured for a view creation's private catalog.
func (s *StatementScope) resolveRelationTargetLocked(
	stmt parser.Statement,
	target table.Target,
	auth, parentAuth AuthorizationView,
	source bool,
) (ids.ObjectRef, AuthorizationView, bool, error) {
	e := s.Engine()
	name, mode, rename, viewReplacement := target.Name, target.Mode, target.Rename, target.ViewReplacement
	var ref ids.ObjectRef
	var err error
	retained := false
	if selection, ok := stmt.(*parser.Select); source && ok {
		if table, ok := selection.From.(*parser.TableReference); ok {
			ref = s.QueryLockAdmission.TableQueries[table].Ref
		}
	} else if s.prepared.reuse != nil {
		switch stmt.(type) {
		case *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge:
			if s.prepared.reuse.Targets != nil {
				ref = s.prepared.reuse.Targets[stmt]
			} else {
				ref = s.prepared.reuse.Target
			}
		}
	}
	if ref.Domain() != nil {
		retained = true
		ref, err = e.admittedReference(auth, name, ref)
	} else if viewReplacement {
		// CREATE targets only its creation namespace, not a same-named
		// relation later in the lookup path. Qualified creation needs
		// CREATE, not USAGE; body lookup retains its independent authority.
		ns := s.ViewCreationOrZero().Namespace
		if s.ViewCreationOrZero().Changes != nil {
			auth.Catalog = e.PrivateCatalogLocked(s.ViewCreationOrZero().Changes)
			auth.Recapture(auth.Catalog)
		}
		err = auth.CheckCreate(ns)
		if err == nil {
			s.viewCreation().Namespace = ns
			address := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns.Address, Name: name.Parts[len(name.Parts)-1].Text})
			if address != (ids.ObjectAddress{}) {
				ref = e.Catalog.Domain.Ref(auth.Catalog.Epoch(), address)
			}
		}
	} else if !rename && (mode == lock.AccessShare || mode == lock.RowShare || mode == lock.RowExclusive) {
		if _, copyTarget := stmt.(*parser.Copy); copyTarget {
			ref, err = e.ResolveRelationReference(auth, name, true)
		} else {
			ref, err = e.ResolveReference(auth, name)
		}
	} else {
		_, indexBuild := stmt.(*parser.CreateIndex)
		_, partitionCreate := stmt.(*parser.CreateTable)
		ref, err = e.ResolveRelationReference(parentAuth, name, mode == lock.ShareUpdateExclusive || rename || indexBuild || partitionCreate)
	}
	return ref, auth, retained, err
}

// checkRelationTargetAuthorityLocked checks the authority the statement needs
// over its resolved target: view replacement, owner-only and rename rules,
// and the partition consumer boundary.
func (s *StatementScope) checkRelationTargetAuthorityLocked(
	stmt parser.Statement,
	target table.Target,
	ref ids.ObjectRef,
	auth, parentAuth AuthorizationView,
) error {
	e := s.Engine()
	ownerOnly, viewReplacement, tableRename := target.OwnerOnly, target.ViewReplacement, target.TableRename
	var err error
	switch utility := stmt.(type) {
	case *parser.CreateView:
		if ref.Domain() != nil {
			err = auth.Check(access.Requirement{Object: ref, OwnerOnly: true})
			if err == nil {
				d := auth.Catalog.MustRelation(ref.Address)
				if d.RelationKind != catalog.ViewRelation {
					err = sqlstate.New("42809", fmt.Sprintf(`"%s" is not a view`, d.Name()))
				}
			}
		}
	case *parser.AlterView:
		if ref.Domain() != nil {
			err = view.AlterViewAuthority(parentAuth.View, parentAuth, ref, utility)
		}
	}
	if ownerOnly && !viewReplacement && err == nil {
		if ref.Domain() != nil {
			err = parentAuth.Check(access.Requirement{Object: ref, OwnerOnly: true, OwnerNoun: view.PolicyOwnerNoun(stmt)})
			if _, altering := stmt.(*parser.AlterTable); altering && err == nil {
				err = table.AlterTableLookupKind(parentAuth.Catalog.MustRelation(ref.Address))
			}
		}
		if tableRename && ref.Domain() != nil && err == nil {
			err = auth.CheckCreate(e.Catalog.Domain.Ref(ref.Epoch, auth.Catalog.Get(ref.Address).Namespace()))
		}
	}
	if err == nil && ref.Domain() != nil {
		err = partition.ConsumerBoundary(auth.Catalog, stmt, auth.Catalog.MustRelation(ref.Address), partitionReplayAllowed(s.Op, auth))
	}
	return err
}

// captureRelationTargetDefinitionLocked captures the target's definition
// stamp, a materialized view's defining authority, and the lexical target
// name of statements whose body is analyzed again.
func (s *StatementScope) captureRelationTargetDefinitionLocked(
	stmt parser.Statement,
	name parser.ObjectName,
	ref ids.ObjectRef,
	retained bool,
	auth AuthorizationView,
	source bool,
) (ids.DefinitionRevision, *catalog.Relation, error) {
	e := s.Engine()
	var definitionStamp ids.DefinitionRevision
	var materializedAlterAuthority *catalog.Relation
	var err error
	definitionStamp = DefinitionStamp(auth.Catalog.Get(ref.Address), PreparedEnvironment{Sequences: &PayloadOf(s.Op.Session).Sequences})
	if utility, ok := stmt.(*parser.AlterView); ok && utility.Materialized {
		materializedAlterAuthority = auth.Catalog.MustRelation(ref.Address)
	}
	_, attaching := stmt.(*parser.AlterTableAttachPartition)
	_, detaching := stmt.(*parser.AlterTableDetachPartition)
	alter, altering := stmt.(*parser.AlterTable)
	if source || session.StatementTraits(stmt).PreparableBody || attaching || detaching || altering && table.ClassifyAlterActions(alter.Actions).HasRelationshipActions {
		lexical := ref
		if retained {
			lexical, err = e.AdmissionNameReference(auth, name)
		}
		if source {
			table := stmt.(*parser.Select).From.(*parser.TableReference)
			entry := s.QueryLockAdmission.TableQueries[table]
			entry.Lexical = lexical
			s.QueryLockAdmission.TableQueries[table] = entry
		} else {
			s.AdmittedTargetName, s.AdmittedTargetLexical = name, lexical
		}
	}
	return definitionStamp, materializedAlterAuthority, err
}

// relationLockWaitError positions a failed relation lock wait at the target
// name where parse analysis reports it.
func (s *StatementScope) relationLockWaitError(
	err error,
	stmt, authorityStmt parser.Statement,
	mode lock.Mode,
	execute bool,
	name parser.ObjectName,
) error {
	// Parse analysis opens SELECT/INSERT/UPDATE/DELETE with a positioned
	// error callback. CREATE VIEW analyzes its body during utility execution,
	// even for a held handle; its quiet Describe has no cached source analysis.
	// Cached query execution, COPY targets and other utility locks do not.
	// Query cancellation (57014) deliberately bypasses that callback.
	_, copyTarget := stmt.(*parser.Copy)
	_, viewDefinition := authorityStmt.(*parser.CreateView)
	if !copyTarget && (mode == lock.AccessShare || mode == lock.RowShare || mode == lock.RowExclusive) && (!execute || s.Expected == nil || viewDefinition) {
		var diagnostic *sqlstate.Error
		if errors.As(err, &diagnostic) &&
			(diagnostic.Code == "55P03" || diagnostic.Code == "40P01" || diagnostic.Code == "25P04" || diagnostic.Code == "57P01") &&
			name.Parts[0].Pos.Character > 0 {
			copy := *diagnostic
			copy.Position = strconv.Itoa(name.Parts[0].Pos.Character)
			return &copy
		}
	}
	return err
}

// acquireTargetDescendants locks the partitions a statement on a partitioned
// target reaches.
func (s *StatementScope) acquireTargetDescendants(stmt parser.Statement, ref ids.ObjectRef) error {
	e := s.Engine()
	var err error
	partitionDrop := false
	e.Mu.Lock()
	if ref.Domain() != nil {
		err = s.ObservePartitionRelationLocked(ref)
		if action, ok := stmt.(*parser.AlterTable); ok && err == nil {
			d, exists := e.PrivateCatalogLocked(s.PendingCatalog()).Relation(ref.Address)
			partitionDrop = exists && catalog.HierarchyRelation(d) &&
				(index.PartitionConstraintDropActions(d, action.Actions) || table.PartitionForeignKeyDropActions(d, action.Actions))
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	switch creation := stmt.(type) {
	case *parser.CreateTable:
		if !creation.PartitionOf.Bound.Default {
			if err = s.acquirePartitionDefinitionDefault(ref); err != nil {
				return err
			}
		}
	case *parser.AlterTable:
		if partitionDrop {
			if err = s.AcquirePartitionDescendants(ref, lock.AccessExclusive); err != nil {
				return err
			}
		}
	case *parser.CreateIndex:
		if err = s.AcquirePartitionDescendants(ref, lock.Share); err != nil {
			return err
		}
	case *parser.CreateTrigger:
		if err = s.AcquirePartitionDescendants(ref, lock.ShareRowExclusive); err != nil {
			return err
		}
	case *parser.Select, *parser.Insert:
		if !table.SourceOnly(stmt) {
			if err = s.AcquirePartitionDescendants(ref, lock.AccessShare); err != nil {
				return err
			}
		}
	case *parser.Update:
		if !creation.Only {
			if err = s.AcquirePartitionDescendants(ref, lock.RowExclusive); err != nil {
				return err
			}
		}
	case *parser.Copy:
		if creation.From {
			if err = s.AcquirePartitionDescendants(ref, lock.AccessShare); err != nil {
				return err
			}
		}
	}
	return nil
}

// installRelationTargetLocked revalidates the admitted target after its lock
// wait and installs it as the statement's locked target or query source.
func (s *StatementScope) installRelationTargetLocked(
	stmt, authorityStmt parser.Statement,
	target table.Target,
	admitted relationTargetAdmission,
	txref ids.TxRef,
	source bool,
) (*catalog.Relation, error) {
	e := s.Engine()
	ref, mode := admitted.ref, target.Mode
	materializedAlterAuthority := admitted.materializedAlterAuthority
	descriptor, live := e.PrivateCatalogLocked(s.PendingCatalog()).Relation(ref.Address)
	if ref.Domain() != e.Catalog.Domain || ref.Epoch != e.Catalog.State.Epoch() || txref.Epoch() != e.Catalog.State.Epoch() || !live {
		return nil, ids.ErrCatalogReplaced
	}
	if materializedAlterAuthority != nil &&
		(descriptor.RelationKind != materializedAlterAuthority.RelationKind ||
			!catalog.RelationDefiningAuthorityCompatible(materializedAlterAuthority, descriptor) ||
			descriptor.SQLIndex != materializedAlterAuthority.SQLIndex) {
		// Check current ownership on the admitted identity, not its old name.
		// A still-authorized actor cannot adopt a changed defining predecessor.
		currentAuth, authorityErr := s.statementAuthorizationLocked(authorityStmt)
		if authorityErr != nil {
			return nil, authorityErr
		}
		if authorityErr = view.AlterViewAuthority(currentAuth.View, currentAuth, ref, stmt.(*parser.AlterView)); authorityErr != nil {
			return nil, authorityErr
		}
		return nil, ids.ErrCatalogReplaced
	}
	if DefinitionStamp(descriptor, PreparedEnvironment{Sequences: &PayloadOf(s.Op.Session).Sequences}) != admitted.definitionStamp {
		s.prepared.changedDuringAdmission = true
	}
	if source {
		s.QuerySources = append(
			s.QuerySources,
			exec.Leaf{Ref: ref, Relation: descriptor, Only: table.SourceOnly(stmt), Storage: e.PrivateStorageLocked(s.PendingCatalog(), ref.Address)},
		)
	} else {
		s.LockedRef = ref
		s.LockedDescriptor = descriptor
		storageTarget := false
		switch statement := stmt.(type) {
		case *parser.Copy:
			storageTarget = descriptor.RelationKind == catalog.TableRelation || descriptor.RelationKind == catalog.MaterializedViewRelation
		case *parser.Delete, *parser.Update, *parser.Merge:
			storageTarget = descriptor.RelationKind == catalog.TableRelation
		case *parser.Insert:
			storageTarget = descriptor.RelationKind == catalog.TableRelation && (len(s.mutations) != 0 || statement.Conflict != nil && statement.Conflict.Update)
		}
		if storageTarget {
			s.LockedStorage = e.PrivateStorageLocked(s.PendingCatalog(), ref.Address)
			if s.LockedStorage == nil {
				return nil, errors.New("stuntgres: relation storage is missing")
			}
		}
		s.lockedIdentityOnly = mode == lock.ShareUpdateExclusive || mode == lock.Share
	}
	return descriptor, nil
}

// recheckRelationTargetAuthorityLocked revalidates current role authority over
// the locked target: definition evolution while waiting is valid for this
// exact relation, a changed authority is not.
func (s *StatementScope) recheckRelationTargetAuthorityLocked(
	stmt, authorityStmt parser.Statement,
	target table.Target,
	ref ids.ObjectRef,
	descriptor *catalog.Relation,
) error {
	e := s.Engine()
	name, ownerOnly, viewReplacement, tableRename := target.Name, target.OwnerOnly, target.ViewReplacement, target.TableRename
	// Definition evolution while waiting is valid for this exact relation.
	// Pin the grant-time descriptor and revalidate current role authority.
	auth, err := s.statementAuthorizationLocked(authorityStmt)
	if err != nil {
		return err
	}
	if viewReplacement {
		ns := s.ViewCreationOrZero().Namespace
		if s.ViewCreationOrZero().Changes != nil {
			auth.Catalog = e.PrivateCatalogLocked(s.ViewCreationOrZero().Changes)
			auth.Recapture(auth.Catalog)
		}
		if auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns.Address, Name: name.Parts[len(name.Parts)-1].Text}) != ref.Address {
			return ids.ErrCatalogReplaced
		}
		if err := auth.CheckCreate(ns); err != nil {
			return err
		}
		if err := auth.Check(access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
			return err
		}
		if descriptor.RelationKind != catalog.ViewRelation {
			return sqlstate.New("42809", fmt.Sprintf(`"%s" is not a view`, descriptor.Name()))
		}
		return nil
	}
	if ownerOnly {
		parentAuth := auth
		if creation, ok := stmt.(*parser.CreateTable); ok {
			parentAuth, err = e.PartitionParentAuthorization(s.Op, auth, creation)
			if err != nil {
				return err
			}
			if err := s.checkPartitionCreationNamespaceLocked(auth, creation); err != nil {
				return err
			}
		}
		if _, attaching := stmt.(*parser.AlterTableAttachPartition); attaching {
			parentAuth, err = e.PartitionAttachAuthorization(s.Op, auth)
			if err != nil {
				return err
			}
		}
		if err := parentAuth.Check(access.Requirement{Object: ref, OwnerOnly: true, OwnerNoun: view.PolicyOwnerNoun(stmt)}); err != nil {
			return err
		}
		if _, altering := stmt.(*parser.AlterTable); altering {
			if err := table.AlterTableLookupKind(descriptor); err != nil {
				return err
			}
		}
		if tableRename {
			return auth.CheckCreate(e.Catalog.Domain.Ref(ref.Epoch, descriptor.Namespace()))
		}
		return nil
	}
	return nil
}

func (s *StatementScope) ValidateLockedRelation() error {
	return s.validateRelationGrantsLocked(false)
}

// Final analysis refreshes compatible source metadata in the same critical
// section as authorization/binding. Later validation never rewrites layouts.
func (s *StatementScope) RefreshRelationGrantsLocked() error {
	return s.validateRelationGrantsLocked(true)
}

func (s *StatementScope) validateRelationGrantsLocked(refreshSources bool) error {
	e := s.Engine()
	if err := s.validateInheritanceRelationshipsLocked(e); err != nil {
		return err
	}
	if len(s.mutations) != 0 {
		active := s.ActiveMutation
		defer s.activateMutation(active)
		for i := range s.mutations {
			s.activateMutation(i)
			if err := s.validateActiveMutationLocked(); err != nil {
				return err
			}
		}
		s.activateMutation(active)
	}
	if len(s.QuerySources) == 0 && s.LockedRef.Domain() == nil && len(s.PartitionRelations) == 0 {
		return nil
	}
	view := e.PrivateCatalogLocked(s.PendingCatalog())
	for _, source := range s.Inheritance.relations {
		if _, err := CurrentQuerySourceLocked(e, view, s.PendingCatalog(), source); err != nil {
			return err
		}
	}
	for i, source := range s.QuerySources {
		current, err := CurrentQuerySourceLocked(e, view, s.PendingCatalog(), source)
		if err != nil {
			return err
		}
		if refreshSources && (current.RelationKind != catalog.MaterializedViewRelation || s.View == nil) {
			s.QuerySources[i].Relation = current
			if current.RelationKind == catalog.MaterializedViewRelation {
				s.QuerySources[i].Storage = e.PrivateStorageLocked(s.PendingCatalog(), source.Ref.Address)
			}
		}
	}
	if len(s.mutations) != 0 {
		return nil
	}
	return s.validateActiveMutationLocked()
}

func (s *StatementScope) validateActiveMutationLocked() error {
	e := s.Engine()
	if s.LockedRef.Domain() == nil {
		return nil
	}
	view := e.PrivateCatalogLocked(s.PendingCatalog())
	if s.LockedRef.Domain() != e.Catalog.Domain || s.LockedRef.Epoch != e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	current := view.Get(s.LockedRef.Address)
	if s.lockedIdentityOnly {
		if _, ok := current.(*catalog.Relation); !ok {
			return ids.ErrCatalogReplaced
		}
	} else if s.LockedStorage != nil {
		relation, ok := current.(*catalog.Relation)
		captured, capturedOK := s.LockedDescriptor.(*catalog.Relation)
		if !ok ||
			!capturedOK ||
			s.LockedRef.Address.SubID != 0 ||
			e.PrivateStorageLocked(s.PendingCatalog(), s.LockedRef.Address) != s.LockedStorage ||
			!index.SameRelationRowShape(captured, relation) {
			return ids.ErrCatalogReplaced
		}
	} else if current != s.LockedDescriptor {
		return ids.ErrCatalogReplaced
	}
	for _, target := range s.InheritedTargets {
		if _, err := CurrentQuerySourceLocked(e, view, s.PendingCatalog(), target); err != nil {
			return err
		}
	}
	for address, captured := range s.PartitionRelations {
		current, _ := view.Relation(address)
		if current != captured && !partition.AppendCompatible(captured, current) && !partition.PendingCompatible(captured, current) {
			return ids.ErrCatalogReplaced
		}
	}
	if s.ViewWrite != nil {
		for _, layer := range s.ViewWrite.Layers {
			current, ok := view.Relation(layer.Ref.Address)
			if !ok || current.View != layer.Relation.View || !index.SameRelationRowShape(current, layer.Relation) {
				return ids.ErrCatalogReplaced
			}
		}
	}
	return nil
}

// Called under Engine.mu after partitionParentAuthorization validates any
// trusted importer provenance. Destination rights belong to the named child
// principal, never the parent's private restore authorization.
func (s *StatementScope) checkPartitionCreationNamespaceLocked(auth AuthorizationView, creation *parser.CreateTable) error {
	if creation.Persistence == parser.PersistenceTemporary {
		return nil
	}
	ns, deferredTemp, err := s.Engine().creationNamespaceDestination(auth, creation.Name, false)
	if err == nil && !deferredTemp && !OperationReplayOrZero(s.Op).Ambient.TableDestination {
		err = auth.CheckCreate(ns)
	}
	if err != nil {
		return ddl.CreationError(err, creation.Name)
	}
	return nil
}
