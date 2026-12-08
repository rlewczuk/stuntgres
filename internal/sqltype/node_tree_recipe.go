package sqltype

import (
	"context"
	"math"
)

// NodeTreeRecipeKind describes the outer shape admitted by a catalog owner.
// It cannot authenticate whether a particular owner produced a root.
type NodeTreeRecipeKind uint8

const (
	NodeTreeRecipeScalar NodeTreeRecipeKind = iota + 1
	NodeTreeRecipeList
	NodeTreeRecipeQuery
	NodeTreeRecipeQueryList
	NodeTreeRecipePartition
	NodeTreeRecipeAbsent
)

func (p *NodeTreePayload) RecipeKind() NodeTreeRecipeKind {
	if p == nil {
		return 0
	}
	switch p.form {
	case nodeTreeAbsent:
		return NodeTreeRecipeAbsent
	case nodeTreeConst:
		return NodeTreeRecipeScalar
	case nodeTreeList:
		if p.queryList() || len(p.children) == 1 && (nodeTreeAbsentValue(p.children[0]) || p.children[0].queryList()) {
			return NodeTreeRecipeQueryList
		}
		for _, child := range p.children {
			if child.RecipeKind() != NodeTreeRecipeScalar {
				return 0
			}
		}
		return NodeTreeRecipeList
	case nodeTreeRecord:
		switch p.kind {
		case NodeTreeQuery:
			return NodeTreeRecipeQuery
		case NodeTreePartitionBoundSpec:
			return NodeTreeRecipePartition
		case NodeTreeVar, NodeTreeParam, NodeTreeSQLValueFunction, NodeTreeFuncExpr, NodeTreeOpExpr,
			NodeTreeDistinctExpr, NodeTreeNullIfExpr, NodeTreeScalarArrayOpExpr, NodeTreeBoolExpr,
			NodeTreeNullTest, NodeTreeBooleanTest, NodeTreeRelabelType, NodeTreeCoerceViaIO,
			NodeTreeArrayCoerceExpr, NodeTreeCoerceToDomain, NodeTreeCoerceToDomainValue,
			NodeTreeCollateExpr, NodeTreeArrayExpr, NodeTreeRowExpr, NodeTreeFieldSelect,
			NodeTreeSubscriptingRef, NodeTreeCaseExpr, NodeTreeCaseTestExpr, NodeTreeCoalesceExpr,
			NodeTreeMinMaxExpr, NodeTreeRowCompareExpr, NodeTreeSubLink, NodeTreeGroupingFunc,
			NodeTreeAggref, NodeTreeWindowFunc, NodeTreeNamedArgExpr, NodeTreeMergeSupportFunc,
			NodeTreeFieldStore, NodeTreeXmlExpr, NodeTreeJsonValueExpr, NodeTreeJsonConstructorExpr,
			NodeTreeJsonIsPredicate, NodeTreeJsonExpr, NodeTreeSetToDefault, NodeTreeNextValueExpr,
			NodeTreeReturningExpr, NodeTreeCurrentOfExpr:
			return NodeTreeRecipeScalar
		}
	}
	return 0
}

func (p *NodeTreePayload) queryList() bool {
	if p.form != nodeTreeList || len(p.children) == 0 {
		return false
	}
	for _, child := range p.children {
		if !nodeTreeTag(child, NodeTreeQuery) {
			return false
		}
	}
	return true
}

// NodeTreeRecipe carries ordered semantic fields in the existing typed datum
// replay envelope. Reference tokens address that envelope's checked tables;
// never persist a descriptor pointer, source physical image, or claimed size.
type NodeTreeRecipe struct {
	Form     nodeTreeForm          `json:"form"`
	Kind     NodeTreeKind          `json:"kind,omitempty"`
	Fields   []NodeTreeRecipeField `json:"fields,omitempty"`
	Children []*NodeTreeRecipe     `json:"children,omitempty"`
	Numbers  []int64               `json:"numbers,omitempty"`
	Text     *string               `json:"text,omitempty"`
	Const    *uint32               `json:"const,omitempty"`
}

type NodeTreeRecipeField struct {
	Number *int64          `json:"number,omitempty"`
	Ref    *uint32         `json:"ref,omitempty"`
	Text   *string         `json:"text,omitempty"`
	Child  *NodeTreeRecipe `json:"child,omitempty"`
}

// NodeTreeRecipeEncoder and NodeTreeRecipeDecoder borrow the source and
// destination replay owners' checked references. Callbacks are not retained.
type NodeTreeRecipeEncoder struct {
	Identity func(context.Context, NodeTreeIdentityKind, uint32) (uint32, error)
	Type     func(context.Context, *Descriptor) (uint32, error)
	Const    func(context.Context, *NodeTreePayload, Usage, Value) (uint32, error)
}

type NodeTreeRecipeDecoder struct {
	Identity func(context.Context, NodeTreeIdentityKind, uint32) (uint32, error)
	Type     func(context.Context, uint32) (*Descriptor, error)
	Const    func(context.Context, uint32) (*NodeTreePayload, error)
}

func ExportNodeTreeRecipe(ctx context.Context, root *NodeTreePayload, encoder NodeTreeRecipeEncoder) (*NodeTreeRecipe, error) {
	if root == nil || encoder.Identity == nil || encoder.Type == nil || encoder.Const == nil {
		return nil, errNodeTreeShape
	}
	r, err := encoder.node(ctx, root, 0)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r, nil
}

func (e NodeTreeRecipeEncoder) ref(ctx context.Context, role NodeTreeIdentityKind, oid uint32, d *Descriptor) (uint32, error) {
	if role == NodeTreeIdentityType {
		if d == nil || uint32(d.ID()) != oid {
			return 0, errNodeTreeShape
		}
		return e.Type(ctx, d)
	}
	if role == 0 || d != nil {
		return 0, errNodeTreeShape
	}
	return e.Identity(ctx, role, oid)
}

func (e NodeTreeRecipeEncoder) node(ctx context.Context, p *NodeTreePayload, role NodeTreeIdentityKind) (*NodeTreeRecipe, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil {
		return &NodeTreeRecipe{Form: nodeTreeAbsent}, nil
	}
	r := &NodeTreeRecipe{Form: p.form}
	switch p.form {
	case nodeTreeAbsent:
	case nodeTreeConst:
		token, err := e.Const(ctx, p, p.constant.usage, p.constant.value)
		if err != nil {
			return nil, err
		}
		r.Const = &token
	case nodeTreeString:
		text := p.text
		r.Text = &text
	case nodeTreeIntList, nodeTreeBitmap:
		r.Numbers = append([]int64(nil), p.numbers...)
	case nodeTreeOidList:
		if role == 0 || role == NodeTreeIdentityType && len(p.descriptors) != len(p.numbers) {
			return nil, errNodeTreeShape
		}
		r.Numbers = make([]int64, len(p.numbers))
		for i, oid := range p.numbers {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if oid == 0 {
				continue
			}
			var d *Descriptor
			if len(p.descriptors) != 0 {
				d = p.descriptors[i]
			}
			token, err := e.ref(ctx, role, uint32(oid), d)
			if err != nil {
				return nil, err
			}
			r.Numbers[i] = int64(token) + 1 // Preserve the released zero OID sentinel.
		}
	case nodeTreeList:
		r.Children = make([]*NodeTreeRecipe, len(p.children))
		for i, child := range p.children {
			var err error
			r.Children[i], err = e.node(ctx, child, 0)
			if err != nil {
				return nil, err
			}
		}
	case nodeTreeRecord:
		r.Kind = p.kind
		r.Fields = make([]NodeTreeRecipeField, len(p.fields))
		for i, field := range p.fields {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			f := &r.Fields[i]
			fieldRole := nodeTreeIdentityRole(p.kind, nodeTreeSchemas[p.kind].fields[i])
			switch {
			case field.kind == nodeTreeChild:
				child, err := e.node(ctx, field.node, fieldRole)
				if err != nil {
					return nil, err
				}
				f.Child = child
			case field.kind == nodeTreeToken:
				if field.number != 0 {
					text := field.text
					f.Text = &text
				}
			case field.kind == nodeTreeUnsigned && fieldRole != 0 && field.number != 0:
				token, err := e.ref(ctx, fieldRole, uint32(field.number), field.descriptor)
				if err != nil {
					return nil, err
				}
				f.Ref = &token
			case field.kind != nodeTreeLocation:
				n := int64(field.number)
				f.Number = &n
			}
		}
	default:
		return nil, errNodeTreeShape
	}
	return r, nil
}

func ImportNodeTreeRecipe(ctx context.Context, r *NodeTreeRecipe, decoder NodeTreeRecipeDecoder) (*NodeTreePayload, error) {
	if r == nil || decoder.Identity == nil || decoder.Type == nil || decoder.Const == nil {
		return nil, errNodeTreeShape
	}
	root, err := decoder.node(ctx, r, 0, make(map[*NodeTreeRecipe]bool))
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return root, nil
}

func (r *NodeTreeRecipe) valid() bool {
	return (r.Form == nodeTreeRecord) == (r.Kind != 0 && len(r.Fields) != 0) &&
		(r.Form == nodeTreeRecord || r.Kind == 0 && r.Fields == nil) &&
		(r.Form == nodeTreeList) == (r.Children != nil) &&
		(r.Form == nodeTreeString) == (r.Text != nil) &&
		(r.Form == nodeTreeConst) == (r.Const != nil) &&
		(r.Numbers == nil || r.Form == nodeTreeIntList || r.Form == nodeTreeOidList || r.Form == nodeTreeBitmap)
}

func (d NodeTreeRecipeDecoder) node(ctx context.Context, r *NodeTreeRecipe, role NodeTreeIdentityKind, stack map[*NodeTreeRecipe]bool) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r == nil || !r.valid() || stack[r] {
		return nil, errNodeTreeShape
	}
	switch r.Form {
	case nodeTreeAbsent:
		return NewNodeTreeEmpty(), nil
	case nodeTreeConst:
		p, err := d.Const(ctx, *r.Const)
		if err != nil {
			return nil, err
		}
		if p == nil || p.form != nodeTreeConst || p.constant == nil {
			return nil, errNodeTreeShape
		}
		return p, nil
	case nodeTreeString:
		return NewNodeTreeString(*r.Text)
	case nodeTreeIntList:
		if len(r.Numbers) == 0 {
			return nil, errNodeTreeShape
		}
		numbers := make([]int32, len(r.Numbers))
		for i, n := range r.Numbers {
			if n < math.MinInt32 || n > math.MaxInt32 {
				return nil, errNodeTreeShape
			}
			numbers[i] = int32(n)
		}
		return NewNodeTreeIntList(numbers...), nil
	case nodeTreeBitmap:
		numbers := make([]uint32, len(r.Numbers))
		for i, n := range r.Numbers {
			if n < 0 || n > math.MaxUint32 || i > 0 && r.Numbers[i-1] >= n {
				return nil, errNodeTreeShape
			}
			numbers[i] = uint32(n)
		}
		return NewNodeTreeBitmap(numbers...), nil
	case nodeTreeOidList:
		return d.oidList(ctx, r.Numbers, role)
	case nodeTreeList:
		if len(r.Children) == 0 {
			return nil, errNodeTreeShape
		}
		stack[r] = true
		defer delete(stack, r)
		children := make([]*NodeTreePayload, len(r.Children))
		for i, child := range r.Children {
			var err error
			children[i], err = d.node(ctx, child, 0, stack)
			if err != nil {
				return nil, err
			}
		}
		return NewNodeTreeList(children...)
	case nodeTreeRecord:
		if int(r.Kind) >= len(nodeTreeSchemas) || len(r.Fields) != len(nodeTreeSchemas[r.Kind].fields) {
			return nil, errNodeTreeShape
		}
		stack[r] = true
		defer delete(stack, r)
		fields := make([]NodeTreeField, len(r.Fields))
		for i, f := range r.Fields {
			var err error
			schema := &nodeTreeSchemas[r.Kind]
			fields[i], err = d.field(ctx, f, nodeTreeFieldKind(schema.kinds[i]), nodeTreeIdentityRole(r.Kind, schema.fields[i]), stack)
			if err != nil {
				return nil, err
			}
		}
		return NewNodeTreeNode(r.Kind, fields...)
	default:
		return nil, errNodeTreeShape
	}
}

func (d NodeTreeRecipeDecoder) oidList(ctx context.Context, tokens []int64, role NodeTreeIdentityKind) (*NodeTreePayload, error) {
	if role == 0 || len(tokens) == 0 {
		return nil, errNodeTreeShape
	}
	if role == NodeTreeIdentityType {
		types := make([]*Descriptor, len(tokens))
		for i, token := range tokens {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if token <= 0 || token-1 > math.MaxUint32 {
				return nil, errNodeTreeShape
			}
			var err error
			types[i], err = d.Type(ctx, uint32(token-1))
			if err != nil {
				return nil, err
			}
		}
		return NewNodeTreeTypeList(types...)
	}
	values := make([]uint32, len(tokens))
	for i, token := range tokens {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if token == 0 {
			continue
		}
		if token < 0 || token-1 > math.MaxUint32 {
			return nil, errNodeTreeShape
		}
		var err error
		values[i], err = d.Identity(ctx, role, uint32(token-1))
		if err != nil {
			return nil, err
		}
		if values[i] == 0 {
			return nil, errNodeTreeShape
		}
	}
	return NewNodeTreeOidList(values...), nil
}

func (d NodeTreeRecipeDecoder) field(ctx context.Context, f NodeTreeRecipeField, kind nodeTreeFieldKind, role NodeTreeIdentityKind, stack map[*NodeTreeRecipe]bool) (NodeTreeField, error) {
	if err := ctx.Err(); err != nil {
		return NodeTreeField{}, err
	}
	switch kind {
	case nodeTreeChild:
		if f.Number == nil && f.Ref == nil && f.Text == nil && f.Child != nil {
			n, err := d.node(ctx, f.Child, role, stack)
			return NodeTreeChild(n), err
		}
	case nodeTreeToken:
		if f.Number == nil && f.Ref == nil && f.Child == nil {
			if f.Text == nil {
				return NodeTreeNullToken(), nil
			}
			return NodeTreeToken(*f.Text), nil
		}
	case nodeTreeLocation:
		if f == (NodeTreeRecipeField{}) {
			return NodeTreeLocation(), nil
		}
	default:
		if f.Child != nil || f.Text != nil || (f.Number == nil) == (f.Ref == nil) {
			break
		}
		if f.Ref != nil {
			if kind != nodeTreeUnsigned || role == 0 {
				break
			}
			if role == NodeTreeIdentityType {
				typ, err := d.Type(ctx, *f.Ref)
				if err != nil {
					return NodeTreeField{}, err
				}
				if typ == nil || typ.ID() == 0 {
					break
				}
				return NodeTreeType(typ), nil
			}
			id, err := d.Identity(ctx, role, *f.Ref)
			if err != nil {
				return NodeTreeField{}, err
			}
			if id == 0 {
				break
			}
			return NodeTreeUint(uint64(id)), nil
		}
		n := *f.Number
		if kind == nodeTreeInteger && n >= math.MinInt32 && n <= math.MaxInt32 ||
			kind == nodeTreeUnsigned && n >= 0 && n <= math.MaxUint32 && (role == 0 || n == 0) ||
			kind == nodeTreeBoolean && (n == 0 || n == 1) ||
			kind == nodeTreeCharacter && n >= 0 && n <= math.MaxUint8 ||
			kind == nodeTreeBoolOp && n >= 0 && n <= 2 {
			return NodeTreeField{kind: kind, number: uint64(n)}, nil
		}
	}
	return NodeTreeField{}, errNodeTreeShape
}
