package analyze

// Mutation target columns retain independent physical write/read authority.
// Exposed source columns follow them; source-internal ON expressions stay local.
func (b *Binder) mutationTargetNamespace() QueryNamespace {
	columns := make([]QueryColumn, len(b.Target.Relation.Columns))
	for i, descriptor := range b.Target.Relation.Columns {
		columns[i] = QueryColumn{Descriptor: descriptor, Slot: i, Leaf: QueryTargetLeaf, Physical: i}
	}
	name := b.Target.Name
	if b.Target.alias != "" {
		name = b.Target.alias
	}
	qualifier := QueryQualifier{
		Name:             name,
		Original:         b.Target.Name,
		Alias:            b.Target.alias,
		Ref:              b.Target.Ref,
		Columns:          columns,
		Schema:           b.Query.Auth.ReadCatalog().Get(b.Target.Relation.Namespace()).Name(),
		LateralForbidden: true,
		mutationTarget:   true,
	}
	if b.Target.Relation.HasSystemAttributes() {
		qualifier.SystemOccurrence = -1 // Current physical mutation target.
	}
	namespace := QueryNamespace{Columns: columns, Qualifiers: []QueryQualifier{qualifier}, Frame: b.Target.Relation.Columns}
	if state := b.Query.Release; state != nil && state.mergeTarget {
		b.prepareReleaseMutation(b.Target.Relation, b.Target.Ref, b.Target.alias, true, 0)
	}
	b.releaseMutationNamespace(&namespace, false)
	return namespace
}
