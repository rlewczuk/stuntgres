package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

func (m *ViewQueryRemapper) discard() {
	m.state.queries, m.state.ctes, m.state.unreadLayout = nil, nil, nil
	m.state.pendingConsts, m.state.releaseMemo, m.state.varAttributes = nil, nil, nil
}

func objectAddressMapper(mapping map[ids.ObjectAddress]ids.ObjectAddress) func(ids.ObjectAddress) ids.ObjectAddress {
	return func(address ids.ObjectAddress) ids.ObjectAddress {
		base := address
		base.SubID = 0
		if mapped, ok := mapping[base]; ok {
			address.ClassID, address.ObjectID = mapped.ClassID, mapped.ObjectID
		}
		return address
	}
}

func releaseIdentityClass(kind sqltype.NodeTreeIdentityKind) ids.OID {
	switch kind {
	case sqltype.NodeTreeIdentityType:
		return ids.TypeClassID
	case sqltype.NodeTreeIdentityCollation:
		return ids.CollationClassID
	case sqltype.NodeTreeIdentityRoutine:
		return ids.ProcedureClassID
	case sqltype.NodeTreeIdentityOperator:
		return ids.OperatorClassID
	case sqltype.NodeTreeIdentityOperatorFamily:
		return ids.OperatorFamilyClassID
	case sqltype.NodeTreeIdentityOperatorClass:
		return ids.OperatorClassCatalogID
	case sqltype.NodeTreeIdentityRelation:
		return ids.RelationClassID
	case sqltype.NodeTreeIdentityRole:
		return ids.RoleClassID
	case sqltype.NodeTreeIdentityConstraint:
		return 2606 // pg_constraint
	default:
		return 0
	}
}

func (m *ViewQueryRemapper) remapRelease(root *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	ctx := m.ctx()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if root == nil {
		return root, nil
	}
	if len(m.state.unreadLayout) != 0 {
		var err error
		root, err = sqltype.RetagNodeTreeJoinOutputs(ctx, root, m.unreadJoinOutputUsage)
		if err != nil {
			return nil, err
		}
	}
	if m.state.referencesOnly && m.state.addressMapper == nil && len(m.state.varAttributes) == 0 && len(m.state.pendingConsts) == 0 {
		return root, nil
	}
	if m.state.releaseMemo == nil {
		m.state.releaseMemo = make(map[*sqltype.NodeTreePayload]*sqltype.NodeTreePayload)
	}
	mapper := sqltype.NodeTreeRemapper{Memo: m.state.releaseMemo, Const: m.remapReleaseConst}
	if m.state.addressMapper != nil {
		mapper.Identity = func(_ context.Context, kind sqltype.NodeTreeIdentityKind, old uint32) (uint32, error) {
			class := releaseIdentityClass(kind)
			address := m.state.addressMapper(ids.ObjectAddress{ClassID: class, ObjectID: ids.OID(old)})
			if class == 0 || address.ClassID != class || address.SubID != 0 {
				return 0, fmt.Errorf("stuntgres: foreign remapped node-tree identity")
			}
			return uint32(address.ObjectID), nil
		}
	}
	if m.Type != nil && !m.state.referencesOnly {
		mapper.Type = func(_ context.Context, old *sqltype.Descriptor) (*sqltype.Descriptor, error) {
			return m.Type(old), nil
		}
	}
	if len(m.state.varAttributes) != 0 {
		mapper.Var = func(_ context.Context, original *sqltype.NodeTreePayload, v sqltype.NodeTreeVarCoordinates) (sqltype.NodeTreeVarCoordinates, error) {
			attributes, ok := m.state.varAttributes[original]
			if !ok || v.AttNo != attributes[0] {
				return v, nil
			}
			if v.VarNoSyn == v.VarNo && v.AttNoSyn == v.AttNo {
				v.AttNoSyn = attributes[1]
			}
			v.AttNo = attributes[1]
			return v, nil
		}
	}
	return mapper.Remap(ctx, root)
}

func (m *ViewQueryRemapper) projectVar(root *sqltype.NodeTreePayload, old, next int32) {
	if root == nil || old <= 0 || old == next {
		return
	}
	if m.state.varAttributes == nil {
		m.state.varAttributes = make(map[*sqltype.NodeTreePayload][2]int32)
	}
	m.state.varAttributes[root] = [2]int32{old, next}
}

func (m *ViewQueryRemapper) remapReleaseConst(ctx context.Context, root *sqltype.NodeTreePayload, usage sqltype.Usage, value sqltype.Value) (*sqltype.NodeTreePayload, error) {
	if logical, found := m.state.pendingConsts[root]; found && sqltype.SameDatum(value, logical.source) {
		value = logical.value
	} else if m.state.addressMapper != nil {
		var err error
		value, _, err = remapLiteralAddresses(value, root, nil, m.state.addressMapper)
		if err != nil {
			return nil, err
		}
	}
	if !m.state.referencesOnly {
		var err error
		usage, err = m.usage(usage)
		if err != nil {
			return nil, err
		}
		if value.Type() != nil && value.Type().ID() == sqltype.Unknown {
			return root.RemapUnknownConst(ctx, usage.Type)
		}
		var imports map[*sqltype.Descriptor]*sqltype.Descriptor
		var aclImport func(sqltype.Value) (sqltype.Value, error)
		if state := m.Catalog.State(); state != nil {
			imports, aclImport = state.ScalarImports(), state.ACLItemImport()
		}
		if usage.Type == nil {
			return nil, fmt.Errorf("stuntgres: missing node-tree Const destination type")
		}
		if value.Type() != usage.Type || (aclImport != nil && value.Type().ContainsACLItem()) {
			value, err = typedef.ReownDomainDatum(value, usage.Type, m.Collation, imports, aclImport)
			if err != nil {
				return nil, err
			}
		}
	}
	return root.RemapConst(ctx, usage, value)
}

// remapLiteralAddresses maps the object identities of one Const datum. A leaf
// its captured payload records as a plain number keeps that number, even when
// the mapping holds an object with the same OID.
func remapLiteralAddresses(
	value sqltype.Value,
	root *sqltype.NodeTreePayload,
	ref func(ids.ObjectRef) ids.ObjectRef,
	addressMapper func(ids.ObjectAddress) ids.ObjectAddress,
) (sqltype.Value, bool, error) {
	if value.IsNull() || !catalog.ContainsAliasLeaf(value.Type()) {
		return value, false, nil
	}
	next, err := regobj.RemapAliasLeaves(value, func(leaf int, old ids.ObjectAddress) ids.ObjectAddress {
		if root.UnownedAlias(leaf) {
			return old
		}
		return remapAddress(old, ref, addressMapper)
	})
	return next, true, err
}

func (m *ViewQueryRemapper) remapQueryOwner(old *plan.Query) (result *plan.Query, err error) {
	m.state.queryDepth++
	defer func() {
		m.state.queryDepth--
		if err == nil {
			err = m.ctx().Err()
		}
		if err != nil {
			result = nil
			if m.state.queryDepth == 0 {
				m.discard()
			}
		}
	}()
	copy := *old
	if _, project := old.Root.(*plan.ProjectNode); project {
		copy.Root, err = m.Nested(old.Root)
	} else if old.Root != nil {
		copy.Root, err = m.Query(old.Root)
	}
	if err != nil {
		return nil, err
	}
	copy.ReleaseTree, err = m.remapRelease(old.ReleaseTree)
	if err != nil {
		return nil, err
	}
	return &copy, nil
}
