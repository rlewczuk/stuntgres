package table

import (
	"fmt"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// StageForeignKey stages one FOREIGN KEY of child; a zero target resolves
// raw's, a zero supporting index looks one up.
func StageForeignKey(h Host, auth ddl.Authority, child *catalog.Relation, raw parser.ForeignKeyConstraint, target, supporting ids.ObjectAddress) error {
	view := h.StageRead()
	auth = h.Recapture(auth, view)
	ref := view.CatalogOwner().Domain.Ref(view.Epoch(), target)
	var err error
	if target == (ids.ObjectAddress{}) {
		ref, err = h.ResolveReference(auth, raw.Target)
		if err != nil {
			return err
		}
	}
	parent, ok := view.Relation(ref.Address)
	if !ok {
		return fmt.Errorf("stuntgres: missing foreign-key parent")
	}
	if catalog.HierarchyRelation(child) || catalog.HierarchyRelation(parent) {
		return sqlstate.New("0A000", "foreign keys involving partition hierarchies are unsupported")
	}
	if parent.RelationKind != catalog.TableRelation {
		return sqlstate.New("42809", fmt.Sprintf(`referenced relation "%s" is not a table`, parent.Name()))
	}
	childTemp := view.MustNamespace(child.Namespace()).Temporary
	parentTemp := view.MustNamespace(parent.Namespace()).Temporary
	if childTemp != (ids.SessionToken{}) && parentTemp == (ids.SessionToken{}) {
		return sqlstate.New("42P16", "constraints on temporary tables may reference only temporary tables")
	}
	childPersistence, parentPersistence := EffectivePersistence(view, child), EffectivePersistence(view, parent)
	if childPersistence == "logged" && parentPersistence != "logged" {
		return sqlstate.New("42P16", "constraints on permanent tables may reference only permanent tables")
	}
	if childPersistence == "unlogged" && parentPersistence == "temporary" {
		return sqlstate.New("42P16", "constraints on unlogged tables may reference only permanent or unlogged tables")
	}
	if childTemp != parentTemp {
		return ids.ErrCatalogReplaced
	}
	local, err := foreignKeyAttributes(child, raw.Columns)
	if err != nil {
		return err
	}
	deleteAttributes, err := foreignKeyAttributes(child, raw.DeleteColumns)
	if err != nil {
		return err
	}
	normalized := deleteAttributes[:0]
	for i, a := range deleteAttributes {
		if !slices.Contains(local, a) {
			return sqlstate.New("42P10", fmt.Sprintf(`column "%s" referenced in ON DELETE SET action must be part of foreign key`, raw.DeleteColumns[i].Text))
		}
		if !slices.Contains(normalized, a) {
			normalized = append(normalized, a)
		}
	}
	deleteAttributes = normalized
	for _, a := range local {
		if _, generated := child.ColumnMeta.Generations[a]; !generated {
			continue
		}
		if raw.UpdateAction == parser.ForeignKeyCascade || raw.UpdateAction == parser.ForeignKeySetNull || raw.UpdateAction == parser.ForeignKeySetDefault {
			return sqlstate.New("42601", "invalid ON UPDATE action for foreign key constraint containing generated column")
		}
		if raw.DeleteAction == parser.ForeignKeySetNull || raw.DeleteAction == parser.ForeignKeySetDefault {
			return sqlstate.New("42601", "invalid ON DELETE action for foreign key constraint containing generated column")
		}
	}
	var referenced []int32
	if len(raw.Referenced) == 0 {
		for _, key := range parent.Constraints.Unique {
			if key.Primary {
				if key.Deferrable {
					return sqlstate.New("55000", fmt.Sprintf(`cannot use a deferrable primary key for referenced table "%s"`, parent.Name()))
				}
				referenced = slices.Clone(key.Attributes)
				if supporting == (ids.ObjectAddress{}) {
					supporting = key.Index
				}
				break
			}
		}
		if referenced == nil {
			return sqlstate.New("42704", fmt.Sprintf(`there is no primary key for referenced table "%s"`, parent.Name()))
		}
	} else {
		referenced, err = foreignKeyAttributes(parent, raw.Referenced)
		if err != nil {
			return err
		}
	}
	if len(local) != len(referenced) {
		return sqlstate.New("42830", "number of referencing and referenced columns for foreign key disagree")
	}
	for i, a := range referenced {
		if slices.Contains(referenced[:i], a) {
			return sqlstate.New("42830", "foreign key referenced-columns list must not contain duplicates")
		}
	}
	var index *catalog.Relation
	if supporting == (ids.ObjectAddress{}) {
		index, err = foreignKeyIndex(view, parent, referenced)
	} else {
		var ok bool
		index, ok = view.Relation(supporting)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		var eligible bool
		eligible, err = foreignKeyIndexEligible(parent, index, referenced)
		if err == nil && !eligible {
			return ids.ErrCatalogReplaced
		}
	}
	if err != nil {
		return err
	}
	if err := foreignKeyReferencesAllowed(h.AccessView(auth), auth, parent, referenced); err != nil {
		return err
	}
	name := raw.Name.Text
	if name == "" {
		name = ForeignKeyConstraintName(child, raw, catalog.ConstraintNames(view, child.Namespace(), child))
	}
	if catalog.RelationConstraintNameExists(child, name) {
		return sqlstate.New("42710", fmt.Sprintf(`constraint "%s" for relation "%s" already exists`, name, child.Name()))
	}
	f := catalog.ForeignKeyConstraint{
		Name:              name,
		Attributes:        local,
		Target:            parent.Address(),
		Referenced:        referenced,
		Index:             index.Address(),
		Full:              raw.Full,
		UpdateAction:      raw.UpdateAction,
		DeleteAction:      raw.DeleteAction,
		DeleteAttributes:  deleteAttributes,
		NotValid:          raw.NotValid || raw.NotEnforced,
		NotEnforced:       raw.NotEnforced,
		Deferrable:        raw.Deferrable,
		InitiallyDeferred: raw.InitiallyDeferred,
	}
	if _, err := BindForeignKeyComparison(view, child, parent, index, f); err != nil {
		return err
	}
	f.OID, err = h.AllocateOID()
	if err != nil {
		return err
	}
	if err := assignForeignKeyTriggerOIDs(h, &f); err != nil {
		return err
	}
	child.Constraints.ForeignKeys = append(child.Constraints.ForeignKeys, f)
	h.Stage().UpdateDescriptor(child)
	return nil
}

// assignForeignKeyTriggerOIDs allocates persistent logical implementation
// identities with the constraint, never during catalog projection or DROP.
func assignForeignKeyTriggerOIDs(a ddl.Allocator, f *catalog.ForeignKeyConstraint) error {
	if f.NotEnforced {
		return nil
	}
	for slot := range f.TriggerOIDs {
		if f.TriggerOIDs[slot] != 0 {
			continue
		}
		oid, err := a.AllocateOID()
		if err != nil {
			return err
		}
		f.TriggerOIDs[slot] = oid
		f.TriggerModes[slot] = catalog.TriggerOrigin
	}
	return nil
}

// stageCreateForeignKeys stages the FOREIGN KEYs of CREATE TABLE s;
// targets, when given, are the parents analysis resolved, one per
// declaration (zero for a self-reference).
func stageCreateForeignKeys(h Host, auth ddl.Authority, child *catalog.Relation, s *parser.CreateTable, targets []ids.ObjectRef) error {
	declarations := ForeignKeyDeclarations(s)
	if len(targets) != 0 && len(targets) != len(declarations) {
		return fmt.Errorf("stuntgres: invalid foreign-key creation authority")
	}
	for i, raw := range declarations {
		var target ids.ObjectAddress
		if len(targets) != 0 {
			auth = h.Recapture(auth, h.StageRead())
			current, err := h.ResolveReference(auth, raw.Target)
			if err != nil {
				return err
			}
			captured := targets[i]
			if captured == (ids.ObjectRef{}) {
				if current.Address != child.Address() {
					return ids.ErrCatalogReplaced
				}
			} else if current != captured {
				return ids.ErrCatalogReplaced
			}
			target = current.Address
		}
		if err := StageForeignKey(h, auth, child, raw, target, ids.ObjectAddress{}); err != nil {
			return err
		}
	}
	return nil
}
