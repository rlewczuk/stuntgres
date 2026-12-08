package sqltype

import (
	"context"
	"fmt"
)

// CaptureNodeTreeCoercion consumes the actual selected coercion plan and the
// producer's retained operands. format is the PostgreSQL CoercionForm selected
// by syntax, not the native conversion-admission context. routine and additional
// function operands come from that same checked selection; no lookup occurs here.
func (p CoercionPlan) CaptureNodeTreeCoercion(ctx context.Context, child, element *NodeTreePayload, routine uint32, result Usage, format int64, additional ...*NodeTreePayload) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if child == nil || !result.Valid() || format < 0 || format > 3 {
		return nil, errNodeTreeShape
	}
	if p.source.Type == nil || p.target.Type == nil {
		return nil, errNodeTreeShape
	}
	if p.logicalTarget != nil && p.logicalTarget.IsDomain() && p.logicalTarget != p.logicalSource {
		base := p
		base.logicalTarget, base.logicalSource = nil, nil
		arg := child
		var err error
		if p.source != p.target {
			arg, err = base.CaptureNodeTreeCoercion(ctx, child, element, routine, p.target, 2, additional...)
			if err != nil {
				return nil, err
			}
		}
		return NewNodeTreeNode(NodeTreeCoerceToDomain, NodeTreeChild(arg), NodeTreeType(result.Type),
			NodeTreeInt(int64(result.Typmod)), NodeTreeUint(uint64(result.Collation.ID)), NodeTreeInt(format), NodeTreeLocation())
	}
	if p.method == arrayConversion {
		if element == nil {
			return nil, fmt.Errorf("missing selected array coercion element metadata")
		}
		return NewNodeTreeNode(NodeTreeArrayCoerceExpr, NodeTreeChild(child), NodeTreeChild(element), NodeTreeType(result.Type),
			NodeTreeInt(int64(result.Typmod)), NodeTreeUint(uint64(result.Collation.ID)), NodeTreeInt(format), NodeTreeLocation())
	}
	if p.method == viaIO {
		return NewNodeTreeNode(NodeTreeCoerceViaIO, NodeTreeChild(child), NodeTreeType(result.Type),
			NodeTreeUint(uint64(result.Collation.ID)), NodeTreeInt(format), NodeTreeLocation())
	}
	if p.FunctionExpression() {
		if routine == 0 {
			return nil, fmt.Errorf("missing selected coercion routine metadata")
		}
		args := make([]*NodeTreePayload, 1, 1+len(additional))
		args[0] = child
		args = append(args, additional...)
		for _, arg := range args {
			if arg == nil {
				return nil, errNodeTreeShape
			}
		}
		list, err := NewNodeTreeList(args...)
		if err != nil {
			return nil, err
		}
		return NewNodeTreeNode(NodeTreeFuncExpr, NodeTreeUint(uint64(routine)), NodeTreeType(result.Type),
			NodeTreeBool(false), NodeTreeBool(false), NodeTreeInt(format), NodeTreeUint(uint64(result.Collation.ID)),
			NodeTreeUint(uint64(p.source.Collation.ID)), NodeTreeChild(list), NodeTreeLocation())
	}
	if p.source == p.target && (p.logicalSource == nil || p.logicalSource == result.Type) {
		return child, nil
	}
	return NewNodeTreeNode(NodeTreeRelabelType, NodeTreeChild(child), NodeTreeType(result.Type),
		NodeTreeInt(int64(result.Typmod)), NodeTreeUint(uint64(result.Collation.ID)), NodeTreeInt(format), NodeTreeLocation())
}
