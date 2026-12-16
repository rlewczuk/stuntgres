package exec

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// This is a decoder-local view of the single admitted catalog snapshot. Generic
// type-output functions use embedded datum identities, not the index's input
// descriptor. No rows, mutable catalog, or second admission path is consulted.
type gistPageRuntime struct {
	catalog    catalog.Read
	authority  *sqltype.ACLAuthority
	contrib    PageinspectRuntime
	enums      map[uint32]*sqltype.Descriptor
	composites map[sqltype.ID]sqltype.NativeCompositeLayout
}

func (r *gistPageRuntime) ACLAuthority() *sqltype.ACLAuthority { return r.authority }

func (r *gistPageRuntime) PageinspectNotice(notice sqlstate.Error) {
	r.contrib.PageinspectNotice(notice)
}

func (r *gistPageRuntime) PageinspectType(id sqltype.ID) (*sqltype.Descriptor, bool) {
	return r.catalog.LookupType(id)
}

func (r *gistPageRuntime) PageinspectEnum(ctx context.Context, id uint32) (*sqltype.Descriptor, error) {
	if r.enums == nil {
		r.enums = make(map[uint32]*sqltype.Descriptor)
		for _, object := range r.catalog.Descriptors() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			typ, ok := object.(*catalog.Type)
			if !ok || !typ.SQLType.IsEnum() {
				continue
			}
			for i := range typ.SQLType.EnumMemberCount() {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				member, _ := typ.SQLType.EnumMemberAt(i)
				r.enums[uint32(member.ID)] = typ.SQLType
			}
		}
	}
	return r.enums[id], nil
}

func (r *gistPageRuntime) PageinspectComposite(ctx context.Context, d *sqltype.Descriptor) (sqltype.NativeCompositeLayout, error) {
	if layout, ok := r.composites[d.ID()]; ok {
		return layout, nil
	}
	var empty sqltype.NativeCompositeLayout
	typ, ok := r.catalog.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.ID())})
	if !ok || typ.SQLType != d {
		return empty, fmt.Errorf("stuntgres: missing native composite descriptor")
	}
	relation, ok := r.catalog.Relation(typ.OwningRelation)
	if !ok {
		return empty, fmt.Errorf("stuntgres: missing native composite relation")
	}
	attributes := make([]sqltype.NativeCompositeAttribute, int(relation.ColumnMeta.HighWater))
	for i := range attributes {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		number := int32(i + 1)
		if dropped, ok := relation.ColumnMeta.Dropped[number]; ok {
			attributes[i] = sqltype.NativeCompositeAttribute{Output: -1, Facts: dropped.Facts}
			continue
		}
		output, ok := d.CompositeAttributeIndex(number)
		if !ok {
			return empty, fmt.Errorf("stuntgres: missing native physical composite attribute")
		}
		usage := d.CompositeMember(output).Usage
		attributes[i] = sqltype.NativeCompositeAttribute{Output: output, Usage: usage, Facts: usage.Type.AttributeFacts()}
	}
	layout := sqltype.OwnedNativeCompositeLayout(attributes)
	if r.composites == nil {
		r.composites = make(map[sqltype.ID]sqltype.NativeCompositeLayout)
	}
	r.composites[d.ID()] = layout
	return layout, nil
}
