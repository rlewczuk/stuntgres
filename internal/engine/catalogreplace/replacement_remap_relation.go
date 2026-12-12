package catalogreplace

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqltype"
)

// relocateRelation returns relation r moved to target with its
// inheritance, constraint, index, sequence and identity references moved
// through mapping. The exact immutable catalog provider certified for
// retained TEMP consumers stays as it is unless its namespace moved.
func (remap *replacementIdentityRemap) relocateRelation(
	current catalog.Read,
	a, target ids.ObjectAddress,
	r *catalog.Relation,
) (catalog.Descriptor, error) {
	mapping := remap.mapping
	if target == a && r.RelationKind == catalog.CatalogRelation && catalog.Descriptor(r) == current.State().Get(a) {
		if _, moved := mapping[r.Namespace()]; !moved {
			// Remapping unrelated imported identities must not copy
			// the exact provider certified for retained TEMP consumers.
			return r, nil
		}
	}
	n := *r
	n.ObjectAddress = target
	// Imported heap/index incarnations belong to the destination identity
	// universe, even when an import happens to retain the same object OID.
	n.StorageLocator = 0
	if destination, ok := mapping[ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: r.TableMethod}]; ok {
		n.TableMethod = destination.ObjectID
	}
	if r.Foreign != nil {
		if server, moved := mapping[r.Foreign.Server]; moved {
			foreign := *r.Foreign
			foreign.Server = server
			n.Foreign = &foreign
		}
	}
	if r.Inheritance != nil {
		n.Inheritance = table.RemapInheritance(r.Inheritance, func(address ids.ObjectAddress) ids.ObjectAddress {
			if destination, ok := mapping[address]; ok {
				return destination
			}
			return address
		}, func(origin catalog.InheritanceOrigin) ids.OID { return origin.Constraint })
	}
	table.RemapPartitionConstraintOrigins(&n, func(address ids.ObjectAddress) ids.ObjectAddress {
		if destination, ok := mapping[address]; ok {
			return destination
		}
		return address
	}, func(origin catalog.InheritanceOrigin) ids.OID { return origin.Constraint })
	if target != a {
		n.Columns = append([]catalog.Column(nil), r.Columns...)
		for i := range n.Columns {
			if n.Columns[i].OriginTable == uint32(a.ObjectID) {
				n.Columns[i].OriginTable = uint32(target.ObjectID)
			}
		}
	}
	if dest, ok := mapping[n.Namespace()]; ok {
		n.ObjectNamespace = dest
	}
	if len(r.Constraints.Unique) != 0 {
		n.Constraints.Unique = append([]catalog.UniqueConstraint(nil), r.Constraints.Unique...)
		for i := range n.Constraints.Unique {
			if dest, ok := mapping[n.Constraints.Unique[i].Index]; ok {
				n.Constraints.Unique[i].Index = dest
			}
		}
	}
	if err := table.RemapPhysicalNotNullReferences(r, &n, mapping); err != nil {
		return nil, err
	}
	if len(r.Constraints.Exclusion) != 0 {
		n.Constraints.Exclusion = append([]catalog.ExclusionConstraint(nil), r.Constraints.Exclusion...)
		for i := range n.Constraints.Exclusion {
			if dest, ok := mapping[n.Constraints.Exclusion[i].Index]; ok {
				n.Constraints.Exclusion[i].Index = dest
			}
		}
	}
	if len(r.Constraints.ForeignKeys) != 0 {
		n.Constraints.ForeignKeys = append([]catalog.ForeignKeyConstraint(nil), r.Constraints.ForeignKeys...)
		for i := range n.Constraints.ForeignKeys {
			if dest, ok := mapping[n.Constraints.ForeignKeys[i].Target]; ok {
				n.Constraints.ForeignKeys[i].Target = dest
			}
			if dest, ok := mapping[n.Constraints.ForeignKeys[i].Index]; ok {
				n.Constraints.ForeignKeys[i].Index = dest
			}
		}
	}
	if r.SQLIndex != nil {
		definition := *r.SQLIndex
		definition.Keys = append([]catalog.IndexKey(nil), r.SQLIndex.Keys...)
		for i := range definition.Keys {
			class, err := remap.relocateClass(definition.Keys[i].Class)
			if err != nil {
				return nil, err
			}
			definition.Keys[i].Class = class
		}
		if destination, ok := mapping[ids.ObjectAddress{ClassID: 2601, ObjectID: definition.MethodOID}]; ok {
			definition.MethodOID = destination.ObjectID
		}
		if parent, remapped := mapping[definition.PartitionParent]; remapped {
			definition.PartitionParent = parent
		}
		if parent, remapped := mapping[definition.Parent]; remapped {
			definition.Parent = parent
		}
		if definition.Constraint != nil {
			constraint := *definition.Constraint
			if dest, remapped := mapping[constraint.Index]; remapped {
				constraint.Index = dest
			}
			definition.Constraint = &constraint
		}
		n.SQLIndex = &definition
	}
	if r.Partition != nil {
		definition := *r.Partition
		definition.Keys = append([]catalog.PartitionKeyEntry(nil), r.Partition.Keys...)
		for i := range definition.Keys {
			class, err := remap.relocateClass(definition.Keys[i].Class)
			if err != nil {
				return nil, err
			}
			definition.Keys[i].Class = class
		}
		n.Partition = &definition
	}
	if r.Sequence != nil {
		o := *r.Sequence
		whole := o.Owned
		whole.SubID = 0
		if dest, ok := mapping[whole]; ok {
			dest.SubID = o.Owned.SubID
			o.Owned = dest
		}
		n.Sequence = &o
	}
	if len(r.ColumnMeta.Identities) != 0 {
		n.ColumnMeta.Identities = make(map[int32]catalog.ColumnIdentity, len(r.ColumnMeta.Identities))
		for attribute, identity := range r.ColumnMeta.Identities {
			if destination, ok := mapping[identity.Sequence]; ok {
				identity.Sequence = destination
			}
			n.ColumnMeta.Identities[attribute] = identity
		}
	}
	return &n, nil
}

// Reconstruct the identity without transplanting support captured in the source
// engine. The ordinary destination validation/rebuild binds its own members.
func (remap *replacementIdentityRemap) relocateClass(class sqltype.IndexClass) (sqltype.IndexClass, error) {
	if class.OID() == 0 {
		return class, nil
	}
	authority := class.IndexAuthority()
	if class.IsGiST() || authority != nil {
		address := ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: ids.OID(class.OID())}
		source, _ := remap.originals.Get(address).(*catalog.OperatorClass)
		if source.IndexAuthority() != authority {
			return sqltype.IndexClass{}, fmt.Errorf("stuntgres: inconsistent replacement index operator class capture")
		}
		if authority != nil {
			if remap.remapInstalled == nil {
				return sqltype.IndexClass{}, fmt.Errorf("stuntgres: missing replacement index operator class remapper")
			}
			// Share the same recipe memo as the class and its other declarations.
			remapped, err := remap.remapInstalled(source)
			if err != nil {
				return sqltype.IndexClass{}, err
			}
			target, ok := remapped.(*catalog.OperatorClass)
			if !ok {
				return sqltype.IndexClass{}, fmt.Errorf("stuntgres: invalid remapped index operator class authority")
			}
			authority = target.IndexAuthority()
			if authority == nil {
				return sqltype.IndexClass{}, fmt.Errorf("stuntgres: invalid remapped index operator class authority")
			}
		}
	}
	move := func(kind ids.OID, id uint32) uint32 {
		if destination, ok := remap.mapping[ids.ObjectAddress{ClassID: kind, ObjectID: ids.OID(id)}]; ok {
			return uint32(destination.ObjectID)
		}
		return id
	}
	return sqltype.NewIndexClass(sqltype.IndexClassDefinition{
		OID:     move(ids.OperatorClassCatalogID, class.OID()),
		Method:  move(2601, class.MethodOID()),
		Family:  move(ids.OperatorFamilyClassID, class.FamilyOID()),
		Input:   move(ids.TypeClassID, class.InputOID()),
		Storage: move(ids.TypeClassID, class.StorageOID()),
		Name:    class.Name, FamilyName: class.Family,
		Authority: authority,
		Hash:      class.IsHash(), GiST: class.IsGiST(), Brin: class.IsBrin(), SPGiST: class.IsSPGiST(), Bloom: class.IsBloom(), Gin: class.IsGin(),
	}), nil
}
