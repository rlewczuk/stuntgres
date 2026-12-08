package pgcatalog

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// RegisteredSource reports whether source is the captured catalog's descriptor
// for a registered system relation. ACLs and revisions may change, but source
// identity, relkind and stable attributes must retain their registration facts.
// Registration admits ACL planning, not writes or access to backing sources.
func RegisteredSource(view catalog.Read, source *catalog.Relation) bool {
	if source == nil ||
		view.CatalogOwner() == nil ||
		view.State() == nil ||
		source.RelationKind != catalog.CatalogRelation ||
		view.Get(source.Address()) != source ||
		source.Revision() == 0 ||
		view.NameAddress(catalog.DescriptorNameKey(source)) != source.Address() {
		return false
	}
	for i := range Specs {
		spec := &Specs[i]
		if source.Address() != (ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: spec.OID}) {
			continue
		}
		if source.Namespace() != (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: spec.Namespace}) ||
			source.Name() != spec.Name ||
			source.VirtualView != spec.Virtual ||
			source.CatalogView != (spec.Virtual || SummaryViewDefinition(spec.OID) != "") ||
			len(source.Columns) != len(spec.Columns) ||
			len(source.Attributes) != len(spec.Columns) ||
			len(source.Index) != len(spec.Columns) {
			return false
		}
		if source.CatalogReturnRule != builtinViews[spec.OID].returnRule {
			return false
		}
		for j, column := range spec.Columns {
			typ, ok := view.LookupType(column.Type)
			attribute := AttributeNumber(spec.OID, column.Name, int32(j+1))
			index, indexed := source.Index[column.Name]
			actual := source.Columns[j]
			if !ok ||
				actual.Usage.Type != typ ||
				actual.Name != column.Name ||
				source.Attributes[j] != attribute ||
				actual.OriginTable != uint32(spec.OID) ||
				actual.OriginAttribute != int16(attribute) ||
				!indexed ||
				index != j {
				return false
			}
		}
		return true
	}
	return false
}

// checkSourceColumns checks that a producer's source has the columns of the
// registered Spec of oid: the same count (a nil source has none) and, column by
// column, the captured catalog's own descriptor of the Spec type.
func checkSourceColumns(in Input, oid ids.OID, noun string) error {
	var columns []ColumnSpec
	for i := range Specs {
		if Specs[i].OID == oid {
			columns = Specs[i].Columns
			break
		}
	}
	if in.Source == nil || len(in.Source.Columns) != len(columns) {
		return errors.New("stuntgres: invalid " + noun + " source shape")
	}
	for i, column := range columns {
		typ, ok := in.Catalog.LookupType(column.Type)
		if !ok || typ != in.Source.Columns[i].Usage.Type {
			return errors.New("stuntgres: foreign " + noun + " source type")
		}
	}
	return nil
}

func (in Input) validateTreeSource(oid ids.OID) error {
	if err := in.Context.Err(); err != nil {
		return err
	}
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}
	if in.CatalogOwner == nil || in.CatalogOwner.Domain == nil || in.Catalog.CatalogOwner() != in.CatalogOwner ||
		in.Ref.Address != address || in.Ref.Domain() != in.CatalogOwner.Domain || in.Ref.Epoch != in.Catalog.Epoch() ||
		in.Source == nil || in.Source.Address() != address || !RegisteredSource(in.Catalog, in.Source) || in.Runtime == nil {
		return fmt.Errorf("stuntgres: foreign node-tree source authority for relation %d", oid)
	}
	return nil
}
