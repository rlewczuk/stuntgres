package table

import (
	"context"
	"fmt"
	"slices"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// foreignKeyRowsCapture captures the rows of the relation ref names, with
// the root of index idx when idx is not zero. The engine's capture takes
// Engine.mu, so callers hold nothing.
type foreignKeyRowsCapture func(ref ids.ObjectRef, idx ids.ObjectAddress) (ForeignKeyRows, error)

// ForeignKeyScan is what an initial foreign-key scan reads: the
// authority (View, whose Catalog is the candidate the keys live in, and
// Env) that shapes diagnostics, the domain that names the captured
// relations at the candidate's epoch, the row capture and the session's
// input and output environments.
type ForeignKeyScan struct {
	View    access.View
	Env     access.Environment
	Domain  *ids.Domain
	Capture foreignKeyRowsCapture
	Input   sqltype.InputEnvironment
	Output  sqltype.OutputEnvironment
}

// ForeignKeyCheck is one key to scan: Key as Child declares it.
type ForeignKeyCheck struct {
	Child *catalog.Relation
	Key   catalog.ForeignKeyConstraint
}

// AlterForeignKeyScan is an admitted historical obligation. Disabled records
// an actual later staged disable of this exact identity, independently of
// whether ADD, VALIDATE or an enable originally scheduled the work.
type AlterForeignKeyScan struct {
	catalog.ForeignKeyConstraint
	Disabled bool
}

// ResolveAlterForeignKeys resolves an execution-ordered historical worklist
// against the authentic final child, retaining the existing required prefix.
// Scheduled order is authoritative, not a membership filter over declaration
// order. Repeated identities keep their first position.
func ResolveAlterForeignKeys(child *catalog.Relation, scheduled []AlterForeignKeyScan, prefix []ForeignKeyCheck) ([]ForeignKeyCheck, error) {
	if len(scheduled) == 0 {
		return prefix, nil
	}
	checks := prefix
	for _, selected := range scheduled {
		slot := slices.IndexFunc(child.Constraints.ForeignKeys, func(c catalog.ForeignKeyConstraint) bool { return c.OID == selected.OID })
		if selected.OID == 0 || selected.NotValid || selected.NotEnforced || slot < 0 {
			return nil, ids.ErrCatalogReplaced
		}
		key := child.Constraints.ForeignKeys[slot]
		if key.NotValid != key.NotEnforced ||
			key.NotEnforced && !selected.Disabled ||
			key.Name != selected.Name ||
			key.Target != selected.Target ||
			key.Index != selected.Index ||
			key.Period != selected.Period ||
			key.Full != selected.Full ||
			key.UpdateAction != selected.UpdateAction ||
			key.DeleteAction != selected.DeleteAction ||
			!slices.Equal(key.Attributes, selected.Attributes) ||
			!slices.Equal(key.Referenced, selected.Referenced) ||
			!slices.Equal(key.DeleteAttributes, selected.DeleteAttributes) {
			return nil, ids.ErrCatalogReplaced
		}
		if slices.ContainsFunc(checks, func(previous ForeignKeyCheck) bool {
			return previous.Child.Address() == child.Address() && previous.Key.OID == key.OID
		}) {
			continue
		}
		if len(checks) == len(prefix) {
			checks = make([]ForeignKeyCheck, len(prefix), len(prefix)+len(scheduled))
			copy(checks, prefix)
		}
		// The admitted scan obligation survives final NOT ENFORCED metadata
		// and same-identity timing alterations. Timing defaults do not change
		// the historical row predicate or postpone this DDL validation.
		// Definition links were checked above; execution uses captured flags.
		key = selected.ForeignKeyConstraint
		checks = append(checks, ForeignKeyCheck{Child: child, Key: key})
	}
	return checks, nil
}

// ReferencingForeignKeys are the valid keys of view that the relation at
// address declares or is referenced by, in view's descriptor order.
func ReferencingForeignKeys(view catalog.Read, address ids.ObjectAddress) []ForeignKeyCheck {
	var checks []ForeignKeyCheck
	for _, child := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
		for _, f := range child.Constraints.ForeignKeys {
			if f.NotValid || child.Address() != address && f.Target != address {
				continue
			}
			checks = append(checks, ForeignKeyCheck{Child: child, Key: f})
		}
	}
	return checks
}

// ScanForeignKeys scans the existing rows of every check in order and
// returns the first violation or error. A parent or index missing from the
// candidate is ErrCatalogReplaced.
func ScanForeignKeys(ctx context.Context, v ForeignKeyScan, checks []ForeignKeyCheck) error {
	for _, check := range checks {
		if err := v.validate(ctx, check.Child, check.Key); err != nil {
			return err
		}
	}
	return nil
}

// ScanRestoredForeignKeys scans the keys Restore bound on child. Each
// definition's bound slot must still hold its bound key, else the stage was
// replaced; NOT VALID keys are not scanned.
func ScanRestoredForeignKeys(ctx context.Context, v ForeignKeyScan, child *catalog.Relation, definitions []RestoredForeignKey) error {
	for _, definition := range definitions {
		if definition.BoundSlot < 0 ||
			definition.BoundSlot >= len(child.Constraints.ForeignKeys) ||
			definition.BoundOID == 0 ||
			child.Constraints.ForeignKeys[definition.BoundSlot].OID != definition.BoundOID {
			return ids.ErrCatalogReplaced
		}
		f := child.Constraints.ForeignKeys[definition.BoundSlot]
		if f.NotValid {
			continue
		}
		if err := v.validate(ctx, child, f); err != nil {
			return err
		}
	}
	return nil
}

func (v ForeignKeyScan) validate(ctx context.Context, child *catalog.Relation, f catalog.ForeignKeyConstraint) error {
	view := v.View.Catalog
	parent, ok := view.Relation(f.Target)
	if !ok {
		return ids.ErrCatalogReplaced
	}
	if parent.Partition != nil {
		if child.Partition != nil {
			for _, address := range child.Partition.Children {
				leaf, ok := view.Relation(address)
				if !ok {
					return ids.ErrCatalogReplaced
				}
				slot := slices.IndexFunc(leaf.Constraints.ForeignKeys, func(check catalog.ForeignKeyConstraint) bool {
					return check.ParentOID == f.OID && check.TriggerOIDs[2] != 0
				})
				if slot < 0 {
					return ids.ErrCatalogReplaced
				}
				if err := v.validatePartitionForeignKey(ctx, leaf, parent, child, leaf.Constraints.ForeignKeys[slot], f.OID); err != nil {
					return err
				}
			}
			return nil
		}
		if child.Membership == nil {
			return ids.ErrCatalogReplaced
		}
		owner, ok := view.Relation(child.Membership.Parent)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		return v.validatePartitionForeignKey(ctx, child, parent, owner, f, f.ParentOID)
	}
	if child.Partition != nil && f.ParentOID != 0 {
		return nil // Action-side clones own no referencing rows to validate.
	}
	index, ok := view.Relation(f.Index)
	if !ok {
		return ids.ErrCatalogReplaced
	}
	comparisons, err := BindForeignKeyComparison(view, child, parent, index, f)
	if err != nil {
		return err
	}
	parents, err := v.Capture(v.Domain.Ref(view.Epoch(), parent.Address()), f.Index)
	if err != nil {
		return err
	}
	key := make([]sqltype.Value, len(comparisons))
	return v.validateRows(ctx, child, parent, f, comparisons, func(row []sqltype.Value) (bool, error) {
		if err := PrepareForeignKeyChild(ctx, comparisons, row, key, v.Input); err != nil {
			return false, err
		}
		if f.Period {
			matches, err := CollectTemporalForeignKeyParents(ctx, index, comparisons, parents, key, v.Input)
			if err != nil || len(matches) == 0 {
				return false, err
			}
			periodIdx, _, ok := TemporalForeignKeyPeriodComparison(comparisons)
			if !ok {
				return false, fmt.Errorf("stuntgres: missing temporal foreign-key period comparison")
			}
			return TemporalForeignKeyCovered(ctx, comparisons, key[periodIdx], matches, v.Input)
		}
		match, _, err := FindForeignKeyParent(ctx, index, comparisons, parents, key, v.Input)
		return match.Row != 0, err
	})
}

func (v ForeignKeyScan) validateRows(ctx context.Context, child, parent *catalog.Relation, f catalog.ForeignKeyConstraint, comparisons []ForeignKeyComparison, probe func([]sqltype.Value) (bool, error)) error {
	children, err := v.Capture(v.Domain.Ref(v.View.Catalog.Epoch(), child.Address()), ids.ObjectAddress{})
	if err != nil {
		return err
	}
	return validateForeignKeyData(ctx, validateForeignKeyDataInput{
		View:                 v.View,
		Env:                  v.Env,
		Child:                child,
		Parent:               parent,
		ForeignKeyConstraint: f,
		Comparisons:          comparisons,
		Children:             children,
		Probe:                probe,
		Output:               v.Output,
	})
}

// validatePartitionForeignKey probes the union of the action-side providers,
// binding every provider against the check leaf's actual attribute layout.
func (v ForeignKeyScan) validatePartitionForeignKey(ctx context.Context, child, parent, owner *catalog.Relation, f catalog.ForeignKeyConstraint, root ids.OID) error {
	view := v.View.Catalog
	index, ok := view.Relation(f.Index)
	if !ok {
		return ids.ErrCatalogReplaced
	}
	comparisons, err := BindForeignKeyComparison(view, child, parent, index, f)
	if err != nil {
		return err
	}
	type provider struct {
		index       *catalog.Relation
		comparisons []ForeignKeyComparison
		rows        ForeignKeyRows
	}
	providers := make([]provider, 0, len(parent.Partition.Children))
	for _, action := range owner.Constraints.ForeignKeys {
		if action.ParentOID != root || action.TriggerOIDs[0] == 0 {
			continue
		}
		leaf, ok := view.Relation(action.Target)
		backing, exists := view.Relation(action.Index)
		if !ok || !exists {
			return ids.ErrCatalogReplaced
		}
		action.Attributes = f.Attributes
		physical, err := BindForeignKeyComparison(view, child, leaf, backing, action)
		if err != nil {
			return err
		}
		rows, err := v.Capture(v.Domain.Ref(view.Epoch(), leaf.Address()), backing.Address())
		if err != nil {
			return err
		}
		providers = append(providers, provider{index: backing, comparisons: physical, rows: rows})
	}
	key := make([]sqltype.Value, len(comparisons))
	return v.validateRows(ctx, child, parent, f, comparisons, func(row []sqltype.Value) (bool, error) {
		for _, physical := range providers {
			if err := PrepareForeignKeyChild(ctx, physical.comparisons, row, key, v.Input); err != nil {
				return false, err
			}
			match, _, err := FindForeignKeyParent(ctx, physical.index, physical.comparisons, physical.rows, key, v.Input)
			if err != nil || match.Row != 0 {
				return match.Row != 0, err
			}
		}
		return false, nil
	})
}
