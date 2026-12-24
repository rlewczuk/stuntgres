package dml

import (
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// InsertConflictState is one command's ON CONFLICT arbitration: the bound
// clause it executes, the selected arbiters, unique-key checkpoints, the
// affected count and versions and the EXCLUDED frame.
type InsertConflictState struct {
	*analyze.InsertConflict
	Selected      []ids.ObjectAddress
	Target        *catalog.Relation
	TargetRef     ids.ObjectRef
	Catalog       *catalog.State
	Checkpoint    lock.Checkpoint
	StatementKeys lock.Checkpoint
	Affected      int
	Frame         []sqltype.Value
	// Frontier is the last row version allocated before this command ran: a
	// private row beyond it was written by this command or one nested in it.
	Frontier ids.VersionID
	// AffectedVersions maps each row version this command updated or
	// inserted to its staged slot; a second update of one is an error.
	AffectedVersions map[writeVersionIdentity]int
}

// NewInsertConflictState starts the arbitration state of one command over c,
// or returns nil without a clause. frontier is the storage's version frontier
// before the command evaluates anything.
func NewInsertConflictState(c *analyze.InsertConflict, frontier uint64) *InsertConflictState {
	if c == nil {
		return nil
	}
	return &InsertConflictState{InsertConflict: c, Frontier: ids.VersionID(frontier)}
}

func (c *InsertConflictState) SelectArbiters(ctx *exec.Context, parent *catalog.Relation, view catalog.Read) error {
	c.Selected = c.Selected[:0]
	c.Target = parent
	c.TargetRef = ids.ObjectRef{}
	if owner := view.CatalogOwner(); owner != nil && owner.Domain != nil {
		var epoch ids.CatalogEpoch
		if state := view.State(); state != nil {
			epoch = state.Epoch()
		}
		c.TargetRef = owner.Domain.Ref(epoch, parent.Address())
	}
	if c.Constraint != (ids.ObjectAddress{}) && c.NamedIndex == (ids.ObjectAddress{}) {
		return sqlstate.New("42809", "constraint in ON CONFLICT clause has no associated index")
	}
	for _, index := range view.Indexes() {
		if index.SQLIndex == nil {
			continue
		}
		def := index.SQLIndex
		if def.Parent != parent.Address() || !def.Live || !def.Ready || (!def.Unique && !def.IsExclusion()) {
			continue
		}
		if c.Constraint != (ids.ObjectAddress{}) {
			if index.Address() == c.NamedIndex {
				if c.Update != nil && def.HasExclusion() {
					return sqlstate.New("42809", "ON CONFLICT DO UPDATE not supported with exclusion constraints")
				}
				c.Selected = append(c.Selected, index.Address())
			}
			continue
		}
		if len(c.Keys) == 0 {
			c.Selected = append(c.Selected, index.Address())
			continue
		}
		if !def.Unique || def.HasExclusion() {
			continue
		}
		if !def.Valid {
			continue
		}
		matches, err := c.Matches(parent, def)
		if err != nil {
			return err
		}
		if !matches {
			continue
		}
		var predicate expr.Expr
		if def.Predicate != nil {
			predicate = def.Predicate.Definition
		}
		implied, err := conflictPredicateImpliedBy(ctx, c.Predicate, predicate)
		if err != nil {
			return err
		}
		if implied {
			c.Selected = append(c.Selected, index.Address())
		}
	}
	if (len(c.Keys) != 0 || c.Constraint != (ids.ObjectAddress{})) && len(c.Selected) == 0 {
		return sqlstate.New("42P10", "there is no unique or exclusion constraint matching the ON CONFLICT specification")
	}
	c.Catalog = view.State()
	return nil
}

func (c *InsertConflictState) Matches(parent *catalog.Relation, idx *catalog.IndexDefinition) (bool, error) {
	// Both directions compare sets, not key order/multiplicity. Decorations
	// restrict a matching key occurrence without changing the expression set.
	for _, target := range c.Keys {
		found := false
		for _, key := range idx.Keys {
			attribute, expression, err := index.CatalogKey(parent, key)
			if err != nil {
				return false, err
			}
			if target.Attribute != attribute || !analyze.SameGroupExpression(target.Expression, expression) {
				continue
			}
			usage, err := index.KeyUsage(parent, key)
			if err != nil {
				return false, err
			}
			if target.Collation != 0 && target.Collation != usage.Collation.ID {
				continue
			}
			if target.Class.Name != "" && !target.Class.SameInferenceIdentity(key.Class) {
				continue
			}
			found = true
			break
		}
		if !found {
			return false, nil
		}
	}
	for _, key := range idx.Keys {
		attribute, expression, err := index.CatalogKey(parent, key)
		if err != nil {
			return false, err
		}
		found := false
		for _, target := range c.Keys {
			if target.Attribute == attribute && analyze.SameGroupExpression(target.Expression, expression) {
				found = true
				break
			}
		}
		if !found {
			return false, nil
		}
	}
	return true, nil
}

func BindingForConflict(ref ids.ObjectRef, parent *catalog.Relation, action *InsertConflictState) analyze.Binding {
	return analyze.Binding{
		Ref:          ref,
		Relation:     parent,
		Targets:      action.Targets,
		Insert:       analyze.InsertBinding{Conflict: action.InsertConflict},
		QuerySources: action.Sources,
		Returning:    action.Returning,
	}
}

// TargetIn resolves the named arbitration target in view by its captured
// address. A missing target is a catalog replacement, never a silent fallback
// to the routed leaf.
func (c *InsertConflictState) TargetIn(view catalog.Read) (*catalog.Relation, error) {
	if c.Target == nil {
		return nil, ids.ErrCatalogReplaced
	}
	target, ok := view.Relation(c.Target.Address())
	if !ok {
		return nil, ids.ErrCatalogReplaced
	}
	return target, nil
}

// TargetBinding is the authority binding of the named target in view. It
// keeps the TargetRef captured by arbiter selection: a view of another
// catalog domain or epoch fails with ids.ErrCatalogReplaced.
func (c *InsertConflictState) TargetBinding(view catalog.Read) (analyze.Binding, error) {
	target, err := c.TargetIn(view)
	if err != nil {
		return analyze.Binding{}, err
	}
	if owner := view.CatalogOwner(); owner != nil && owner.Domain != nil {
		var epoch ids.CatalogEpoch
		if state := view.State(); state != nil {
			epoch = state.Epoch()
		}
		if c.TargetRef.Domain() != owner.Domain || c.TargetRef.Epoch != epoch {
			return analyze.Binding{}, ids.ErrCatalogReplaced
		}
	}
	return BindingForConflict(c.TargetRef, target, c), nil
}

// ReselectArbiters re-runs arbitration selection against the current named
// target after a catalog change.
func (c *InsertConflictState) ReselectArbiters(ctx *exec.Context, view catalog.Read) error {
	target, err := c.TargetIn(view)
	if err != nil {
		return err
	}
	return c.SelectArbiters(ctx, target, view)
}

// Arbitrates reports whether leaf index idx is an arbiter for this clause in
// view. Targetless DO NOTHING accepts every leaf unique/exclusion index;
// otherwise idx or one of its PartitionParent ancestors must be selected.
func (c *InsertConflictState) Arbitrates(idx *catalog.Relation, view catalog.Read) (bool, error) {
	if len(c.Keys) == 0 && c.Constraint == (ids.ObjectAddress{}) {
		return true, nil
	}
	if slices.Contains(c.Selected, idx.Address()) {
		return true, nil
	}
	if idx.SQLIndex == nil {
		return false, nil
	}
	for parent := idx.SQLIndex.PartitionParent; parent != (ids.ObjectAddress{}); {
		if slices.Contains(c.Selected, parent) {
			return true, nil
		}
		ancestor, ok := view.Relation(parent)
		if !ok || ancestor.SQLIndex == nil {
			return false, ids.ErrCatalogReplaced
		}
		parent = ancestor.SQLIndex.PartitionParent
	}
	return false, nil
}

// AffectedSlot is the staged slot of an affected row version.
func (c *InsertConflictState) AffectedSlot(row storage.RowVersion) (int, bool) {
	slot, ok := c.AffectedVersions[writeIdentity(row)]
	return slot, ok
}

func (c *InsertConflictState) MarkAffected(row storage.RowVersion, slot int) {
	if c.AffectedVersions == nil {
		c.AffectedVersions = make(map[writeVersionIdentity]int)
	}
	c.AffectedVersions[writeIdentity(row)] = slot
	c.Affected++
}

// OwnCommand reports whether this command, or one nested in it, wrote the
// private row. Rows of earlier commands of the transaction may be updated.
func (c *InsertConflictState) OwnCommand(row storage.RowVersion) bool {
	return row.Born == 0 && !row.ForcedFrozen && row.Version > c.Frontier
}

func ConflictUpdateCardinalityError() error {
	d := sqlstate.New("21000", "ON CONFLICT DO UPDATE command cannot affect row a second time")
	d.Hint = "Ensure that no rows proposed for insertion within the same command have duplicate constrained values."
	return d
}
