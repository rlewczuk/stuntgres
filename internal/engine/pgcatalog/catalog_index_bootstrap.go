package pgcatalog

import (
	"fmt"
	"slices"
	"sync"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// DecorateCatalogIndexParent installs the declared-index facts of a catalog
// source template: its provenance marker, the sticky relhasindex history and
// the unique constraints backed by its declared unique indexes. Every engine
// shares the decorated template, so no engine pays for them.
func DecorateCatalogIndexParent(d *catalog.Relation) {
	definitions := CatalogIndexesOf(d.Address().ObjectID)
	if len(definitions) == 0 || d.RelationKind != catalog.CatalogRelation || d.VirtualView {
		return
	}
	d.CatalogIndexParent = definitions[0].Identity()
	d.History.HasIndexes = true
	unique := slices.Clone(d.Constraints.Unique)
	for _, definition := range definitions {
		if !definition.Unique {
			continue
		}
		unique = append(unique, catalog.UniqueConstraint{
			OID: CatalogIndexConstraintOID(definition.IndexOID), Name: definition.Name,
			Attributes: slices.Clone(definition.attributes[:definition.count]), Primary: definition.Primary,
			Index: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: definition.IndexOID}, IsLocal: true,
		})
	}
	d.Constraints.Unique = unique
}

// catalogIndexTemplate is the process-global part of the declared index
// descriptors. Its IndexDefinition, BackingConstraint, attribute numbers, key
// map and attribute facts are immutable and shared by every engine; each engine
// copies the relations and the key columns and binds its own column types and
// owners.
type catalogIndexTemplate struct {
	relations []catalog.Relation
	columns   []catalog.Column // key columns of all relations, in order
	bootstrap []bool           // the parent's spec is BootstrapOwner
	err       error
}

var (
	catalogIndexTemplateOnce sync.Once
	catalogIndexTemplateData catalogIndexTemplate
)

var catalogIndexAttributes = [...]int32{1, 2, 3, 4}

// InitializeCatalogIndexes completes the self-hosting catalog frontier with
// the declared system catalog index descriptors. It runs once per engine in
// the unpublished seed, after the catalog sources, types and operator classes
// exist and before any catalog row is captured. Index and constraint OIDs are
// the fixed release identities and are never allocated. types holds the
// engine's descriptors of the catalog source column types; postgres and
// bootstrap are the owners InitializeSources gave the sources.
func InitializeCatalogIndexes(store *catalog.Store, types map[sqltype.ID]*sqltype.Descriptor, postgres, bootstrap authorization.PrincipalRef) error {
	catalogIndexTemplateOnce.Do(func() {
		catalogIndexTemplateData = buildCatalogIndexTemplate(store, postgres, bootstrap)
	})
	template := &catalogIndexTemplateData
	if template.err != nil {
		return template.err
	}
	relations := make([]catalog.Relation, len(template.relations))
	columns := slices.Clone(template.columns)
	for n := range relations {
		relation := &relations[n]
		*relation = template.relations[n]
		// An index has its parent's owner; the template checked the spec flag.
		relation.Owner = postgres
		if template.bootstrap[n] {
			relation.Owner = bootstrap
		}
		width := len(relation.Columns)
		relation.Columns, columns = columns[:width:width], columns[width:]
		for i := range relation.Columns {
			typ := types[relation.Columns[i].Usage.Type.ID()]
			if typ == nil {
				return fmt.Errorf("stuntgres: missing catalog index key type %d", relation.Columns[i].Usage.Type.ID())
			}
			relation.Columns[i].Usage.Type = typ
		}
		catalog.InstallCatalogSource(store.State, relation)
	}
	return nil
}

// buildCatalogIndexTemplate resolves and validates the declarations against
// the first seeded engine. Everything it records is fixed by the binary; the
// column types it records are replaced by every engine's own descriptors.
func buildCatalogIndexTemplate(store *catalog.Store, postgres, bootstrap authorization.PrincipalRef) catalogIndexTemplate {
	definitions := catalogIndexDefinitions()
	keys := 0
	for _, d := range definitions {
		keys += d.count
	}
	t := catalogIndexTemplate{relations: make([]catalog.Relation, len(definitions)), columns: make([]catalog.Column, keys), bootstrap: make([]bool, len(definitions))}
	indexes := make([]catalog.IndexDefinition, len(definitions))
	constraints := make([]catalog.BackingConstraint, len(catalogIndexConstraints))
	facts := make([]catalog.CatalogAttribute, keys)
	indexKeys := make([]catalog.IndexKey, keys)
	columns := t.columns
	current := store.Current()
	for n := range definitions {
		definition := &definitions[n]
		width := definition.count
		parent, ok := current.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: definition.ParentOID})
		if !ok || !catalog.IsCatalogIndexParent(parent) || catalog.SharedRelation(parent) != definition.Shared ||
			len(parent.ColumnMeta.CatalogAttributes) != len(parent.Columns) {
			t.err = fmt.Errorf("stuntgres: invalid catalog index source %d", definition.ParentOID)
			return t
		}
		for i := range Specs {
			if Specs[i].OID == definition.ParentOID {
				t.bootstrap[n] = Specs[i].BootstrapOwner
			}
		}
		owner := postgres
		if t.bootstrap[n] {
			owner = bootstrap
		}
		if parent.Owner != owner {
			t.err = fmt.Errorf("stuntgres: unexpected catalog index source owner %d", definition.ParentOID)
			return t
		}
		d := &indexes[n]
		*d = catalog.IndexDefinition{
			Method: catalog.BtreeMethod, MethodOID: 403, Parent: parent.Address(), Unique: definition.Unique,
			Ready: true, Valid: true, Live: true, Catalog: definition.Identity(), Keys: indexKeys[:width:width],
		}
		indexKeys = indexKeys[width:]
		names := make(map[string]int, width)
		relation := &t.relations[n]
		*relation = catalog.Relation{
			ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: definition.IndexOID},
			ObjectNamespace: parent.Namespace(), ObjectName: definition.Name, ObjectRevision: 1,
			RelationKind: catalog.IndexRelation, Owner: parent.Owner,
			Columns: columns[:width:width], Attributes: catalogIndexAttributes[:width:width], Index: names,
			ColumnMeta: catalog.ColumnMetadata{HighWater: int32(width), CatalogAttributes: facts[:width:width]}, SQLIndex: d,
		}
		columns, facts = columns[width:], facts[width:]
		for i := range width {
			attribute, class := definition.Key(i)
			slot := parent.IndexForAttribute(attribute)
			if slot < 0 {
				t.err = fmt.Errorf("stuntgres: invalid catalog index attribute %d of %s", attribute, definition.Name)
				return t
			}
			column := parent.Columns[slot]
			fact := parent.ColumnMeta.CatalogAttributes[slot]
			descriptor, ok := current.OperatorClass(ids.OID(class.OID()))
			if !ok || descriptor.Method != 403 || descriptor.Family != ids.OID(class.FamilyOID()) || !class.Accepts(column.Usage.Type) {
				t.err = fmt.Errorf("stuntgres: invalid catalog index class %d of %s", class.OID(), definition.Name)
				return t
			}
			if definition.Primary && !fact.NotNull {
				t.err = fmt.Errorf("stuntgres: nullable catalog primary attribute of %s", definition.Name)
				return t
			}
			column.Usage.Collation.ID = fact.Collation
			column.OriginTable = uint32(definition.IndexOID)
			column.OriginAttribute = int16(i + 1)
			// ConstructTupleDescriptor copies type/storage, not the heap NOT NULL flag.
			column.Nullable, column.NullabilityKnown, fact.NotNull = true, true, false
			relation.Columns[i] = column
			relation.ColumnMeta.CatalogAttributes[i] = fact
			names[column.Name] = i
			d.Keys[i] = catalog.IndexKey{Attribute: attribute, Class: class, Collation: fact.Collation, CollationRef: column.Usage.Collation}
		}
		if definition.Unique {
			oid := catalogIndexConstraints[definition.IndexOID]
			if oid == 0 || len(constraints) == 0 {
				t.err = fmt.Errorf("stuntgres: missing catalog index constraint %d", definition.IndexOID)
				return t
			}
			d.Constraint, constraints = &constraints[0], constraints[1:]
			*d.Constraint = catalog.BackingConstraint{OID: oid, Name: definition.Name, Index: relation.Address(), Kind: catalog.UniqueBackingKind, Primary: definition.Primary}
		}
		if !catalog.IsCatalogIndex(relation) {
			t.err = fmt.Errorf("stuntgres: invalid catalog index bootstrap identity %d", definition.IndexOID)
			return t
		}
	}
	return t
}
