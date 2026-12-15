package sqltype

import (
	"context"
	"fmt"
	"sync/atomic"
)

// StructuralTree is an immutable engine-owned syntax payload, not SQL text.
// Implementations must never evaluate the expression when producing output.
type StructuralTree interface {
	StructuralOutput(context.Context) (string, error)
}

// postgresTreeSource is implemented by owners that publish a checked release
// payload alongside their independent native structural representation.
type postgresTreeSource interface {
	PostgresNodeTree() *NodeTreePayload
}

type treePayload struct {
	value StructuralTree
	exact *NodeTreePayload
	text  atomic.Pointer[string]
}

// Output is immutable for a payload. Keep retention lazy and publish only
// successful rendering; callbacks run without locks and cancellation never
// poisons a value shared by later comparisons or retained readers.
func (p *treePayload) output(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if text := p.text.Load(); text != nil {
		return *text, nil
	}
	text, err := p.value.StructuralOutput(ctx)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p.text.CompareAndSwap(nil, &text)
	return text, nil
}

func Tree(d *Descriptor, tree StructuralTree) (Value, error) {
	if !canonicalTreeType(d) {
		return Value{}, fmt.Errorf("invalid structural tree type")
	}
	source, ok := tree.(postgresTreeSource)
	if !ok {
		return Value{}, fmt.Errorf("missing checked PostgreSQL node-tree payload")
	}
	root := source.PostgresNodeTree()
	if root == nil || root.form == 0 {
		return Value{}, fmt.Errorf("missing checked PostgreSQL node-tree payload")
	}
	return Value{typ: d, payload: &treePayload{value: tree, exact: root}}, nil
}
func (v Value) Tree() (StructuralTree, error) {
	if v.typ == nil || v.typ.ID() != PgNodeTree || v.null || v.treePayload() == nil {
		return nil, fmt.Errorf("not a structural tree value")
	}
	return v.treePayload().value, nil
}

func canonicalTreeType(d *Descriptor) bool {
	return d != nil && d.id == PgNodeTree && d.statisticsProducerOwner == d
}

func (v Value) validNodeTree() bool {
	if v.treePayload() != nil {
		return v.treePayload().exact != nil
	}
	return v.treeKey
}

// ExactNodeTree retains the authentic payload across value copies, grouping
// preparation and domains. SQL NULL and grouping-only statistics lack it.
func (v Value) ExactNodeTree() *NodeTreePayload {
	if v.typ == nil || v.null || v.treePayload() == nil || !canonicalTreeType(v.typ.BaseType()) {
		return nil
	}
	return v.treePayload().exact
}

// StatisticsRetainedTree identifies the isolated grouping-only replay datum.
func (v Value) StatisticsRetainedTree() (string, bool) {
	if v.typ == nil || v.null || v.treePayload() != nil || !v.treeKey || !canonicalTreeType(v.typ.BaseType()) {
		return "", false
	}
	return v.text, true
}

// NodeTreePayloadSize counts only PostgreSQL nodeToString payload bytes. The
// caller owns NULL handling and any varlena storage convention.
func (v Value) NodeTreePayloadSize(ctx context.Context) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	root := v.ExactNodeTree()
	if root == nil {
		return 0, fmt.Errorf("missing checked PostgreSQL node-tree payload")
	}
	return root.PayloadSize(ctx)
}
