package typecmds

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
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

// ExecuteAlterEnum runs ALTER TYPE on an enum: the type is resolved and
// locked first, then the label edit is staged under Engine.Mu.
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
	auth, changes, stage, err := beginTypeStageLocked(scope)
	if err != nil {
		return core.Result{}, err
	}
	defer e.DiscardCatalogStage(stage)
	host := NewTypeHost(e, op, stage)
	old, ref, err := typedef.ResolveAlterEnumLocked(host, auth, alter.Name)
	if err != nil {
		return core.Result{}, err
	}
	if ref != locked {
		return core.Result{}, ids.ErrCatalogReplaced
	}
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(ref, e.Catalog.State.Get(ref.Address))
	edit, err := typedef.StageAlterEnumLabelLocked(host, old, alter)
	if err != nil {
		return core.Result{}, err
	}
	if edit.Skipped {
		// AlterEnum returns the real type address even when AddEnumLabel
		// only emits its IF NOT EXISTS notice.
		scope.RecordDDLCommand("ALTER TYPE", ref.Address)
		return core.Result{}, nil
	}
	if edit.Added && (!typedef.EnumJournalOf(changes.Enum).CreatedTypes()[ref.Address] || len(scope.Owner.Savepoints) != 0) {
		journal := typedef.EnumWritable(changes)
		if journal.Unsafe == nil {
			journal.Unsafe = make(map[int64]bool)
		}
		journal.Unsafe[edit.Member] = true
	}
	// Existing private replacements must be the inputs to dependent reowning,
	// rather than the committed stores they already superseded.
	for a, shape := range changes.Storage {
		if stage.RowShapes == nil {
			stage.RowShapes = make(map[ids.ObjectAddress]storage.RowShape)
		}
		stage.RowShapes[a] = storage.RowShape{
			Original:            shape.Original,
			Replacement:         shape.Replacement,
			Generation:          shape.Generation,
			ObservedEnds:        shape.Ends,
			ObservedVisibility:  shape.ObservedVisibility,
			ObservedAuxiliary:   shape.ObservedAuxiliary,
			PreservesVisibility: shape.PreservesVisibility,
			ObservedLength:      len(shape.Root),
			Rewritten:           shape.Rewritten,
		}
	}
	if err := e.ReownStagedTypeGenerationsLocked(stage); err != nil {
		return core.Result{}, err
	}
	if err := adoptEnumGenerationsLocked(scope, changes, stage); err != nil {
		return core.Result{}, err
	}
	recordTypeStageLocked(scope, changes, stage)
	return core.Result{}, nil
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
	scope.Catalog = changes
	if scope.EventCommand != nil && scope.EventCommand.CollectDDL {
		scope.EventCommand.Commands = append(scope.EventCommand.Commands, stage.DDLCommands...)
	}
}
