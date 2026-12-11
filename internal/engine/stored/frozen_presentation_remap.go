package stored

import (
	"context"
	"slices"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

func RemapView(
	view catalog.Read,
	original *View,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	procedure catalog.ProcedureRemapper,
) (*View, error) {
	typ = analyze.RecordTypeMapper(typ, collation)
	return remapView(context.Background(), view, original, mapping, ref, typ, collation, nil, procedure, nil)
}

func remapView(
	ctx context.Context,
	view catalog.Read,
	original *View,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	addressMapper func(ids.ObjectAddress) ids.ObjectAddress,
	procedure catalog.ProcedureRemapper,
	refresh dependencyRefresh,
) (*View, error) {
	return remapViewWithUnreadLayout(remapViewWithUnreadLayoutInput{
		Context:       ctx,
		View:          view,
		Original:      original,
		Mapping:       mapping,
		Ref:           ref,
		Typ:           typ,
		Collation:     collation,
		AddressMapper: addressMapper,
		Procedure:     procedure,
		Refresh:       refresh,
		UnreadLayout:  nil,
	})
}

// remapViewWithUnreadLayoutInput carries the arguments of remapViewWithUnreadLayout.
type remapViewWithUnreadLayoutInput struct {
	Context             context.Context
	View                catalog.Read
	Original            *View
	Mapping             map[ids.ObjectAddress]ids.ObjectAddress
	Ref                 func(ids.ObjectRef) ids.ObjectRef
	Typ                 func(*sqltype.Descriptor) *sqltype.Descriptor
	Collation           typedef.CollationRemapper
	AddressMapper       func(ids.ObjectAddress) ids.ObjectAddress
	Procedure           catalog.ProcedureRemapper
	Refresh             dependencyRefresh
	UnreadLayout        unreadViewLayout
	RetiredRoutineReads routineRetiredReads
	RefreshRoutineRows  bool
}

func remapViewWithUnreadLayout(in remapViewWithUnreadLayoutInput) (*View, error) {
	in.Context = nonNilContext(in.Context)
	if in.AddressMapper == nil {
		in.AddressMapper = objectAddressMapper(in.Mapping)
	}
	mapper := newRuleRemapper(
		in.Context, in.View, in.Ref, in.Typ, in.Collation, len(in.Original.parts.RoutineInputs), in.AddressMapper,
		originalProcedureMapper(in.Context, in.View, in.Mapping, in.Procedure), in.Refresh,
	)
	mapper.unreadLayout = in.UnreadLayout
	mapper.retiredRoutineReads = in.RetiredRoutineReads
	mapper.routineRows = in.RefreshRoutineRows
	return remapViewInput(in, mapper)
}

// remapViewMapped remaps one frozen presentation inside its owner's operation.
func remapViewMapped(
	ctx context.Context,
	view catalog.Read,
	original *View,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	refresh dependencyRefresh,
	mapper *ViewQueryRemapper,
) (*View, error) {
	return remapViewInput(remapViewWithUnreadLayoutInput{
		Context:             nonNilContext(ctx),
		View:                view,
		Original:            original,
		Mapping:             mapping,
		Ref:                 ref,
		Typ:                 typ,
		Collation:           collation,
		Refresh:             refresh,
		RetiredRoutineReads: mapper.retiredRoutineReads,
		RefreshRoutineRows:  mapper.routineRows,
	}, mapper)
}

// remapViewInput remaps in.Original with the operation-owned mapper.
func remapViewInput(in remapViewWithUnreadLayoutInput, mapper *ViewQueryRemapper) (result *View, failure error) {
	ctx := nonNilContext(in.Context)
	mapper.queryDepth++
	defer func() {
		mapper.queryDepth--
		if failure == nil {
			failure = ctx.Err()
		}
		if failure != nil {
			result = nil
			if mapper.queryDepth == 0 {
				mapper.discard()
			}
		}
	}()
	if in.Refresh != nil {
		// The frozen query supplies the actual retained executable manifest.
		// Check its original lanes/stamps before any authorized stamp change;
		// the operation's Procedure mapper separately checks source ownership.
		if err := validateRoutineCapture(RuleAction{presentation: in.Original}, in.Original.parts.Dependencies, catalog.Read{}); err != nil {
			return nil, err
		}
	}
	definition := *in.Original
	definition.parts.RoutineInputs = slices.Clone(in.Original.parts.RoutineInputs)
	for i, usage := range definition.parts.RoutineInputs {
		usage.Type = in.Typ(usage.Type)
		if in.Collation != nil {
			var err error
			usage.Collation, err = in.Collation(usage.Collation)
			if err != nil {
				return nil, err
			}
		}
		definition.parts.RoutineInputs[i] = usage
	}
	if len(in.Original.parts.Capture.Columns) != 0 {
		definition.parts.Capture.Columns = make(map[analyze.ViewLiteralPath]analyze.ViewColumn, len(in.Original.parts.Capture.Columns))
		for path, column := range in.Original.parts.Capture.Columns {
			if column.SystemAttribute != 0 {
				column.Owner = in.Ref(column.Owner)
			}
			if column.RuleSide != 0 {
				column.RuleRef = in.Ref(column.RuleRef)
				if relation, ok := in.View.Relation(ids.ObjectAddress{ClassID: column.RuleRef.Address.ClassID, ObjectID: column.RuleRef.Address.ObjectID}); ok {
					column.Slot = relation.IndexForAttribute(column.RuleRef.Address.SubID)
				}
			}
			definition.parts.Capture.Columns[path] = column
		}
	}
	if len(in.Original.parts.Capture.RoutineRefs) != 0 {
		definition.parts.Capture.RoutineRefs = make(map[analyze.ViewLiteralPath]ids.ObjectRef, len(in.Original.parts.Capture.RoutineRefs))
		for path, old := range in.Original.parts.Capture.RoutineRefs {
			definition.parts.Capture.RoutineRefs[path] = in.Ref(old)
		}
	}
	if len(in.Original.parts.Capture.OperatorRefs) != 0 {
		definition.parts.Capture.OperatorRefs = make(map[analyze.ViewLiteralPath]ids.ObjectRef, len(in.Original.parts.Capture.OperatorRefs))
		for path, old := range in.Original.parts.Capture.OperatorRefs {
			definition.parts.Capture.OperatorRefs[path] = in.Ref(old)
		}
	}
	if in.Collation != nil && len(in.Original.parts.Capture.Collations) != 0 {
		definition.parts.Capture.Collations = make(map[analyze.ViewLiteralPath]uint32, len(in.Original.parts.Capture.Collations))
		for path, id := range in.Original.parts.Capture.Collations {
			if target, ok := in.Mapping[ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(id)}]; ok {
				id = uint32(target.ObjectID)
			}
			definition.parts.Capture.Collations[path] = id
		}
	}
	definition.parts.Sources = append([]ViewLeaf(nil), in.Original.parts.Sources...)
	for i := range definition.parts.Sources {
		leaf := &definition.parts.Sources[i]
		if leaf.WholeRowRead && len(in.RetiredRoutineReads) != 0 {
			retired := func(attribute int32) bool { return in.RetiredRoutineReads.contains(leaf.Ref, attribute) }
			if slices.ContainsFunc(leaf.Reads, retired) {
				leaf.Reads = slices.DeleteFunc(slices.Clone(leaf.Reads), retired)
			}
		}
		leaf.Ref = in.Ref(leaf.Ref)
		if leaf.WholeRowRead && in.RefreshRoutineRows {
			current, ok := in.View.Relation(leaf.Ref.Address)
			if !ok {
				return nil, ids.ErrCatalogReplaced
			}
			reads := leaf.Reads
			for _, attribute := range current.Attributes {
				if !slices.Contains(leaf.Attributes, attribute) && !slices.Contains(leaf.Reads, attribute) {
					if len(reads) == len(leaf.Reads) {
						reads = make([]int32, len(leaf.Reads), len(current.Attributes))
						copy(reads, leaf.Reads)
					}
					reads = append(reads, attribute)
				}
			}
			leaf.Reads = reads
		}
	}
	if len(in.Original.parts.Capture.Literals) != 0 {
		definition.parts.Capture.Literals = make(map[analyze.ViewLiteralPath]plan.LiteralExpr, len(in.Original.parts.Capture.Literals))
		for path, literal := range in.Original.parts.Capture.Literals {
			node, err := mapper.scalar(literal, ScalarRemap{RowRef: in.Ref, RoutineFormals: mapper.routineFormals, Address: in.AddressMapper})
			if err != nil {
				return nil, err
			}
			definition.parts.Capture.Literals[path] = node.(plan.LiteralExpr)
		}
	}
	if len(in.Original.parts.Capture.CastUsages) != 0 {
		definition.parts.Capture.CastUsages = make(map[analyze.ViewLiteralPath]sqltype.Usage, len(in.Original.parts.Capture.CastUsages))
		for path, usage := range in.Original.parts.Capture.CastUsages {
			usage.Type = in.Typ(usage.Type)
			if in.Collation != nil {
				var err error
				usage.Collation, err = in.Collation(usage.Collation)
				if err != nil {
					return nil, err
				}
			}
			definition.parts.Capture.CastUsages[path] = usage
		}
	}
	if len(in.Original.parts.Capture.Composites) != 0 {
		definition.parts.Capture.Composites = make(map[analyze.ViewLiteralPath]analyze.TypeOccurrence, len(in.Original.parts.Capture.Composites))
		for path, captured := range in.Original.parts.Capture.Composites {
			captured.Base.Type = in.Typ(captured.Base.Type)
			if in.Collation != nil {
				var err error
				captured.Base.Collation, err = in.Collation(captured.Base.Collation)
				if err != nil {
					return nil, err
				}
			}
			if captured.Source.Target != (ids.ObjectRef{}) {
				captured.Source.Target = in.Ref(captured.Source.Target)
			}
			definition.parts.Capture.Composites[path] = captured
		}
		if len(in.RetiredRoutineReads) != 0 {
			definition.parts.Capture.Namespaces = remapRoutineWholeRowNamespaces(in.Original, in.RetiredRoutineReads)
		}
	}
	definition.parts.SequenceRefs = make(map[int]ids.ObjectRef, len(in.Original.parts.SequenceRefs))
	for offset, old := range in.Original.parts.SequenceRefs {
		definition.parts.SequenceRefs[offset] = in.Ref(old)
	}
	definition.parts.Dependencies = append([]catalog.ExpressionDependency(nil), in.Original.parts.Dependencies...)
	if len(in.RetiredRoutineReads) != 0 {
		definition.parts.Dependencies = in.RetiredRoutineReads.prune(definition.parts.Dependencies)
	}
	for i := range definition.parts.Dependencies {
		definition.parts.Dependencies[i].Ref = in.Ref(definition.parts.Dependencies[i].Ref)
	}
	if err := in.Refresh.apply(definition.parts.Dependencies); err != nil {
		return nil, err
	}
	query, err := mapper.remapQueryOwner(in.Original.parts.Query)
	if err != nil {
		return nil, err
	}
	root := query.Root
	definition.parts.Query = query
	definition.parts.RewriteTree, err = mapper.remapRelease(in.Original.parts.RewriteTree)
	if err != nil {
		return nil, err
	}
	definition.parts.Frames, definition.parts.Queries = analyze.CollectQueryFrames(root)
	if project, ok := root.(*plan.ProjectNode); ok && project.Syntax == nil && project.Frame != 0 {
		definition.parts.Frames[project.Frame] = project
	}
	return &definition, nil
}

// Only whole-row qualifiers follow the current composite shape. Namespace
// columns and source schemas still own the original direct-column frame slots.
func remapRoutineWholeRowNamespaces(original *View, retired routineRetiredReads) []analyze.ViewNamespace {
	namespaces := original.parts.Capture.Namespaces
	for _, occurrence := range original.parts.Capture.Composites {
		source := occurrence.Source
		at := source.Namespace - 1
		if at < 0 || at >= len(namespaces) || occurrence.Base.Type == nil || occurrence.Base.Type.BaseType().ID() == 2249 {
			continue
		}
		qualifiers := namespaces[at].Qualifiers
		if source.Qualifier < 0 || source.Qualifier >= len(qualifiers) {
			continue
		}
		columns := qualifiers[source.Qualifier].Columns
		dropped := func(column analyze.ViewNamespaceColumn) bool {
			return column.Leaf >= 0 && column.Leaf < len(original.parts.Sources) &&
				retired.contains(original.parts.Sources[column.Leaf].Ref, column.Attribute)
		}
		if !slices.ContainsFunc(columns, dropped) {
			continue
		}
		if &namespaces[at] == &original.parts.Capture.Namespaces[at] {
			namespaces = slices.Clone(namespaces)
		}
		if &qualifiers[0] == &original.parts.Capture.Namespaces[at].Qualifiers[0] {
			qualifiers = slices.Clone(qualifiers)
			namespaces[at].Qualifiers = qualifiers
		}
		qualifiers[source.Qualifier].Columns = slices.DeleteFunc(slices.Clone(columns), dropped)
	}
	return namespaces
}

// Without an explicit import policy only target-domain principals may survive.
// Numeric IDs are used to verify identity, never to fabricate a mapping.
func originalProcedureMapper(ctx context.Context, view catalog.Read, mapping map[ids.ObjectAddress]ids.ObjectAddress, supplied catalog.ProcedureRemapper) catalog.ProcedureRemapper {
	if supplied != nil {
		return supplied
	}
	principal := func(ref authorization.PrincipalRef) (authorization.PrincipalRef, error) {
		if view.CatalogOwner() == nil || view.CatalogOwner().Principals == nil || ref != view.CatalogOwner().Principals.Principal(ref.ID()) || ref.ID() == 0 {
			return authorization.PrincipalRef{}, ids.ErrCatalogReplaced
		}
		return ref, nil
	}
	policy := catalog.PrincipalRemap{Principal: principal, SeededOwner: func(ref authorization.PrincipalRef, _ bool) (authorization.PrincipalRef, error) {
		return principal(ref)
	}}
	return extension.ProcedureRemapper(extension.DescriptorRemapper(nonNilContext(ctx), mapping), catalog.NewProcedureRemapper(policy), nil)
}
