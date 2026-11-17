package stored

import (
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
	return remapView(view, original, mapping, ref, typ, collation, nil, procedure, nil)
}

func remapView(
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
	View          catalog.Read
	Original      *View
	Mapping       map[ids.ObjectAddress]ids.ObjectAddress
	Ref           func(ids.ObjectRef) ids.ObjectRef
	Typ           func(*sqltype.Descriptor) *sqltype.Descriptor
	Collation     typedef.CollationRemapper
	AddressMapper func(ids.ObjectAddress) ids.ObjectAddress
	Procedure     catalog.ProcedureRemapper
	Refresh       dependencyRefresh
	UnreadLayout  unreadViewLayout
}

func remapViewWithUnreadLayout(in remapViewWithUnreadLayoutInput) (*View, error) {
	if in.Refresh != nil {
		// The frozen query supplies the actual retained executable manifest.
		// Check its original lanes/stamps before any authorized stamp change;
		// the operation's Procedure mapper separately checks source ownership.
		if err := validateRoutineCapture(RuleAction{presentation: in.Original}, in.Original.dependencies, catalog.Read{}); err != nil {
			return nil, err
		}
	}
	definition := *in.Original
	definition.routineInputs = slices.Clone(in.Original.routineInputs)
	for i, usage := range definition.routineInputs {
		usage.Type = in.Typ(usage.Type)
		if in.Collation != nil {
			var err error
			usage.Collation, err = in.Collation(usage.Collation)
			if err != nil {
				return nil, err
			}
		}
		definition.routineInputs[i] = usage
	}
	if len(in.Original.columns) != 0 {
		definition.columns = make(map[analyze.ViewLiteralPath]analyze.ViewColumn, len(in.Original.columns))
		for path, column := range in.Original.columns {
			if column.SystemAttribute != 0 {
				column.Owner = in.Ref(column.Owner)
			}
			if column.RuleSide != 0 {
				column.RuleRef = in.Ref(column.RuleRef)
				if relation, ok := in.View.Relation(ids.ObjectAddress{ClassID: column.RuleRef.Address.ClassID, ObjectID: column.RuleRef.Address.ObjectID}); ok {
					column.Slot = relation.IndexForAttribute(column.RuleRef.Address.SubID)
				}
			}
			definition.columns[path] = column
		}
	}
	if len(in.Original.routineRefs) != 0 {
		definition.routineRefs = make(map[analyze.ViewLiteralPath]ids.ObjectRef, len(in.Original.routineRefs))
		for path, old := range in.Original.routineRefs {
			definition.routineRefs[path] = in.Ref(old)
		}
	}
	if len(in.Original.operatorRefs) != 0 {
		definition.operatorRefs = make(map[analyze.ViewLiteralPath]ids.ObjectRef, len(in.Original.operatorRefs))
		for path, old := range in.Original.operatorRefs {
			definition.operatorRefs[path] = in.Ref(old)
		}
	}
	if in.Collation != nil && len(in.Original.collations) != 0 {
		definition.collations = make(map[analyze.ViewLiteralPath]uint32, len(in.Original.collations))
		for path, id := range in.Original.collations {
			if target, ok := in.Mapping[ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(id)}]; ok {
				id = uint32(target.ObjectID)
			}
			definition.collations[path] = id
		}
	}
	definition.sources = append([]ViewLeaf(nil), in.Original.sources...)
	for i := range definition.sources {
		definition.sources[i].Ref = in.Ref(definition.sources[i].Ref)
	}
	if len(in.Original.literals) != 0 {
		definition.literals = make(map[analyze.ViewLiteralPath]plan.LiteralExpr, len(in.Original.literals))
		for path, literal := range in.Original.literals {
			mapper := &ViewQueryRemapper{Catalog: in.View, Type: in.Typ, Collation: in.Collation, Procedure: in.Procedure}
			node, _, err := mapper.retag(literal, in.Typ)
			if err != nil {
				return nil, err
			}
			node, err = remapScalar(node, in.Ref, in.Ref, nil, nil, 0, in.AddressMapper)
			if err != nil {
				return nil, err
			}
			definition.literals[path] = node.(plan.LiteralExpr)
		}
	}
	if len(in.Original.castUsages) != 0 {
		definition.castUsages = make(map[analyze.ViewLiteralPath]sqltype.Usage, len(in.Original.castUsages))
		for path, usage := range in.Original.castUsages {
			usage.Type = in.Typ(usage.Type)
			if in.Collation != nil {
				var err error
				usage.Collation, err = in.Collation(usage.Collation)
				if err != nil {
					return nil, err
				}
			}
			definition.castUsages[path] = usage
		}
	}
	if len(in.Original.composites) != 0 {
		definition.composites = make(map[analyze.ViewLiteralPath]analyze.TypeOccurrence, len(in.Original.composites))
		for path, captured := range in.Original.composites {
			captured.Base.Type = in.Typ(captured.Base.Type)
			if in.Collation != nil {
				var err error
				captured.Base.Collation, err = in.Collation(captured.Base.Collation)
				if err != nil {
					return nil, err
				}
			}
			definition.composites[path] = captured
		}
	}
	definition.sequenceRefs = make(map[int]ids.ObjectRef, len(in.Original.sequenceRefs))
	for offset, old := range in.Original.sequenceRefs {
		definition.sequenceRefs[offset] = in.Ref(old)
	}
	definition.dependencies = append([]catalog.ExpressionDependency(nil), in.Original.dependencies...)
	for i := range definition.dependencies {
		definition.dependencies[i].Ref = in.Ref(definition.dependencies[i].Ref)
	}
	if err := in.Refresh.apply(definition.dependencies); err != nil {
		return nil, err
	}
	mapper := &ViewQueryRemapper{
		Catalog:           in.View,
		Ref:               in.Ref,
		Type:              in.Typ,
		Collation:         in.Collation,
		Procedure:         originalProcedureMapper(in.View, in.Mapping, in.Procedure),
		routineFormals:    len(in.Original.routineInputs),
		addressMapper:     in.AddressMapper,
		refreshDependency: in.Refresh,
		unreadLayout:      in.UnreadLayout,
	}
	var root plan.Node
	var err error
	if _, project := in.Original.query.Root.(*plan.ProjectNode); project {
		root, err = mapper.Nested(in.Original.query.Root)
	} else {
		root, err = mapper.Query(in.Original.query.Root)
	}
	if err != nil {
		return nil, err
	}
	query := *in.Original.query
	query.Root = root
	definition.query = &query
	definition.frames, definition.queries = analyze.CollectQueryFrames(root)
	if project, ok := root.(*plan.ProjectNode); ok && project.Syntax == nil && project.Frame != 0 {
		definition.frames[project.Frame] = project
	}
	return &definition, nil
}

// Without an explicit import policy only target-domain principals may survive.
// Numeric IDs are used to verify identity, never to fabricate a mapping.
func originalProcedureMapper(view catalog.Read, mapping map[ids.ObjectAddress]ids.ObjectAddress, supplied catalog.ProcedureRemapper) catalog.ProcedureRemapper {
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
	return extension.ProcedureRemapper(extension.DescriptorRemapper(mapping), catalog.NewProcedureRemapper(policy), nil)
}
