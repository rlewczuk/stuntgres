package tablecmds

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

// Pending declarations live only inside the isolated Restore invocation. Capture
// the declaring principal and namespace identities, not the later owner directive.
func CaptureRestoredForeignKeys(e *core.Engine, op *session.Operation, raw []parser.ForeignKeyConstraint) (table.RestoredForeignKeys, error) {
	auth, err := core.OperationAuthorization(op)
	if err != nil {
		return table.RestoredForeignKeys{}, err
	}
	pending := table.RestoredForeignKeys{Auth: auth, Definitions: make([]table.RestoredForeignKey, len(raw))}
	for i, f := range raw {
		pending.Definitions[i].Raw = f
	}
	return pending, nil
}

// Only the exact successful creation outcome admits target/path discovery.
// A skipped CREATE must not inspect any ignored declaration, even its schema.
func ResolveRestoredForeignKeyTargets(e *core.Engine, pending *table.RestoredForeignKeys) error {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	for i := range pending.Definitions {
		definition := &pending.Definitions[i]
		path, err := core.LookupNamespacesSnapshot(core.DDLAuthorityOf(pending.Auth), definition.Raw.Target, analyze.RelationLookup)
		if err != nil {
			return err
		}
		definition.Path = make([]ids.ObjectAddress, path.Count())
		for at := range path.Count() {
			namespace := path.At(at)
			definition.Path[at] = namespace
			if definition.Target == (ids.ObjectAddress{}) {
				definition.Target = core.DDLAuthorityOf(pending.Auth).Catalog.NameAddress(
					ids.NameKey{ClassID: ids.RelationClassID, Namespace: namespace, Name: definition.Raw.Target.Parts[len(definition.Raw.Target.Parts)-1].Text},
				)
			}
		}
	}
	return nil
}

type restoredForeignKeyIdentity [3]string // schema, table, constraint

type restoredForeignKeySupport struct{ schema, index string }

func BindRestoredForeignKeys(
	e *core.Engine,
	ctx context.Context,
	op *session.Operation,
	pending []table.RestoredForeignKeys,
	modes []stored.ForeignKeyModeReplay,
	snapshotValid bool,
) error {
	if len(pending) == 0 && len(modes) == 0 {
		return nil
	}
	base := e.CatalogRead()
	stage := e.BeginCatalogStage(base)
	var supports map[restoredForeignKeyIdentity]restoredForeignKeySupport
	if snapshotValid {
		supports = make(map[restoredForeignKeyIdentity]restoredForeignKeySupport)
		for _, record := range modes {
			if record.SupportIndex == "" {
				continue
			}
			identity := restoredForeignKeyIdentity{record.OwnerSchema, record.OwnerTable, record.Constraint}
			supports[identity] = restoredForeignKeySupport{record.SupportSchema, record.SupportIndex}
		}
	}
	e.Mu.Lock()
	err := stageRestoredForeignKeysLocked(e, op, pending, base, stage, supports)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	unvalidated, err := applyRestoredForeignKeyModes(e, stage, modes, snapshotValid)
	if err != nil {
		return err
	}
	view := e.StageRead(stage)
	pendingIDs := make(map[ids.OID]bool)
	for _, declaration := range pending {
		child := view.MustRelation(declaration.Child.Address)
		for _, definition := range declaration.Definitions {
			if definition.BoundSlot < 0 ||
				definition.BoundSlot >= len(child.Constraints.ForeignKeys) ||
				child.Constraints.ForeignKeys[definition.BoundSlot].OID != definition.BoundOID {
				return ids.ErrCatalogReplaced
			}
			pendingIDs[definition.BoundOID] = true
		}
	}
	// The Restore scan reads the committed rows and index roots directly.
	capture := func(ref ids.ObjectRef, idx ids.ObjectAddress) (table.ForeignKeyRows, error) {
		e.Mu.Lock()
		defer e.Mu.Unlock()
		store := e.Storage.Relations[ref.Address]
		if store == nil {
			return table.ForeignKeyRows{}, ids.ErrCatalogReplaced
		}
		rows := table.ForeignKeyRows{Storage: store, Committed: store.Versions, Headers: store.Headers, Ends: store.Ends, Frontier: e.Visibility.CommitSeq()}
		if idx != (ids.ObjectAddress{}) {
			rows.Index, rows.Root = idx, e.Storage.IndexRoots[idx]
		}
		return rows, nil
	}
	for _, declaration := range pending {
		child := view.MustRelation(declaration.Child.Address)
		auth := core.DDLAuthorityOf(declaration.Auth)
		auth.Catalog = view
		auth.Recapture(auth.Catalog)
		scan := table.ForeignKeyScan{View: auth.View, Env: auth, Domain: e.Catalog.Domain, Capture: capture}
		definitions := declaration.Definitions
		if snapshotValid && len(unvalidated) != 0 {
			keep := 0
			for _, definition := range definitions {
				if !unvalidated[definition.BoundOID] {
					keep++
				}
			}
			if keep == 0 {
				definitions = nil
			} else if keep != len(definitions) {
				filtered := make([]table.RestoredForeignKey, 0, keep)
				for _, definition := range definitions {
					if !unvalidated[definition.BoundOID] {
						filtered = append(filtered, definition)
					}
				}
				definitions = filtered
			}
		}
		if err := table.ScanRestoredForeignKeys(ctx, scan, child, definitions); err != nil {
			return err
		}
	}
	// Some post-data declarations (notably NOT VALID forms) were installed by
	// real ALTER before this finish hook. A changed SQL seal also requires
	// ordinary validation of every installed valid FK, not only pending CREATEs.
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	auth.Catalog = view
	for _, child := range view.Relations() {
		ownerAuth := auth
		ownerAuth.State.CurrentUser = child.Owner
		ownerAuth.Recapture(view)
		scan := table.ForeignKeyScan{View: ownerAuth.View, Env: ownerAuth, Domain: e.Catalog.Domain, Capture: capture}
		for slot, key := range child.Constraints.ForeignKeys {
			if key.ParentOID != 0 || pendingIDs[key.OID] || key.NotValid || snapshotValid && unvalidated[key.OID] {
				continue
			}
			selected := [1]table.RestoredForeignKey{{BoundOID: key.OID, BoundSlot: slot}}
			if err := table.ScanRestoredForeignKeys(ctx, scan, child, selected[:]); err != nil {
				return err
			}
		}
	}
	prepared, err := e.ValidateCatalogStage(ctx, stage)
	if err != nil {
		return err
	}
	_, err = e.PublishCatalogOperation(op, nil, prepared, core.PublishToken{Epoch: base.Epoch()})
	return err
}

// stageRestoredForeignKeysLocked is the lock window of BindRestoredForeignKeys.
// Engine.Mu is held on entry and on every return.
func stageRestoredForeignKeysLocked(
	e *core.Engine,
	op *session.Operation,
	pending []table.RestoredForeignKeys,
	base catalog.Read,
	stage *core.CatalogStage,
	supports map[restoredForeignKeyIdentity]restoredForeignKeySupport,
) error {
	if len(supports) != 0 {
		auth, err := e.AuthorizationLocked(op)
		if err != nil {
			return err
		}
		if !core.PartitionConstraintReplayImport(e, op, auth) {
			return ids.ErrCatalogReplaced
		}
	}
	h := NewTableHost(e, op, stage)
	for _, declaration := range pending {
		if declaration.Child.Domain() != e.Catalog.Domain || declaration.Child.Epoch != base.Epoch() {
			return ids.ErrCatalogReplaced
		}
		child, ok := stage.Get(declaration.Child.Address).(*catalog.Relation)
		if !ok {
			old, ok := base.Relation(declaration.Child.Address)
			if !ok {
				return ids.ErrCatalogReplaced
			}
			copy := *old
			copy.Constraints.ForeignKeys = slices.Clone(old.Constraints.ForeignKeys)
			child = &copy
			stage.UpdateDescriptor(child)
		}
		for i := range declaration.Definitions {
			definition := &declaration.Definitions[i]
			if definition.Inherited != nil {
				if err := validateRestoredInheritedForeignKey(e, definition.Inherited, op, declaration, base); err != nil {
					return err
				}
			}
			target, err := definition.ResolveTarget(base)
			if err != nil {
				return err
			}
			supporting := definition.Supporting
			archived := child.Partition != nil && supports != nil
			if archived {
				namespace := base.MustNamespace(child.Namespace())
				identity := restoredForeignKeyIdentity{namespace.Name(), child.Name(), definition.Raw.Name.Text}
				support, found := supports[identity]
				if !found {
					return fmt.Errorf("stuntgres: missing foreign-key snapshot support")
				}
				ns := base.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: support.schema})
				supporting = base.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: support.index})
				if supporting == (ids.ObjectAddress{}) {
					return fmt.Errorf("stuntgres: missing foreign-key snapshot support index")
				}
				delete(supports, identity)
			}
			slot := len(child.Constraints.ForeignKeys)
			if err := table.StageRestoredForeignKey(h, declaration.Auth, child, definition.Raw, target, supporting, archived); err != nil {
				return err
			}
			definition.BoundSlot = slot
			bound := &child.Constraints.ForeignKeys[definition.BoundSlot]
			definition.BoundOID = bound.OID
			if definition.Inherited != nil && !definition.Inherited.Accepts(bound) {
				return ids.ErrCatalogReplaced
			}
		}
	}
	if len(supports) != 0 {
		return fmt.Errorf("stuntgres: unused foreign-key snapshot support")
	}
	for _, declaration := range pending {
		child := stage.Get(declaration.Child.Address).(*catalog.Relation)
		if child.Partition == nil {
			continue
		}
		for _, definition := range declaration.Definitions {
			if err := table.StageExistingForeignKeyPartitions(h, child, child.Constraints.ForeignKeys[definition.BoundSlot]); err != nil {
				return err
			}
		}
	}
	return nil
}
