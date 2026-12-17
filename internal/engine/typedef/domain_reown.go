package typedef

import (
	"fmt"
	"iter"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Importing mints destination composite codecs unless exact live destination
// TEMP generations were retained. Visiting children first rebuilds dependents;
// ordinary staged evolution remains copy-on-change. Retained evidence comes
// directly from catalogreplace.RetainTemporaryBuiltinTypes, never from OIDs alone.
func ReownDomainTypes(
	next *catalog.State,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	importing bool,
	rangeOrdering func(sqltype.RangeDefinition) (sqltype.RangeDefinition, error),
	retained map[sqltype.ID]*sqltype.Descriptor,
) (bool, error) {
	roots := next.Descriptors()
	if !importing && len(mapping) == 0 {
		seededTypeChanged := false
		for a, d := range next.UnseededDescriptors() {
			if _, ok := d.(*catalog.Type); ok && next.SeedMayReference(a) {
				seededTypeChanged = true
				break
			}
		}
		if !seededTypeChanged {
			roots = next.UnseededDescriptors()
		}
	}
	return reownDomainTypes(next, mapping, importing, rangeOrdering, retained, roots)
}

// domainReowner is one reownDomainTypes call: the catalog state whose type descriptors it
// rebinds, the identity mapping, and which types are visited, on the current path and changed.
type domainReowner struct {
	next          *catalog.State
	mapping       map[ids.ObjectAddress]ids.ObjectAddress
	importing     bool
	rangeOrdering func(sqltype.RangeDefinition) (sqltype.RangeDefinition, error)
	retained      map[sqltype.ID]*sqltype.Descriptor
	visited       map[ids.ObjectAddress]bool
	active        map[ids.ObjectAddress]bool
	changed       bool
	collation     CollationRemapper
}

func reownDomainTypes(
	next *catalog.State,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	importing bool,
	rangeOrdering func(sqltype.RangeDefinition) (sqltype.RangeDefinition, error),
	retained map[sqltype.ID]*sqltype.Descriptor,
	roots iter.Seq2[ids.ObjectAddress, catalog.Descriptor],
) (bool, error) {
	visited := make(map[ids.ObjectAddress]bool)
	active := make(map[ids.ObjectAddress]bool)
	collation := RemappedCollationCapabilities(next, mapping)
	w := domainReowner{
		next:          next,
		mapping:       mapping,
		importing:     importing,
		rangeOrdering: rangeOrdering,
		retained:      retained,
		visited:       visited,
		active:        active,
		collation:     collation,
	}
	for address, d := range roots {
		if t, ok := d.(*catalog.Type); ok && (t.SQLType.IsDomain() || t.SQLType.IsUserDefined() || t.SQLType.IsArray() || t.OwningRelation != (ids.ObjectAddress{})) {
			if err := w.visit(address); err != nil {
				return false, err
			}
		}
	}
	return w.changed, nil
}

// visit reowns the type at address after the types it is built from, once per call.
func (w *domainReowner) visit(address ids.ObjectAddress) error {
	if w.visited[address] {
		return nil
	}
	if w.active[address] {
		return fmt.Errorf("stuntgres: cyclic domain base")
	}
	d, ok := w.next.Type(address)
	if !ok {
		return fmt.Errorf("stuntgres: missing domain base")
	}
	if d.SQLType.Usage().CatalogNullUsage() && (d.SQLType.ID() == sqltype.PgStatistic || d.SQLType.ID() == sqltype.PgStatisticArray) {
		return w.reownStatisticPair(address, d)
	}
	if d.SQLType.IsMultirange() && d.SQLType.IsUserDefined() {
		return w.visit(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.SQLType.RangeType().ID())})
	}
	if definition, ok := d.SQLType.RangeDefinition(); ok {
		return w.reownRangeFamily(address, d, definition)
	}
	if d.SQLType.IsInstalledScalar() {
		return w.reownExtensionScalar(address, d)
	}
	if d.SQLType.IsEnum() {
		return w.reownEnum(address, d)
	}
	if d.SQLType.IsBuiltin() && d.SQLType.IsArray() && d.SQLType.Element().IsBuiltin() && d.SQLType.Element().IsComposite() {
		// The row owns completion of both builtin descriptors. In particular,
		// companion-first traversal must not overwrite it with a user array.
		return w.visit(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.SQLType.Element().ID())})
	}
	if d.SQLType.IsComposite() {
		return w.reownComposite(address, d)
	}
	if d.OwningRelation != (ids.ObjectAddress{}) && !d.SQLType.IsArray() {
		return w.reownRelationRowType(address, d)
	}
	if !d.SQLType.IsDomain() && !d.SQLType.IsArray() {
		w.visited[address] = true
		return nil
	}
	return w.reownDomainOrArray(address, d)
}

// reownStatisticPair rebinds the fixed catalog statistic row type and its array to the
// reowned member types; their identities cannot be remapped.
func (w *domainReowner) reownStatisticPair(address ids.ObjectAddress, d *catalog.Type) error {
	// These fixed builtin descriptions are restricted catalog results,
	// not user composites with a backing relation to reconstruct.
	if destination, ok := w.mapping[address]; ok && destination != address {
		return fmt.Errorf("stuntgres: catalog statistic type identity cannot be remapped")
	}
	if destination, ok := w.mapping[d.Namespace()]; ok && destination != d.Namespace() {
		return fmt.Errorf("stuntgres: catalog statistic type namespace cannot be remapped")
	}
	if d.SQLType.IsArray() {
		return w.visit(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 10029})
	}
	w.active[address] = true
	var usages [31]sqltype.Usage
	for i := range d.SQLType.CompositeLen() {
		member := d.SQLType.CompositeMember(i)
		child := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(member.Usage.Type.ID())}
		if err := w.visit(child); err != nil {
			return err
		}
		usages[i] = w.next.MustType(child).SQLType.Usage()
	}
	arrayAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 10028}
	array, ok := w.next.Type(arrayAddress)
	if !ok {
		return fmt.Errorf("stuntgres: missing catalog statistic array description")
	}
	rowType, arrayType, err := sqltype.RebindStatisticDescriptors(d.SQLType, array.SQLType, usages[:])
	if err != nil {
		return err
	}
	if rowType != d.SQLType {
		rowCopy, arrayCopy := *d, *array
		rowCopy.SQLType, arrayCopy.SQLType = rowType, arrayType
		w.next.SetDescriptor(address, &rowCopy)
		w.next.SetDescriptor(arrayAddress, &arrayCopy)
		w.changed = true
	}
	delete(w.active, address)
	w.visited[arrayAddress] = true
	w.visited[address] = true
	return nil
}

// reownRangeFamily rebuilds a range type and its multirange when the subtype, the support
// functions, an identity or a qualified name changed, or when importing.
func (w *domainReowner) reownRangeFamily(address ids.ObjectAddress, d *catalog.Type, definition sqltype.RangeDefinition) error {
	w.active[address] = true
	subtypeAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(definition.Subtype.Type.ID())}
	if err := w.visit(subtypeAddress); err != nil {
		return err
	}
	definition.Subtype.Type = w.next.MustType(subtypeAddress).SQLType
	if w.collation != nil {
		var err error
		definition.Subtype.Collation, err = w.collation(definition.Subtype.Collation)
		if err != nil {
			return err
		}
	}
	if w.rangeOrdering == nil {
		return fmt.Errorf("stuntgres: missing range support rebinder")
	}
	var err error
	definition, err = w.rangeOrdering(definition)
	if err != nil {
		return err
	}
	multiAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.SQLType.MultirangeType().ID())}
	multi, ok := w.next.Type(multiAddress)
	if !ok {
		return fmt.Errorf("stuntgres: missing multirange import identity")
	}
	destination := func(a ids.ObjectAddress) ids.ObjectAddress {
		if to, ok := w.mapping[a]; ok {
			return to
		}
		return a
	}
	qualified := func(t *catalog.Type) string {
		return catalog.DependencyIdentifier(w.next.Get(t.Namespace()).Name()) + "." + catalog.DependencyIdentifier(t.Name())
	}
	oldDefinition, _ := d.SQLType.RangeDefinition()
	if w.importing ||
		definition != oldDefinition ||
		destination(address) != address ||
		destination(multiAddress) != multiAddress ||
		qualified(d) != d.SQLType.SQLName() ||
		qualified(multi) != multi.SQLType.SQLName() {
		boolean := w.next.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(sqltype.Bool)}).SQLType
		r, m, err := sqltype.NewRangeFamily(
			sqltype.ID(destination(address).ObjectID),
			d.Name(),
			qualified(d),
			sqltype.ID(destination(multiAddress).ObjectID),
			multi.Name(),
			qualified(multi),
			definition,
			boolean,
		)
		if err != nil {
			return err
		}
		for _, member := range []struct {
			old *catalog.Type
			typ *sqltype.Descriptor
		}{{d, r}, {multi, m}} {
			copy := *member.old
			copy.SQLType = member.typ
			copy.ObjectNamespace = destination(member.old.Namespace())
			copy.Array = sqltype.ID(destination(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(member.old.Array)}).ObjectID)
			w.next.SetDescriptor(member.old.Address(), &copy)
			if w.importing {
				if w.next.ScalarImports() == nil {
					w.next.SetScalarImports(make(map[*sqltype.Descriptor]*sqltype.Descriptor))
				}
				w.next.SetScalarImport(member.old.SQLType, member.typ)
			}
		}
		w.changed = true
	}
	delete(w.active, address)
	w.visited[address], w.visited[multiAddress] = true, true
	return nil
}

// reownExtensionScalar rebuilds a stock extension's scalar type under its remapped identity,
// namespace, extension and array.
func (w *domainReowner) reownExtensionScalar(address ids.ObjectAddress, d *catalog.Type) error {
	target, namespace, extension := address, d.Namespace(), d.Extension
	if to, ok := w.mapping[address]; ok {
		target = to
	}
	if to, ok := w.mapping[namespace]; ok {
		namespace = to
	}
	if to, ok := w.mapping[extension]; ok {
		extension = to
	}
	ns, ok := w.next.Find(d.Namespace())
	if !ok {
		return fmt.Errorf("stuntgres: missing query_int namespace")
	}
	declaration := catalog.DependencyIdentifier(ns.Name()) + "." + catalog.DependencyIdentifier(d.Name())
	associated := d.Array
	if to, ok := w.mapping[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(associated)}]; ok {
		associated = sqltype.ID(to.ObjectID)
	}
	if target != address || namespace != d.Namespace() || extension != d.Extension || associated != d.Array || declaration != d.SQLType.SQLName() {
		typ := d.SQLType
		if !(w.retained[typ.ID()] == typ && typ.ID() == sqltype.ID(target.ObjectID) && typ.Name() == d.Name() && typ.SQLName() == declaration) {
			var err error
			typ, err = d.SQLType.WithIdentity(sqltype.ID(target.ObjectID), d.Name(), declaration)
			if err != nil {
				return err
			}
		}
		copy := *d
		copy.SQLType, copy.ObjectNamespace, copy.Extension, copy.Array = typ, namespace, extension, associated
		w.next.SetDescriptor(address, &copy)
		w.changed = true
	}
	w.visited[address] = true
	return nil
}

// reownEnum rebuilds an enum type under its remapped identity, namespace and array.
func (w *domainReowner) reownEnum(address ids.ObjectAddress, d *catalog.Type) error {
	target, namespace := address, d.Namespace()
	if destination, ok := w.mapping[address]; ok {
		target = destination
	}
	if destination, ok := w.mapping[namespace]; ok {
		namespace = destination
	}
	ns, ok := w.next.Find(d.Namespace())
	if !ok {
		return fmt.Errorf("stuntgres: missing enum namespace")
	}
	declaration := catalog.DependencyIdentifier(ns.Name()) + "." + catalog.DependencyIdentifier(d.Name())
	associated := d.Array
	if destination, ok := w.mapping[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(associated)}]; ok {
		associated = sqltype.ID(destination.ObjectID)
	}
	if target != address || namespace != d.Namespace() || declaration != d.SQLType.SQLName() || associated != d.Array {
		typ, err := sqltype.EnumWithMembers(sqltype.ID(target.ObjectID), d.Name(), declaration, d.SQLType.EnumMembers())
		if err != nil {
			return err
		}
		copy := *d
		copy.SQLType, copy.ObjectNamespace = typ, namespace
		copy.Array = associated
		w.next.SetDescriptor(address, &copy)
		w.changed = true
	}
	w.visited[address] = true
	return nil
}

// reownComposite rebuilds a composite type from its backing relation's reowned column types,
// or validates a retained builtin composite pair.
func (w *domainReowner) reownComposite(address ids.ObjectAddress, d *catalog.Type) error {
	w.active[address] = true
	relation, ok := w.next.Relation(d.OwningRelation)
	if !ok {
		return fmt.Errorf("stuntgres: missing composite backing relation")
	}
	originalNamespace := d.ObjectNamespace
	if d.SQLType.IsBuiltin() {
		originalNamespace = d.Namespace()
	}
	identity, namespace, owner := address, originalNamespace, d.OwningRelation
	if to, ok := w.mapping[identity]; ok {
		identity = to
	}
	if to, ok := w.mapping[namespace]; ok {
		namespace = to
	}
	if to, ok := w.mapping[owner]; ok {
		owner = to
	}
	associated := d.Array
	if to, ok := w.mapping[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(associated)}]; ok {
		associated = sqltype.ID(to.ObjectID)
	}
	ns := w.next.Get(originalNamespace)
	if ns == nil {
		return fmt.Errorf("stuntgres: missing composite namespace")
	}
	declaration := d.SQLType.SQLName()
	var builtinArray *catalog.Type
	retainedPair := false
	if d.SQLType.IsBuiltin() {
		arrayAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.Array)}
		if identity != address || namespace != originalNamespace || associated != d.Array {
			return fmt.Errorf("stuntgres: builtin composite identity cannot be remapped")
		}
		if to, ok := w.mapping[arrayAddress]; ok && to != arrayAddress {
			return fmt.Errorf("stuntgres: builtin composite array identity cannot be remapped")
		}
		builtinArray, ok = w.next.Type(arrayAddress)
		if !ok || !builtinArray.SQLType.IsBuiltin() || builtinArray.SQLType.Element() != d.SQLType ||
			d.SQLType.AssociatedArray() != d.Array || builtinArray.Namespace() != originalNamespace ||
			builtinArray.OwningRelation != d.OwningRelation || builtinArray.Owner != d.Owner ||
			relation.RowType != d.SQLType.ID() || relation.Namespace() != originalNamespace || relation.Name() != d.Name() || relation.Owner != d.Owner {
			return fmt.Errorf("stuntgres: invalid builtin composite catalog pair")
		}
		if w.retained[d.SQLType.ID()] != nil || w.retained[builtinArray.SQLType.ID()] != nil {
			if w.retained[d.SQLType.ID()] != d.SQLType || w.retained[builtinArray.SQLType.ID()] != builtinArray.SQLType {
				return fmt.Errorf("stuntgres: incomplete retained builtin composite pair")
			}
			if err := validateRetainedBuiltinTypes(w.next, w.mapping, w.retained); err != nil {
				return err
			}
			retainedPair = true
		}
	} else {
		declaration = catalog.DependencyIdentifier(ns.Name()) + "." + catalog.DependencyIdentifier(relation.Name())
	}
	if retainedPair && d.SQLType.CompositeLen() != len(relation.Columns) {
		return fmt.Errorf("stuntgres: incompatible retained builtin composite shape")
	}
	rebuild := w.importing && !retainedPair ||
		identity != address ||
		namespace != originalNamespace ||
		owner != d.OwningRelation ||
		associated != d.Array ||
		declaration != d.SQLType.SQLName() ||
		d.SQLType.CompositeLen() != len(relation.Columns)
	var members []sqltype.CompositeMember
	for i, c := range relation.Columns {
		child := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(c.Usage.Type.ID())}
		if err := w.visit(child); err != nil {
			return err
		}
		usage := c.Usage
		usage.Type = w.next.MustType(child).SQLType
		if w.collation != nil {
			mapped, err := w.collation(usage.Collation)
			if err != nil {
				return err
			}
			usage.Collation = mapped
		}
		member := sqltype.CompositeMember{Attribute: relation.Attributes[i], Name: c.Name, Usage: usage}
		if retainedPair && d.SQLType.CompositeMember(i) != member {
			return fmt.Errorf("stuntgres: incompatible retained builtin composite member")
		}
		if !rebuild && d.SQLType.CompositeMember(i) != member {
			rebuild = true
		}
		if rebuild && !retainedPair && members == nil {
			members = CompositeMembers(relation)
			for j := range i {
				members[j].Usage.Type = w.next.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(members[j].Usage.Type.ID())}).SQLType
				if w.collation != nil {
					mapped, err := w.collation(members[j].Usage.Collation)
					if err != nil {
						return err
					}
					members[j].Usage.Collation = mapped
				}
			}
		}
		if members != nil {
			members[i] = member
		}
	}
	if rebuild {
		if members == nil && !retainedPair {
			members = CompositeMembers(relation)
		}
		copy := *d
		if builtinArray != nil {
			typ, companion := d.SQLType, builtinArray.SQLType
			if !retainedPair {
				var err error
				typ, companion, err = sqltype.CompleteBuiltinComposite(d.SQLType, builtinArray.SQLType, members)
				if err != nil {
					return err
				}
			}
			arrayCopy := *builtinArray
			copy.SQLType, copy.OwningRelation = typ, owner
			arrayCopy.SQLType, arrayCopy.OwningRelation = companion, owner
			w.next.SetDescriptor(arrayCopy.Address(), &arrayCopy)
		} else {
			typ, err := sqltype.Composite(sqltype.ID(identity.ObjectID), relation.Name(), declaration, associated, members)
			if err != nil {
				return err
			}
			copy.SQLType, copy.ObjectNamespace, copy.OwningRelation, copy.Array = typ, namespace, owner, associated
		}
		w.next.SetDescriptor(address, &copy)
		w.changed = true
	}
	if builtinArray != nil {
		w.visited[builtinArray.Address()] = true
	}
	delete(w.active, address)
	w.visited[address] = true
	return nil
}

// reownRelationRowType rebinds the lookup-only row type of a relation to its remapped
// identity, namespace, relation and array.
func (w *domainReowner) reownRelationRowType(address ids.ObjectAddress, d *catalog.Type) error {
	target, namespace, relation := address, d.Namespace(), d.OwningRelation
	if to, ok := w.mapping[address]; ok {
		target = to
	}
	if to, ok := w.mapping[namespace]; ok {
		namespace = to
	}
	if to, ok := w.mapping[relation]; ok {
		relation = to
	}
	associated := d.Array
	if to, ok := w.mapping[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(associated)}]; ok {
		associated = sqltype.ID(to.ObjectID)
	}
	if target != address || namespace != d.Namespace() || relation != d.OwningRelation || associated != d.Array {
		copy := *d
		copy.SQLType = sqltype.LookupOnly(sqltype.ID(target.ObjectID), d.Name(), associated)
		copy.ObjectNamespace, copy.OwningRelation, copy.Array = namespace, relation, associated
		w.next.SetDescriptor(address, &copy)
		w.changed = true
	}
	w.visited[address] = true
	return nil
}

// reownDomainOrArray rebuilds a domain or an array type over its reowned base or element type.
func (w *domainReowner) reownDomainOrArray(address ids.ObjectAddress, d *catalog.Type) error {
	w.active[address] = true
	base := d.SQLType.DomainBase()
	if d.SQLType.IsArray() {
		base = d.SQLType.Element().Usage()
	}
	baseAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Type.ID())}
	if err := w.visit(baseAddress); err != nil {
		return err
	}
	base.Type = w.next.MustType(baseAddress).SQLType
	collationChanged := false
	if w.collation != nil {
		mapped, err := w.collation(base.Collation)
		if err != nil {
			return err
		}
		collationChanged = mapped != base.Collation
		base.Collation = mapped
	}
	target := address
	if destination, ok := w.mapping[address]; ok {
		target = destination
	}
	namespace := d.Namespace()
	if destination, ok := w.mapping[namespace]; ok {
		namespace = destination
	}
	ns, ok := w.next.Find(d.Namespace())
	if !ok {
		return fmt.Errorf("stuntgres: missing domain namespace")
	}
	declaration := catalog.DependencyIdentifier(ns.Name()) + "." + catalog.DependencyIdentifier(d.Name())
	if d.SQLType.IsDomain() && d.SQLType.IsBuiltin() && !d.SQLType.Concrete() {
		// Seeded domains carry builtin lookup provenance, not a stored
		// declaration. User lookup-only domains still use their current name.
		declaration = d.SQLType.SQLName()
	}
	previous := d.SQLType.DomainBase().Type
	if d.SQLType.IsArray() {
		previous = d.SQLType.Element()
	}
	associated := d.Array
	if destination, ok := w.mapping[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(associated)}]; ok {
		associated = sqltype.ID(destination.ObjectID)
	}
	if collationChanged ||
		base.Type != previous ||
		target != address ||
		namespace != d.Namespace() ||
		d.SQLType.IsDomain() && declaration != d.SQLType.SQLName() ||
		associated != d.Array {
		var typ *sqltype.Descriptor
		var err error
		if d.SQLType.IsCatalogVector() {
			if target != address || namespace != d.Namespace() || associated != d.Array {
				return fmt.Errorf("stuntgres: builtin vector identity cannot be remapped")
			}
			typ, err = d.SQLType.RebindCatalogVector(base.Type)
		} else if d.SQLType.IsArray() {
			if !d.SQLType.Concrete() {
				typ = sqltype.LookupArray(sqltype.ID(target.ObjectID), d.Name(), base.Type)
			} else if d.SQLType.IsBuiltin() && d.SQLType.Element().IsCatalogVector() {
				if target != address || namespace != d.Namespace() || associated != d.Array {
					return fmt.Errorf("stuntgres: builtin vector companion identity cannot be remapped")
				}
				typ, err = d.SQLType.RebindCatalogVectorArray(base.Type)
			} else {
				typ, err = sqltype.Array(sqltype.ID(target.ObjectID), d.Name(), base.Type)
			}
		} else if !d.SQLType.Concrete() {
			typ = sqltype.LookupDomain(sqltype.ID(target.ObjectID), d.Name(), declaration, base, len(d.DomainChecks) != 0, d.SQLType.OwnDomainNotNull())
		} else if d.SQLType.IsBuiltin() {
			if target != address || associated != d.Array {
				return fmt.Errorf("stuntgres: builtin domain identity cannot be remapped")
			}
			typ, err = d.SQLType.RebindDomain(base, d.Name(), declaration)
		} else {
			typ, err = sqltype.Domain(sqltype.ID(target.ObjectID), d.Name(), declaration, base, len(d.DomainChecks) != 0, d.SQLType.OwnDomainNotNull())
		}
		if err != nil {
			return err
		}
		copy := *d
		copy.SQLType = typ
		copy.ObjectNamespace = namespace
		copy.Array = associated
		if destination, ok := w.mapping[copy.OwningRelation]; ok {
			copy.OwningRelation = destination
		}
		w.next.SetDescriptor(address, &copy)
		w.changed = true
	}
	delete(w.active, address)
	w.visited[address] = true
	return nil
}
