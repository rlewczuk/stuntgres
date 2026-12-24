package typecmds

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// ExecuteCreateEnum runs CREATE TYPE ... AS ENUM.
func ExecuteCreateEnum(scope *core.StatementScope, create *parser.CreateEnum, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, changes, stage, err := beginTypeStageLocked(scope)
	if err != nil {
		return core.Result{}, err
	}
	defer e.DiscardCatalogStage(stage)
	if err := typedef.StageCreateEnumLocked(NewTypeHost(e, scope.Op, stage), auth, create); err != nil {
		return core.Result{}, err
	}
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
	if len(scope.Owner.Savepoints) == 0 {
		journal := typedef.EnumWritable(changes)
		if journal.Created == nil {
			journal.Created = make(map[ids.ObjectAddress]bool)
		}
		for a, typ := range catalog.OfKind[*catalog.Type](stage.Descriptors()) {
			if typ.SQLType.IsEnum() {
				journal.Created[a] = true
			}
		}
	}
	recordTypeStageLocked(scope, changes, stage)
	return core.Result{}, nil
}

// ExecuteCreateRange runs CREATE TYPE ... AS RANGE.
func ExecuteCreateRange(scope *core.StatementScope, create *parser.CreateRange, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, changes, stage, err := beginTypeStageLocked(scope)
	if err != nil {
		return core.Result{}, err
	}
	defer e.DiscardCatalogStage(stage)
	if err := typedef.StageCreateRangeLocked(NewTypeHost(e, scope.Op, stage), auth, create); err != nil {
		return core.Result{}, err
	}
	// Retain the constructor's actual fresh range identity for the same
	// bounded owner-pair protocol used by CREATE DOMAIN. Never resolve
	// a later object by name or substitute the companion/array identity.
	var created ids.ObjectRef
	for address, typ := range catalog.OfKind[*catalog.Type](stage.Descriptors()) {
		if typ.SQLType.IsRange() && stage.Base.Get(address) == nil {
			created = e.Catalog.Domain.Ref(stage.Base.Epoch(), address)
			break
		}
	}
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
	recordTypeStageLocked(scope, changes, stage)
	return core.Result{Created: created}, nil
}

// ExecuteAlterEnum locks the enum and the relations whose descriptors or
// physical generations must be reowned before staging the combined journal.
func ExecuteAlterEnum(scope *core.StatementScope, alter *parser.AlterEnum, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	op := scope.Op
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var locked ids.ObjectRef
	if err == nil {
		_, locked, err = typedef.ResolveAlterEnumLocked(core.DDLHost{E: e, Op: op}, auth, alter.Name)
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	// New-label bytes are immutable: reject invalid input before entering
	// the type queue, after object/kind/owner precedence has been resolved.
	if len(alter.Label.Text) > 63 {
		d := sqlstate.New("42602", fmt.Sprintf(`invalid enum label "%s"`, alter.Label.Text))
		d.Detail = "Labels must be 63 bytes or less."
		return core.Result{}, d
	}
	// Same manager/ticket/deadline authority as transactional sequence DDL;
	// resource is the actual type object, never a fabricated relation alias.
	if err := scope.AcquireSequence(locked, lock.TypeExclusive, true); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, old, err := authorizeEnumAlterLocked(scope, alter.Name, locked)
	if err != nil {
		return core.Result{}, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	defer func() { e.DiscardCatalogStage(stage) }()
	edit, err := typedef.StageAlterEnumLabelLocked(NewTypeHost(e, op, stage), old, alter)
	if err != nil {
		return core.Result{}, err
	}
	if edit.Skipped {
		scope.CatalogAuthority = auth.CatalogAuthorityLocked(locked, e.Catalog.State.Get(locked.Address))
		// AlterEnum returns the real type address even when AddEnumLabel
		// only emits its IF NOT EXISTS notice.
		scope.RecordDDLCommand("ALTER TYPE", locked.Address)
		return core.Result{}, nil
	}

	// The type grant protects the label generation. An ACL writer can still
	// replace its wrapper while the derived consumers are being admitted.
	label, commands := stage.Get(locked.Address).(*catalog.Type), stage.DDLCommands
	var granted map[ids.ObjectAddress]struct{}
	for {
		if err := captureEnumGenerationsLocked(scope, stage); err != nil {
			return core.Result{}, err
		}
		missing := stage.MissingTypeGenerationConsumers(func(address ids.ObjectAddress) bool {
			_, ok := granted[address]
			return ok
		})
		if len(missing) == 0 {
			break
		}
		if granted == nil {
			granted = make(map[ids.ObjectAddress]struct{}, len(missing))
		}
		e.DiscardCatalogStage(stage)
		stage = nil
		e.Mu.Unlock()
		for _, address := range missing {
			ref := locked.Domain().Ref(locked.Epoch, address)
			if err = scope.AcquireCatalogResource(lock.Resource{ObjectRef: ref}, lock.ShareUpdateExclusive); err != nil {
				break
			}
			granted[address] = struct{}{}
		}
		e.Mu.Lock()
		if err != nil {
			return core.Result{}, err
		}
		var current *catalog.Type
		auth, current, err = authorizeEnumAlterLocked(scope, alter.Name, locked)
		if err != nil {
			return core.Result{}, err
		}
		if current != old {
			// Enum ACL edits keep the definition revision and descriptor.
			// Do not transplant a label over a different definition, owner
			// or installed provenance even if the name and ref still match.
			if current.Revision() != old.Revision() || current.SQLType != old.SQLType ||
				current.Owner != old.Owner || current.Origin != old.Origin {
				return core.Result{}, ids.ErrCatalogReplaced
			}
			next := *current
			next.SQLType, next.ObjectRevision = label.SQLType, label.ObjectRevision
			label, old = &next, current
		}
		stage = e.BeginAuthorizedCatalogStage(auth, op.Session)
		// Transfer the already staged label onto the fresh stage, whose
		// predecessor is exact. Do not replay the label or its DDL command.
		if err := stage.Candidate.Replace(label); err != nil {
			return core.Result{}, err
		}
		stage.DDLCommands = commands
	}

	scope.CatalogAuthority = auth.CatalogAuthorityLocked(locked, e.Catalog.State.Get(locked.Address))
	changes := scope.PendingCatalog().Clone()
	journal := typedef.EnumWritable(changes)
	journal.LabelChanged = true
	noteTemporaryEnumGenerations(journal, changes, stage)
	if edit.Added && (!journal.CreatedTypes()[locked.Address] || len(scope.Owner.Savepoints) != 0) {
		if journal.Unsafe == nil {
			journal.Unsafe = make(map[int64]bool)
		}
		journal.Unsafe[edit.Member] = true
	}
	if err := adoptEnumGenerationsLocked(scope, changes, stage); err != nil {
		return core.Result{}, err
	}
	recordTypeStageLocked(scope, changes, stage)
	return core.Result{}, nil
}

// authorizeEnumAlterLocked rechecks ownership of the exact admitted enum.
// The caller holds Engine.Mu after acquiring the type or consumer grants.
func authorizeEnumAlterLocked(scope *core.StatementScope, name parser.ObjectName, locked ids.ObjectRef) (core.AuthorizationView, *catalog.Type, error) {
	e := scope.Engine()
	if locked.Domain() != e.Catalog.Domain || locked.Epoch != e.Catalog.State.Epoch() {
		return core.AuthorizationView{}, nil, ids.ErrCatalogReplaced
	}
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return core.AuthorizationView{}, nil, err
	}
	current, ref, err := typedef.ResolveAlterEnumLocked(core.DDLHost{E: e, Op: scope.Op}, auth, name)
	if err == nil && ref != locked {
		err = ids.ErrCatalogReplaced
	}
	return auth, current, err
}

// beginTypeStageLocked authorizes the statement, clones its pending catalog
// journal and begins an authorized catalog stage. Engine.Mu is held on entry
// and on every return; the caller discards the stage.
func beginTypeStageLocked(scope *core.StatementScope) (core.AuthorizationView, *session.Journal, *core.CatalogStage, error) {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return core.AuthorizationView{}, nil, nil, err
	}
	changes := scope.PendingCatalog().Clone()
	return auth, changes, e.BeginAuthorizedCatalogStage(auth, scope.Op.Session), nil
}

// recordTypeStageLocked records the staged descriptors in the statement's
// catalog journal and its event trigger commands. Engine.Mu is held.
func recordTypeStageLocked(scope *core.StatementScope, changes *session.Journal, stage *core.CatalogStage) {
	e := scope.Engine()
	changes.RecordCandidateDefaults(e.Catalog.State, &stage.Candidate)
	for a, d := range stage.Descriptors() {
		e.CatalogChangeLocked(changes, a, d)
	}
	scope.InstallCatalog(changes)
	if scope.EventCommand != nil && scope.EventCommand.CollectDDL {
		scope.EventCommand.Commands = append(scope.EventCommand.Commands, stage.DDLCommands...)
	}
}
