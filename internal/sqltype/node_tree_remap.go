package sqltype

import (
	"context"
	"fmt"
	"math"
	"slices"
)

// NodeTreeIdentityKind names a catalog identity's semantic class. Namespace,
// range-table, attribute and parameter indices are deliberately not identities.
// The engine's captured owner, not this classification, authenticates an ID.
type NodeTreeIdentityKind uint8

const (
	NodeTreeIdentityType NodeTreeIdentityKind = iota + 1
	NodeTreeIdentityCollation
	NodeTreeIdentityRoutine
	NodeTreeIdentityOperator
	NodeTreeIdentityOperatorFamily
	NodeTreeIdentityOperatorClass
	NodeTreeIdentityRelation
	NodeTreeIdentityRole
	NodeTreeIdentityConstraint
)

// NodeTreeRemapper is borrowed only during an existing typed ownership transfer.
// Callers authenticate their captured references and destination descriptors
// before mapping. Callbacks are never retained in a payload or used to measure it.
// Const returns a checked Const from the operation's original-to-destination
// memo, or uses RemapConst with the actually mapped usage/value. The original
// handle distinguishes occurrences without remapping already mapped values.
type NodeTreeRemapper struct {
	Identity func(context.Context, NodeTreeIdentityKind, uint32) (uint32, error)
	Type     func(context.Context, *Descriptor) (*Descriptor, error)
	Const    func(context.Context, *NodeTreePayload, Usage, Value) (*NodeTreePayload, error)
	Var      func(context.Context, *NodeTreePayload, NodeTreeVarCoordinates) (NodeTreeVarCoordinates, error)
	// Memo belongs to one ownership transfer with one mapping. Discard it if
	// any containing transfer fails. OID lists are classified by their parent
	// and therefore never memoized by pointer alone.
	Memo map[*NodeTreePayload]*NodeTreePayload
}

// CollateArgument reads the operand and collation of an actual CollateExpr root.
func (p *NodeTreePayload) CollateArgument() (*NodeTreePayload, uint32, bool) {
	if !nodeTreeTag(p, NodeTreeCollateExpr) {
		return nil, 0, false
	}
	return p.fields[0].node, uint32(p.fields[1].number), true
}

// ResultCollation reads the result collation released exprCollation derives
// from an expression root.
func (p *NodeTreePayload) ResultCollation() uint32 {
	if p == nil {
		return 0
	}
	if p.form == nodeTreeConst {
		return p.constant.usage.Collation.ID
	}
	if p.form != nodeTreeRecord {
		return 0
	}
	switch p.kind {
	case NodeTreeSQLValueFunction:
		if p.fields[1].number == uint64(Name) {
			return 950
		}
		return 0
	case NodeTreeXmlExpr:
		const serialize = 6
		if p.fields[0].number == serialize {
			return 100
		}
		return 0
	case NodeTreeNamedArgExpr:
		return p.fields[0].node.ResultCollation()
	case NodeTreeReturningExpr:
		return p.fields[2].node.ResultCollation()
	case NodeTreeJsonConstructorExpr:
		return p.fields[3].node.ResultCollation()
	case NodeTreeJsonValueExpr:
		return p.fields[1].node.ResultCollation()
	case NodeTreeSubLink:
		const scalar, array = 4, 6
		query := p.fields[4].node
		if kind := p.fields[0].number; kind != scalar && kind != array || !nodeTreeTag(query, NodeTreeQuery) {
			return 0
		}
		for i, name := range nodeTreeSchemas[NodeTreeQuery].fields {
			if name == "targetList" && query.fields[i].node != nil && len(query.fields[i].node.children) != 0 {
				return query.fields[i].node.children[0].fields[0].node.ResultCollation()
			}
		}
		return 0
	}
	for i, name := range nodeTreeSchemas[p.kind].fields {
		switch name {
		case "varcollid", "paramcollid", "funccollid", "opcollid", "resultcollid", "collOid", "array_collid",
			"refcollid", "casecollid", "coalescecollid", "minmaxcollid", "aggcollid", "wincollid", "msfcollid", "collation":
			return uint32(p.fields[i].number)
		}
	}
	return 0
}

// VarCoordinates reads the namespace facts of an actual Var root.
func (p *NodeTreePayload) VarCoordinates() (NodeTreeVarCoordinates, bool) {
	if !nodeTreeTag(p, NodeTreeVar) {
		return NodeTreeVarCoordinates{}, false
	}
	return NodeTreeVarCoordinates{
		VarNo: int32(p.fields[0].number), AttNo: int32(p.fields[1].number),
		VarNoSyn: int32(p.fields[8].number), AttNoSyn: int32(p.fields[9].number),
		LevelsUp: uint32(p.fields[6].number), ReturningType: int32(p.fields[7].number),
	}, true
}

// NodeTreeVarCoordinates exposes namespace facts for an owner-row projection.
// A destination projection may change only the two attribute coordinates.
type NodeTreeVarCoordinates struct {
	VarNo, AttNo, VarNoSyn, AttNoSyn int32
	LevelsUp                         uint32
	ReturningType                    int32
}

// Remap preserves unchanged backing and returns no partial root on failure.
// It visits each serialized occurrence once; operation-level memoization, source
// epochs and final publication fences remain the existing owner's responsibility.
func (m NodeTreeRemapper) Remap(ctx context.Context, root *NodeTreePayload) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.Identity == nil && m.Type == nil && m.Const == nil && m.Var == nil {
		return root, nil
	}
	next, err := m.node(ctx, root, 0)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return next, nil
}

// RemapConst captures a mapped semantic datum exactly once, preserving the
// original checked backing when its descriptor, usage and payload are unchanged.
// It does not resolve identities: that remains the authenticated owner's job.
func (p *NodeTreePayload) RemapConst(ctx context.Context, usage Usage, value Value) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.form != nodeTreeConst || p.constant == nil {
		return nil, errNodeTreeShape
	}
	old := p.constant
	if usage == old.usage && value.Type() == old.value.Type() {
		same, err := old.value.SamePayload(ctx, value)
		if err != nil {
			return nil, err
		}
		if same {
			return p, nil
		}
	}
	next, err := NewNodeTreeConst(ctx, usage, value)
	if err != nil {
		return nil, err
	}
	return next.WithUnownedAliases(old.unowned...)
}

// RemapUnknownConst moves an UNKNOWN Const to the destination's UNKNOWN
// descriptor. UNKNOWN is not an executable datum type, so its cstring is
// captured again instead of retagged.
func (p *NodeTreePayload) RemapUnknownConst(ctx context.Context, d *Descriptor) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.form != nodeTreeConst || p.constant == nil || p.constant.value.typ == nil || p.constant.value.typ.id != Unknown {
		return nil, errNodeTreeShape
	}
	if d == p.constant.value.typ {
		return p, nil
	}
	return NewNodeTreeUnknownConst(ctx, d, p.constant.value.text, p.constant.value.null)
}

func (m NodeTreeRemapper) identity(ctx context.Context, role NodeTreeIdentityKind, n uint64) (uint64, error) {
	if n > math.MaxUint32 {
		return 0, errNodeTreeShape
	}
	if n == 0 || m.Identity == nil {
		return n, nil
	}
	mapped, err := m.Identity(ctx, role, uint32(n))
	if err != nil {
		return 0, err
	}
	if mapped == 0 {
		return 0, fmt.Errorf("invalid remapped PostgreSQL node-tree identity")
	}
	return uint64(mapped), ctx.Err()
}

func (m NodeTreeRemapper) descriptor(ctx context.Context, d *Descriptor) (*Descriptor, error) {
	if d == nil {
		return nil, errNodeTreeShape
	}
	if m.Type != nil {
		next, err := m.Type(ctx, d)
		if err != nil {
			return nil, err
		}
		if next == nil || next.ID() == 0 {
			return nil, errNodeTreeShape
		}
		return next, ctx.Err()
	}
	id, err := m.identity(ctx, NodeTreeIdentityType, uint64(d.ID()))
	if err != nil {
		return nil, err
	}
	if id != uint64(d.ID()) {
		return nil, fmt.Errorf("missing destination PostgreSQL type descriptor")
	}
	return d, nil
}

func (m NodeTreeRemapper) node(ctx context.Context, p *NodeTreePayload, listRole NodeTreeIdentityKind) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, nil
	}
	memoize := m.Memo != nil && p.form != nodeTreeOidList
	if memoize {
		if next, ok := m.Memo[p]; ok {
			return next, nil
		}
	}
	next, err := m.remapNode(ctx, p, listRole)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if memoize {
		m.Memo[p] = next
	}
	return next, nil
}

func (m NodeTreeRemapper) remapNode(ctx context.Context, p *NodeTreePayload, listRole NodeTreeIdentityKind) (*NodeTreePayload, error) {
	switch p.form {
	case nodeTreeAbsent, nodeTreeString, nodeTreeIntList, nodeTreeBitmap:
		return p, nil
	case nodeTreeConst:
		if m.Const == nil {
			if m.Identity != nil || m.Type != nil {
				return nil, fmt.Errorf("missing typed PostgreSQL Const remapper")
			}
			return p, nil
		}
		next, err := m.Const(ctx, p, p.constant.usage, p.constant.value)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if next == nil || next.form != nodeTreeConst || next.constant == nil {
			return nil, errNodeTreeShape
		}
		return next, nil
	case nodeTreeOidList:
		if listRole == 0 {
			if m.Identity != nil || m.Type != nil {
				return nil, fmt.Errorf("unclassified PostgreSQL OID list")
			}
			return p, nil
		}
		if len(p.descriptors) != 0 && (listRole != NodeTreeIdentityType || len(p.descriptors) != len(p.numbers)) {
			return nil, errNodeTreeShape
		}
		if listRole == NodeTreeIdentityType && len(p.descriptors) == 0 && m.Type != nil {
			return nil, fmt.Errorf("missing retained PostgreSQL type descriptors")
		}
		var numbers []int64
		var descriptors []*Descriptor
		for i, n := range p.numbers {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var mapped uint64
			var err error
			if len(p.descriptors) != 0 {
				d := p.descriptors[i]
				next, mapErr := m.descriptor(ctx, d)
				if mapErr != nil {
					return nil, mapErr
				}
				mapped = uint64(next.ID())
				if next != d {
					if descriptors == nil {
						descriptors = slices.Clone(p.descriptors)
					}
					descriptors[i] = next
				}
			} else {
				mapped, err = m.identity(ctx, listRole, uint64(n))
				if err != nil {
					return nil, err
				}
			}
			if mapped != uint64(n) {
				if numbers == nil {
					numbers = slices.Clone(p.numbers)
				}
				numbers[i] = int64(mapped)
			}
		}
		if numbers == nil && descriptors == nil {
			return p, nil
		}
		next := *p
		if numbers != nil {
			next.numbers = numbers
		}
		if descriptors != nil {
			next.descriptors = descriptors
		}
		return &next, nil
	case nodeTreeList:
		var children []*NodeTreePayload
		for i, child := range p.children {
			next, err := m.node(ctx, child, listRole)
			if err != nil {
				return nil, err
			}
			if next != child {
				if children == nil {
					children = slices.Clone(p.children)
				}
				children[i] = next
			}
		}
		if children == nil {
			return p, nil
		}
		next := *p
		next.children = children
		return &next, nil
	case nodeTreeRecord:
		var fields []NodeTreeField
		schema := &nodeTreeSchemas[p.kind]
		for i, field := range p.fields {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			next := field
			role := nodeTreeIdentityRole(p.kind, schema.fields[i])
			if field.kind == nodeTreeUnsigned && role == NodeTreeIdentityType && field.number != 0 {
				if field.descriptor != nil {
					d, err := m.descriptor(ctx, field.descriptor)
					if err != nil {
						return nil, err
					}
					next.descriptor, next.number = d, uint64(d.ID())
				} else {
					if m.Type != nil {
						return nil, fmt.Errorf("missing retained PostgreSQL type descriptor")
					}
					mapped, err := m.identity(ctx, role, field.number)
					if err != nil {
						return nil, err
					}
					next.number = mapped
				}
			} else if field.kind == nodeTreeUnsigned && role != 0 {
				mapped, err := m.identity(ctx, role, field.number)
				if err != nil {
					return nil, err
				}
				next.number = mapped
			} else if field.kind == nodeTreeChild {
				child, err := m.node(ctx, field.node, role)
				if err != nil {
					return nil, err
				}
				next.node = child
			}
			if next != field {
				if fields == nil {
					fields = slices.Clone(p.fields)
				}
				fields[i] = next
			}
		}
		if p.kind == NodeTreeVar && m.Var != nil {
			old := NodeTreeVarCoordinates{
				VarNo: int32(p.fields[0].number), AttNo: int32(p.fields[1].number),
				VarNoSyn: int32(p.fields[8].number), AttNoSyn: int32(p.fields[9].number),
				LevelsUp: uint32(p.fields[6].number), ReturningType: int32(p.fields[7].number),
			}
			next, err := m.Var(ctx, p, old)
			if err != nil {
				return nil, err
			}
			if next.VarNo != old.VarNo || next.VarNoSyn != old.VarNoSyn || next.LevelsUp != old.LevelsUp || next.ReturningType != old.ReturningType {
				return nil, errNodeTreeShape
			}
			if next.AttNo != old.AttNo || next.AttNoSyn != old.AttNoSyn {
				if fields == nil {
					fields = slices.Clone(p.fields)
				}
				fields[1], fields[9] = NodeTreeInt(int64(next.AttNo)), NodeTreeInt(int64(next.AttNoSyn))
			}
		}
		if fields == nil {
			return p, nil
		}
		if err := validateNodeTreeFields(p.kind, fields); err != nil {
			return nil, err
		}
		next := *p
		next.fields = fields
		return &next, nil
	default:
		return nil, errNodeTreeShape
	}
}

// Roles are part of the closed released schema, not guessed from numeric values
// or an identifier's spelling. Child roles classify only typed OID lists; normal
// child records obtain their own schema's roles during recursion.
func nodeTreeIdentityRole(kind NodeTreeKind, field string) NodeTreeIdentityKind {
	switch field {
	case "vartype", "paramtype", "funcresulttype", "opresulttype", "resulttype", "typeId",
		"array_typeid", "element_typeid", "row_typeid", "refcontainertype", "refelemtype", "refrestype",
		"casetype", "coalescetype", "minmaxtype", "aggtype", "aggtranstype", "wintype", "msftype", "typid", "cycle_mark_type",
		"aggargtypes", "ctecoltypes", "colTypes", "coltypes", "funccoltypes":
		return NodeTreeIdentityType
	case "type":
		if kind == NodeTreeSQLValueFunction || kind == NodeTreeXmlExpr {
			return NodeTreeIdentityType
		}
	case "varcollid", "paramcollid", "funccollid", "inputcollid", "opcollid", "resultcollid", "collation", "collOid",
		"array_collid", "refcollid", "casecollid", "coalescecollid", "minmaxcollid", "aggcollid", "wincollid", "msfcollid",
		"infercollid", "inRangeColl", "cycle_mark_collation", "inputcollids", "ctecolcollations", "colCollations", "colcollations", "funccolcollations":
		return NodeTreeIdentityCollation
	case "funcid", "tsmhandler", "opfuncid", "hashfuncid", "negfuncid", "aggfnoid", "winfnoid", "startInRangeFunc", "endInRangeFunc":
		return NodeTreeIdentityRoutine
	case "opno", "eqop", "sortop", "cycle_mark_neop", "opnos":
		return NodeTreeIdentityOperator
	case "opfamilies":
		return NodeTreeIdentityOperatorFamily
	case "inferopclass":
		return NodeTreeIdentityOperatorClass
	case "resorigtbl", "seqid", "relid":
		return NodeTreeIdentityRelation
	case "checkAsUser":
		return NodeTreeIdentityRole
	case "constraint", "constraintDeps":
		return NodeTreeIdentityConstraint
	}
	return 0
}
