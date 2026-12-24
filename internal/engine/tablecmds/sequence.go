package tablecmds

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/sepgsql"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// Caller holds Engine.mu. Drop it for manager admission and restore it on every
// return; the dependency lock belongs to the statement's transaction ticket.
func ownedSequenceRelock(
	scope *core.StatementScope,
	auth *core.AuthorizationView,
	changes *session.Journal,
	d *catalog.Relation,
	raw parser.ObjectName,
) (ids.ObjectAddress, error) {
	e := scope.Engine()
	table, column, none, err := sequence.ParseOwnedBy(raw)
	if err != nil || none {
		return ids.ObjectAddress{}, err
	}
	ref, err := e.ResolveRelationReference(*auth, table, false)
	if err != nil {
		return ids.ObjectAddress{}, err
	}
	e.Mu.Unlock()
	err = scope.AcquireSequence(ref, lock.AccessShare, true)
	e.Mu.Lock()
	if err != nil {
		return ids.ObjectAddress{}, err
	}
	fresh, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return ids.ObjectAddress{}, err
	}
	fresh.Catalog = e.PrivateCatalogLocked(changes)
	fresh.Recapture(fresh.Catalog)
	*auth = fresh
	// Keep the captured incarnation, not a replacement now found by name.
	r, ok := auth.Catalog.Relation(ref.Address)
	if !ok {
		return ids.ObjectAddress{}, ids.ErrCatalogReplaced
	}
	return sequence.CheckOwnedBy(r, d, column)
}

// ExecuteSequenceDDL runs CREATE, ALTER and DROP SEQUENCE in the statement
// scope; it takes Engine.Mu itself and releases it around lock waits.
func ExecuteSequenceDDL(scope *core.StatementScope, stmt parser.Statement, count int) (core.Result, error) {
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	switch s := stmt.(type) {
	case *parser.CreateSequence:
		return createSequence(scope, s)
	case *parser.AlterSequence:
		return alterSequence(scope, s)
	case *parser.DropSequence:
		return dropSequences(scope, s)
	}
	return core.Result{}, sqlstate.New("0A000", "unsupported sequence statement")
}

func captureStagedTemporaryLocked(
	scope *core.StatementScope,
	auth *core.AuthorizationView,
	changes *session.Journal,
	ns ids.ObjectAddress,
) {
	auth.Catalog = scope.Engine().PrivateCatalogLocked(changes)
	auth.Recapture(auth.Catalog)
	if table, ok := changes.Descriptors[ns].(*catalog.Namespace); ok && !table.TemporaryToast && table.Temporary == scope.Op.Session.SessionToken {
		auth.StagedTemporary = table.Address()
	}
}

type createSequencePlan struct {
	name        string
	persistence string
	base        catalog.Read
	ns          ids.ObjectAddress
	key         ids.NameKey
	d           *catalog.Relation
	changes     *session.Journal
	restart     *int64
	rev         ids.DefinitionRevision
}

func createSequence(scope *core.StatementScope, s *parser.CreateSequence) (core.Result, error) {
	e := scope.Engine()
	e.Mu.Lock()
	plan, skipped, err := prepareCreateSequenceLocked(scope, s)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if skipped {
		scope.Op.ExistingRelationNotice(plan.name)
		return core.Result{}, nil
	}
	if plan.persistence != "temporary" {
		if err := scope.AcquireCatalogNamespace(plan.base, plan.ns, s.Name); err != nil {
			return core.Result{}, err
		}
		if err := acquireCatalogBinding(scope, plan.base, catalog.BindingClaim{Key: plan.key, Address: plan.d.Address(), Priority: 1}); err != nil {
			if s.IfNotExists {
				skipped, failure := scope.SkipConcurrentRelation(plan.base, plan.key, s.Name, err)
				if skipped {
					return core.Result{}, nil
				}
				return core.Result{}, failure
			}
			return core.Result{}, err
		}
	}
	e.Mu.Lock()
	err = finishCreateSequenceRelock(scope, s, plan)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	scope.RecordDDLCommand("CREATE SEQUENCE", plan.d.Address())
	return core.Result{}, nil
}

func prepareCreateSequenceLocked(scope *core.StatementScope, s *parser.CreateSequence) (createSequencePlan, bool, error) {
	e := scope.Engine()
	op := scope.Op
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return createSequencePlan{}, false, err
	}
	var options catalog.SequenceOptions
	var restart *int64
	// Ordinary CREATE validates options before DefineRelation checks CREATE
	// authority. IF NOT EXISTS checks the namespace before options or skip.
	if !s.IfNotExists {
		options, restart, err = sequence.BindOptions(nil, storage.SequenceGenerator{}, s.Options)
		if err != nil {
			return createSequencePlan{}, false, err
		}
	}
	changes := scope.PendingCatalog().Clone()
	ns, err := e.RelationCreationNamespaceLocked(auth, s.Name, string(s.Persistence), changes)
	if err != nil {
		return createSequencePlan{}, false, err
	}
	captureStagedTemporaryLocked(scope, &auth, changes, ns.Address)
	if err = auth.CheckCreate(ns); err != nil && !core.OperationReplayOrZero(op).Ambient.TableDestination {
		return createSequencePlan{}, false, err
	}
	persistence, err := core.AdjustCreationPersistence(op, auth, ns, string(s.Persistence))
	if err != nil {
		return createSequencePlan{}, false, err
	}
	if nsd, ok := auth.Catalog.Namespace(ns.Address); ok && nsd.Temporary == op.Session.SessionToken {
		scope.Owner.AccessedTemporary = true
	}
	name := s.Name.Parts[len(s.Name.Parts)-1].Text
	key := ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns.Address, Name: name}
	if _, ok := auth.Catalog.LookupName(key); ok {
		if s.IfNotExists {
			return createSequencePlan{name: name}, true, nil
		}
		return createSequencePlan{}, false, sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, name))
	}
	if s.IfNotExists {
		options, restart, err = sequence.BindOptions(nil, storage.SequenceGenerator{}, s.Options)
		if err != nil {
			return createSequencePlan{}, false, err
		}
	}
	if err := (core.DDLHost{E: e, Op: op}).CheckCreationTablespace(auth, persistence, false); err != nil {
		return createSequencePlan{}, false, err
	}
	options.Persistence = persistence
	oid, err := e.Catalog.AllocateOIDLocked()
	if err != nil {
		return createSequencePlan{}, false, err
	}
	rev, err := e.Catalog.RevisionLocked()
	if err != nil {
		return createSequencePlan{}, false, err
	}
	d := sequence.NewRelation(
		sequence.RelationSpec{
			Address:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid},
			Namespace: ns.Address,
			Name:      name,
			Revision:  rev,
			Owner:     auth.State.CurrentUser,
			Columns:   sequence.Columns(e.Catalog.Current()),
			Options:   options,
		},
	)
	d.Security.ACL = e.CreationACLChangesLocked(changes, auth.Catalog, d.Owner, d.Namespace(), authorization.DefaultSequences)
	// OWNED BY may refresh auth after waiting for its table. Retain the
	// authority that actually passed the earlier namespace CREATE check.
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
	if auth.Sepgsql.Policy != nil {
		// Fence the actual MAC namespace/label against first committed
		// predecessors, including an own-private lazy TEMP namespace.
		if _, observed := changes.Originals[ns.Address]; !observed {
			changes.Originals[ns.Address] = e.Catalog.State.Get(ns.Address)
		}
		label := catalog.SecurityLabelKey{Object: ns.Address, Provider: "selinux"}
		if err = changes.ObserveSecurityLabelPredecessor(e.Catalog.State, label, e.Catalog.State.SecurityLabel(label), changes.Originals[ns.Address]); err != nil {
			return createSequencePlan{}, false, err
		}
	}
	return createSequencePlan{
		name:        name,
		persistence: persistence,
		base:        auth.Catalog,
		ns:          ns.Address,
		key:         key,
		d:           d,
		changes:     changes,
		restart:     restart,
		rev:         rev,
	}, false, nil
}

func finishCreateSequenceRelock(scope *core.StatementScope, s *parser.CreateSequence, plan createSequencePlan) error {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return err
	}
	auth.Catalog = e.PrivateCatalogLocked(plan.changes)
	auth.Recapture(auth.Catalog)
	// Attachment identifies the one prospective owner; Finish(error) still
	// discards it. Neither the descriptor nor generator is recorded yet.
	scope.InstallCatalog(plan.changes)
	if err = e.SepgsqlPostCreateSequenceLocked(scope, auth, plan.changes, plan.d); err != nil {
		return err
	}
	for _, option := range s.Options {
		if option.Name == "owned" {
			plan.d.Sequence.Owned, err = ownedSequenceRelock(scope, &auth, plan.changes, plan.d, option.Owned)
			if err != nil {
				return err
			}
		}
	}
	e.CatalogChangeLocked(plan.changes, plan.d.Address(), plan.d)
	plan.changes.Generators[plan.d.Address()] = sequence.InitialGenerator(*plan.d.Sequence, plan.restart, plan.rev)
	scope.InstallCatalog(plan.changes)
	return nil
}

func alterSequence(scope *core.StatementScope, s *parser.AlterSequence) (core.Result, error) {
	e := scope.Engine()
	op := scope.Op
	e.Mu.Lock()
	ref, missing, err := resolveAlterSequenceLocked(scope, s)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if missing {
		op.EmitNotice(session.LevelNotice, session.MissingRelation(catalog.ObjectNameText(s.Name)))
		return core.Result{}, nil
	}
	mode := lock.ShareRowExclusive
	if s.Action == parser.AlterSequenceActionRename || s.Action == parser.AlterSequenceActionSchema {
		mode = lock.AccessExclusive
	}
	if err = scope.AcquireSequence(ref, mode, true); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return core.Result{}, err
	}
	old, ok := auth.Catalog.Relation(ref.Address)
	if !ok {
		return core.Result{}, ids.ErrCatalogReplaced
	}
	if err = auth.Check(access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
		return core.Result{}, err
	}
	var ownerTarget authorization.PrincipalRef
	if s.Action == parser.AlterSequenceActionOwner {
		ownerTarget, err = access.SchemaOwner(auth.View, s.Target.Text, s.OwnerIdentity)
		if err != nil {
			return core.Result{}, err
		}
		if ownerTarget == old.Owner {
			if err = auth.View.SepgsqlRelationPostAlter(old); err != nil {
				return core.Result{}, err
			}
			if err = op.Context().Err(); err != nil {
				return core.Result{}, err
			}
			scope.RecordDDLCommand("ALTER SEQUENCE", old.Address())
			return core.Result{}, nil
		}
	}
	changes := scope.PendingCatalog().Clone()
	state := e.SequenceGeneratorLocked(scope, ref.Address)
	if state == nil {
		return core.Result{}, fmt.Errorf("stuntgres: sequence state missing")
	}
	options, restart, err := sequence.BindOptions(old.Sequence, *state, s.Options)
	if err != nil {
		return core.Result{}, err
	}
	rev, err := e.Catalog.RevisionLocked()
	if err != nil {
		return core.Result{}, err
	}
	d := *old
	d.ObjectRevision = rev
	d.Sequence = &options
	for _, option := range s.Options {
		if option.Name == "owned" {
			if old.Sequence.Identity {
				a := old.Sequence.Owned
				a.SubID = 0
				return core.Result{}, sequence.IdentityOwnershipError(old, auth.Catalog.MustRelation(a))
			}
			options.Owned, err = ownedSequenceRelock(scope, &auth, changes, &d, option.Owned)
			if err != nil {
				return core.Result{}, err
			}
		}
	}
	if err = auth.Check(access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
		return core.Result{}, err
	}
	switch s.Action {
	case parser.AlterSequenceActionRename:
		d.ObjectName = s.Target.Text
	case parser.AlterSequenceActionLogged, parser.AlterSequenceActionUnlogged:
		if old.Sequence.Persistence == "temporary" {
			return core.Result{}, sequence.TemporaryLoggedError(old, auth.Catalog.MustNamespace(old.Namespace()).Name())
		}
		options.Persistence = string(s.Action)
	case parser.AlterSequenceActionOwner:
		target := ownerTarget
		if options.Owned != (ids.ObjectAddress{}) {
			a := options.Owned
			a.SubID = 0
			return core.Result{}, sequence.LinkedError(&d, auth.Catalog.MustRelation(a), false)
		}
		actor, _ := auth.Roles.Descriptor(auth.State.CurrentUser)
		if !actor.Superuser {
			role, _ := auth.Roles.Descriptor(target)
			allowed, err := auth.Roles.CanSetRole(actor.Ref, target)
			if err != nil {
				return core.Result{}, err
			}
			if !allowed {
				return core.Result{}, sqlstate.New("42501", fmt.Sprintf(`must be able to SET ROLE "%s"`, role.Name))
			}
			targetAuth := auth
			targetAuth.State.CurrentUser = target
			if err = targetAuth.CheckCreate(e.Catalog.Domain.Ref(ref.Epoch, d.Namespace())); err != nil {
				return core.Result{}, err
			}
		}
		d.Owner = target
		d.Security.ACL = authorization.SchemaACLOwner(d.Security.ACL, old.Owner, d.Owner)
	case parser.AlterSequenceActionSchema:
		if options.Owned != (ids.ObjectAddress{}) {
			a := options.Owned
			a.SubID = 0
			return core.Result{}, sequence.LinkedError(&d, auth.Catalog.MustRelation(a), true)
		}
		destination := &parser.CreateSequence{
			Name:        parser.ObjectName{Parts: []parser.Identifier{s.Target, {Text: d.Name()}}},
			Persistence: parser.PersistencePermanent,
		}
		ns, err := e.RelationCreationNamespaceLocked(auth, destination.Name, string(destination.Persistence), changes)
		if err != nil {
			return core.Result{}, err
		}
		// pg_temp may stage a namespace. Resolve permissions and endpoints
		// against that same private catalog, without publishing on rejection.
		captureStagedTemporaryLocked(scope, &auth, changes, ns.Address)
		if err = auth.CheckCreate(ns); err != nil {
			return core.Result{}, err
		}
		if _, err = access.AdjustRelationCreationPersistence(auth.View, auth, ns, string(destination.Persistence)); err != nil {
			return core.Result{}, err
		}
		if err = sequence.CheckSchemaMove(auth.Catalog.MustNamespace(d.Namespace()), auth.Catalog.MustNamespace(ns.Address)); err != nil {
			return core.Result{}, err
		}
		d.ObjectNamespace = ns.Address
	}
	effects := sequence.AlterEffects(old, &d, s.Options, string(s.Action))
	if effects.PlanStamp {
		d.SequencePlanStamp = rev
	}
	if effects.ReplaceGenerator {
		d.StorageLocator, err = e.Catalog.AllocateOIDLocked()
		if err != nil {
			return core.Result{}, err
		}
	}
	key := catalog.DescriptorNameKey(&d)
	if a, exists := auth.Catalog.LookupName(key); exists && a != d.Address() {
		return core.Result{}, sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, d.Name()))
	}
	if old.Namespace() != d.Namespace() {
		if err = auth.View.SepgsqlCheck(old.Namespace(), sepgsql.Permission("db_schema", "remove_name")); err != nil {
			return core.Result{}, err
		}
		if err = auth.View.SepgsqlCheck(d.Namespace(), sepgsql.Permission("db_schema", "add_name")); err != nil {
			return core.Result{}, err
		}
	}
	if old.Name() != d.Name() {
		if err = auth.View.SepgsqlCheck(old.Namespace(), sepgsql.Permission("db_schema", "remove_name")|sepgsql.Permission("db_schema", "add_name")); err != nil {
			return core.Result{}, err
		}
	}
	if err = auth.View.SepgsqlRelationPostAlter(&d); err != nil {
		return core.Result{}, err
	}
	e.CatalogChangeLocked(changes, d.Address(), &d)
	if effects.ReplaceGenerator {
		changes.Generators[d.Address()] = sequence.ReplacementGenerator(*state, rev, restart)
	}
	if effects.DiscardTail {
		if m := core.PayloadOf(op.Session).Sequences.Memory(d.Address()); m != nil {
			m.DiscardTailLocked()
		}
	}
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(ref, e.Catalog.State.Get(ref.Address))
	scope.InstallCatalog(changes)
	scope.RecordDDLCommand("ALTER SEQUENCE", d.Address())
	return core.Result{}, nil
}

func resolveAlterSequenceLocked(scope *core.StatementScope, s *parser.AlterSequence) (ids.ObjectRef, bool, error) {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return ids.ObjectRef{}, false, err
	}
	ref, err := e.ResolveRelationReference(auth, s.Name, false)
	if err != nil {
		if s.IfExists {
			if d, ok := err.(*sqlstate.Error); ok && d.Code == "42P01" {
				return ids.ObjectRef{}, true, nil
			}
		}
		return ids.ObjectRef{}, false, err
	}
	old := auth.Catalog.MustRelation(ref.Address)
	if err = sequence.CheckKind(old); err != nil {
		return ids.ObjectRef{}, false, err
	}
	if err = auth.Check(access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
		return ids.ObjectRef{}, false, err
	}
	return ref, false, nil
}

func dropSequences(scope *core.StatementScope, s *parser.DropSequence) (core.Result, error) {
	e := scope.Engine()
	e.Mu.Lock()
	refs, err := resolveDropSequencesLocked(scope, s)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	for _, ref := range refs {
		if err = scope.AcquireSequence(ref, lock.AccessExclusive, true); err != nil {
			return core.Result{}, err
		}
	}
	e.Mu.Lock()
	changes, targets, checkStage, auth, err := stageSequenceDropLocked(scope, refs)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(checkStage)
	if err != nil {
		return core.Result{}, err
	}
	drop := core.StageDropProvider(scope.Op.Context(), checkStage, scope, changes, nil)
	dependencies, err := drop.PrepareExpressionDependencies(targets, s.Mode, ids.ObjectAddress{})
	if err != nil {
		return core.Result{}, err
	}
	for _, ref := range refs {
		checkStage.MarkDrop(ref.Address, catalog.DropProvenance{Original: true})
		if err := checkStage.Remove(ref); err != nil {
			return core.Result{}, err
		}
	}
	if err = drop.ApplyExpressionDependencies(dependencies); err != nil {
		return core.Result{}, err
	}
	if _, err := e.ValidateCatalogStage(scope.Op.Context(), checkStage); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if auth.Catalog.Epoch() != e.Catalog.State.Epoch() {
		return core.Result{}, ids.ErrCatalogReplaced
	}
	if err := changes.MergeCandidate(e.Catalog.State, auth.Catalog.State(), &checkStage.Candidate); err != nil {
		return core.Result{}, err
	}
	cascade := checkStage.Drop.CascadeNames
	for _, ref := range refs {
		d, ok := auth.Catalog.Relation(ref.Address)
		if !ok {
			return core.Result{}, ids.ErrCatalogReplaced
		}
		if err = index.RelationDropOwner(auth.View, auth, ref, d); err != nil {
			return core.Result{}, err
		}
		if d.Sequence.Identity {
			return core.Result{}, sequence.IdentityDropError(auth.Catalog, d)
		}
		e.CatalogChangeLocked(changes, ref.Address, nil)
		delete(changes.Generators, ref.Address)
	}
	for address, descriptor := range checkStage.Descriptors() {
		next, ok := descriptor.(*catalog.Relation)
		old, oldOK := auth.Catalog.Relation(address)
		if !ok || !oldOK {
			continue
		}
		for _, attribute := range old.Attributes {
			if !next.HasAttribute(attribute) {
				target := address
				target.SubID = attribute
				targets = append(targets, target)
			}
		}
	}
	for address := range checkStage.Removals() {
		targets = append(targets, address)
	}
	changes.Dependencies = append(changes.Dependencies, session.NewDependencyObservation(auth.Catalog.CaptureDescriptorVersion(), targets))
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
	scope.InstallCatalog(changes)
	for _, removal := range checkStage.Removals() {
		if !removal.Internal {
			scope.RecordDroppedObjects(removal.Dropped)
		}
	}
	scope.RecordDroppedObjects(checkStage.DropRecords)
	view.EmitCascade(scope.Op, cascade)
	return core.Result{}, nil
}

func resolveDropSequencesLocked(scope *core.StatementScope, s *parser.DropSequence) ([]ids.ObjectRef, error) {
	e := scope.Engine()
	refs := make([]ids.ObjectRef, 0, len(s.Names))
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return nil, err
	}
	for _, name := range s.Names {
		ref, er := e.ResolveRelationReference(auth, name, false)
		if er != nil {
			if d, ok := er.(*sqlstate.Error); s.IfExists && ok && d.Code == "42P01" {
				scope.Op.EmitNotice(
					session.LevelNotice,
					sqlstate.Error{
						Severity:            "NOTICE",
						SeverityUnlocalized: "NOTICE",
						Code:                "00000",
						Message:             fmt.Sprintf(`sequence "%s" does not exist, skipping`, catalog.ObjectNameText(name)),
					},
				)
				continue
			}
			if d, ok := er.(*sqlstate.Error); ok && d.Code == "42P01" {
				return nil, sqlstate.New("42P01", fmt.Sprintf(`sequence "%s" does not exist`, catalog.ObjectNameText(name)))
			}
			return nil, er
		}
		d := auth.Catalog.MustRelation(ref.Address)
		if d.RelationKind != catalog.SequenceRelation {
			return nil, sequence.NotSequenceError(d)
		}
		if er = index.RelationDropOwner(auth.View, auth, ref, d); er != nil {
			return nil, er
		}
		if d.Sequence.Identity {
			return nil, sequence.IdentityDropError(auth.Catalog, d)
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// stageSequenceDropLocked is the lock window of dropSequences.
// Engine.Mu is held on entry and on every return.
func stageSequenceDropLocked(scope *core.StatementScope, refs []ids.ObjectRef) (
	*session.Journal,
	[]ids.ObjectAddress,
	*core.CatalogStage,
	core.AuthorizationView,
	error,
) {
	e := scope.Engine()
	var auth core.AuthorizationView
	var err error
	auth, err = e.AuthorizationLocked(scope.Op)
	if err != nil {
		return nil, nil, nil, auth, err
	}
	changes := scope.PendingCatalog().Clone()
	targets := make([]ids.ObjectAddress, len(refs))
	for i, ref := range refs {
		targets[i] = ref.Address
	}
	// Every stored-expression owner shares one private dependency closure.
	checkStage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	checkStage.Drop.DependencyPath, err = core.ReferencePath(auth)
	if err != nil {
		return nil, nil, checkStage, auth, err
	}
	return changes, targets, checkStage, auth, nil
}
