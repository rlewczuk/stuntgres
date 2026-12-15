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
	return stageForeignKey(h, auth, child, raw, target, supporting, false, false)
}

// StageRestoredForeignKey re-creates an inline declaration after the isolated
// Restore stage has both provider and referencing partition topologies.
// archived is admitted only by the importer for an exact, sealed definition.
func StageRestoredForeignKey(h Host, auth ddl.Authority, child *catalog.Relation, raw parser.ForeignKeyConstraint, target, supporting ids.ObjectAddress, archived bool) error {
	return stageForeignKey(h, auth, child, raw, target, supporting, child.Partition != nil, archived)
}

func stageForeignKey(h Host, auth ddl.Authority, child *catalog.Relation, raw parser.ForeignKeyConstraint, target, supporting ids.ObjectAddress, partitionedCreate, archived bool) error {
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
	if partitionedCreate {
		if !partitionForeignKeyRoot(child) || !partitionForeignKeyRoot(parent) || child.Address() == parent.Address() || !PartitionForeignKeyDeclaration(&raw) {
			return PartitionForeignKeysUnsupported()
		}
	} else if catalog.HierarchyRelation(child) || catalog.HierarchyRelation(parent) {
		return PartitionForeignKeysUnsupported()
	}
	if parent.RelationKind != catalog.TableRelation && !partitionedCreate {
		return sqlstate.New("42809", fmt.Sprintf(`referenced relation "%s" is not a table`, parent.Name()))
	}
	childTemp := view.MustNamespace(child.Namespace()).Temporary
	parentTemp := view.MustNamespace(parent.Namespace()).Temporary
	if partitionedCreate && (childTemp != (ids.SessionToken{}) || parentTemp != (ids.SessionToken{})) {
		return PartitionForeignKeysUnsupported()
	}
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
	nonTemporalImplicitPK := false
	if len(raw.Referenced) == 0 {
		for _, key := range parent.Constraints.Unique {
			if key.Primary {
				if key.WithoutOverlaps && !raw.Period {
					return sqlstate.New("42830", "foreign key uses PERIOD on the referenced table but not the referencing table")
				}
				if key.Deferrable {
					return sqlstate.New("55000", fmt.Sprintf(`cannot use a deferrable primary key for referenced table "%s"`, parent.Name()))
				}
				if raw.Period && !key.WithoutOverlaps {
					nonTemporalImplicitPK = true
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
		if raw.Period && !raw.ReferencedPeriod {
			return sqlstate.New("42830", "foreign key uses PERIOD on the referencing table but not the referenced table")
		}
		if raw.ReferencedPeriod && !raw.Period {
			return sqlstate.New("42830", "foreign key uses PERIOD on the referenced table but not the referencing table")
		}
		referenced, err = foreignKeyAttributes(parent, raw.Referenced)
		if err != nil {
			return err
		}
	}
	withPeriod := raw.Period || raw.ReferencedPeriod
	if withPeriod {
		if raw.UpdateAction != parser.ForeignKeyNoAction {
			return sqlstate.New("0A000", "unsupported ON UPDATE action for foreign key constraint using PERIOD")
		}
		if raw.DeleteAction != parser.ForeignKeyNoAction {
			return sqlstate.New("0A000", "unsupported ON DELETE action for foreign key constraint using PERIOD")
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
	if nonTemporalImplicitPK {
		d := sqlstate.New("42704", "could not identify an overlaps operator for foreign key")
		if pkIndex, ok := view.Relation(supporting); ok && pkIndex.SQLIndex != nil && len(pkIndex.SQLIndex.Keys) > 0 {
			lastKey := pkIndex.SQLIndex.Keys[len(pkIndex.SQLIndex.Keys)-1]
			d.Detail = fmt.Sprintf(`Could not translate compare type 7 for operator family "%s" of access method "%s".`, lastKey.Class.Family, pkIndex.SQLIndex.Method.String())
		}
		return d
	}
	var index *catalog.Relation
	if supporting == (ids.ObjectAddress{}) {
		index, err = foreignKeyIndex(view, parent, referenced, withPeriod)
	} else {
		var ok bool
		index, ok = view.Relation(supporting)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		var eligible bool
		eligible, err = foreignKeyIndexEligible(parent, index, referenced, withPeriod)
		if err == nil && !eligible {
			return ids.ErrCatalogReplaced
		}
	}
	if err != nil {
		return err
	}
	if !archived {
		if err := foreignKeyReferencesAllowed(h.AccessView(auth), auth, parent, referenced); err != nil {
			return err
		}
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
		Period:            withPeriod,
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
	return assignForeignKeyTriggerSlots(a, f, 0, len(f.TriggerOIDs))
}

func assignForeignKeyTriggerSlots(a ddl.Allocator, f *catalog.ForeignKeyConstraint, first, end int) error {
	if f.NotEnforced {
		return nil
	}
	for slot := first; slot < end; slot++ {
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

// StageCreateForeignKeys stages the FOREIGN KEYs of CREATE TABLE s;
// targets, when given, are the parents analysis resolved, one per
// declaration (zero for a self-reference).
func StageCreateForeignKeys(h Host, auth ddl.Authority, child *catalog.Relation, s *parser.CreateTable, targets []ids.ObjectRef) error {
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
		if err := stageForeignKey(h, auth, child, raw, target, ids.ObjectAddress{}, child.Partition != nil, false); err != nil {
			return err
		}
		if child.Partition != nil {
			keys := child.Constraints.ForeignKeys
			if err := StageExistingForeignKeyPartitions(h, child, keys[len(keys)-1]); err != nil {
				return err
			}
		}
	}
	return nil
}
