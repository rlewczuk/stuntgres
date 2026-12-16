package stored

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// CloneTrigger installs a partition-owned definition, retaining the exact parent
// definition identity rather than searching parent names at firing time.
func CloneTrigger(
	read catalog.Read,
	t Trigger,
	parent, child *catalog.Relation,
	oid, constraintOID ids.OID,
	procedure catalog.ProcedureRemapper,
) (Trigger, error) {
	p := t.Parts()
	if p.OldTable != "" || p.NewTable != "" {
		return Trigger{}, fmt.Errorf("stuntgres: cannot clone trigger transition relations")
	}
	if oid == 0 || oid == p.OID {
		return Trigger{}, fmt.Errorf("stuntgres: invalid clone trigger identity")
	}
	p.OID = oid
	if p.Constraint.OID != 0 {
		if constraintOID == 0 || constraintOID == p.Constraint.OID || constraintOID == t.OID() {
			return Trigger{}, fmt.Errorf("stuntgres: invalid clone constraint identity")
		}
		p.Constraint.OID, p.Constraint.Name = constraintOID, p.Name
	} else if constraintOID != 0 {
		return Trigger{}, fmt.Errorf("stuntgres: constraint identity on ordinary clone")
	}
	p.Parent = ids.ObjectAddress{ClassID: 2620, ObjectID: t.OID()}
	p.ParentRevision = parent.Revision()
	// Automatic extension edges belong to the addressed clone, never its parent.
	p.AutoExtensions = nil
	ref := func(old ids.ObjectRef) ids.ObjectRef {
		if old.Address.ClassID == ids.RelationClassID && old.Address.ObjectID == parent.Address().ObjectID {
			attribute := old.Address.SubID
			old = read.CatalogOwner().Domain.Ref(read.Epoch(), child.Address())
			if attribute > 0 {
				for i, a := range parent.Attributes {
					if a == attribute {
						old.Address.SubID = child.Attributes[child.Index[parent.Columns[i].Name]]
						break
					}
				}
			}
		}
		return old
	}
	typ := func(old *sqltype.Descriptor) *sqltype.Descriptor {
		if old != nil && old.ID() == parent.RowType {
			next, _ := read.LookupType(child.RowType)
			return next
		}
		return old
	}
	slots := make(map[int32]int, len(parent.Attributes))
	for i := range parent.Attributes {
		slot, ok := child.Index[parent.Columns[i].Name]
		if !ok {
			return Trigger{}, fmt.Errorf("stuntgres: partition trigger missing attribute")
		}
		slots[child.Attributes[slot]] = slot
	}
	p.Relation = ref(p.Relation)
	p.UpdateColumns = slices.Clone(p.UpdateColumns)
	for i, a := range p.UpdateColumns {
		p.UpdateColumns[i] = ref(ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: parent.Address().ObjectID, SubID: a}}).Address.SubID
	}
	p.References = slices.Clone(p.References)
	for i, a := range p.References {
		p.References[i] = ref(ids.ObjectRef{Address: a}).Address
	}
	if p.When != nil {
		var err error
		ctx := context.Background()
		mapping := map[ids.ObjectAddress]ids.ObjectAddress{parent.Address(): child.Address()}
		policy := remapPolicy{ctx: ctx, read: read, mapping: mapping, ref: ref, typ: typ, procedure: procedure}
		mapper := policy.ruleMapper(0, objectAddressMapper(mapping))
		p.When, err = mapper.scalar(p.When, ScalarRemap{RowRef: ref, Slots: slots, Query: mapper.Nested})
		if err != nil {
			return Trigger{}, err
		}
		p.Presentation, err = policy.frozenViewIn(p.Presentation, mapper)
		if err != nil {
			return Trigger{}, err
		}
		binding, err := policy.ruleBinding(*p.Binding, mapper)
		if err != nil {
			return Trigger{}, err
		}
		p.Binding = &binding
	}
	return NewTrigger(p)
}
