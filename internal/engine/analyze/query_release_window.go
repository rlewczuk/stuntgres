package analyze

import (
	"fmt"
	"reflect"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) queryReleaseWindowRef(raw *parser.WindowSpec) uint64 {
	if raw == nil || !b.capturesReleaseQuery() {
		return 0
	}
	if raw.Bare && raw.Name != nil {
		for i, definition := range b.Grouping.windowRaw {
			if definition.Name.Text == raw.Name.Text {
				return uint64(i + 1)
			}
		}
		return 0 // The existing window binder owns this diagnostic.
	}
	s := b.releaseState()
	for i, earlier := range s.windowSpecs {
		if sameRawWindow(reflect.ValueOf(earlier), reflect.ValueOf(raw)) {
			return uint64(len(b.Grouping.windowRaw) + i + 1)
		}
	}
	s.windowSpecs = append(s.windowSpecs, raw)
	return uint64(len(b.Grouping.windowRaw) + len(s.windowSpecs))
}

func (b *Binder) registerReleaseWindows() {
	if !b.capturesReleaseQuery() || len(b.Grouping.WindowCalls) == 0 {
		return
	}
	s := b.releaseState()
	s.windowCalls = make([]*parser.WindowSpec, len(b.Grouping.WindowCalls))
	for i, call := range b.Grouping.WindowCalls {
		s.windowCalls[i] = call.Raw
		b.queryReleaseWindowRef(call.Raw)
	}
}

func (b *Binder) releaseWindowClauses(targets []releaseTarget) (*sqltype.NodeTreePayload, []releaseTarget, error) {
	s := b.releaseState()
	clauses := make([]*sqltype.NodeTreePayload, len(b.Grouping.windowRaw)+len(s.windowSpecs))
	for i, definition := range b.Grouping.windowRaw {
		spec := b.Grouping.windowDefinitions[definition.Name.Text]
		node, next, err := b.releaseWindowClause(definition.Name.Text, &definition.Spec, spec, uint64(i+1), targets)
		if err != nil {
			return nil, targets, err
		}
		clauses[i], targets = node, next
	}
	for i, raw := range s.windowCalls {
		index := b.queryReleaseWindowRef(raw)
		if index == 0 || clauses[index-1] != nil {
			continue
		}
		spec := b.Grouping.WindowCalls[i].Spec
		node, next, err := b.releaseWindowClause("", raw, spec, index, targets)
		if err != nil {
			return nil, targets, err
		}
		clauses[index-1], targets = node, next
	}
	list, err := sqltype.NewNodeTreeList(clauses...)
	return list, targets, err
}

func (b *Binder) releaseWindowClause(name string, raw *parser.WindowSpec, spec plan.WindowSpec, index uint64, targets []releaseTarget) (*sqltype.NodeTreePayload, []releaseTarget, error) {
	order, targets, err := b.releaseSortClause(spec.Order, targets)
	if err != nil {
		return nil, targets, err
	}
	partition, targets, err := b.releaseGroupClause(spec.Partition, targets, spec.Order...)
	if err != nil {
		return nil, targets, err
	}
	start, err := b.releaseQueryScalar(spec.Frame.Start.Offset)
	if err != nil {
		return nil, targets, err
	}
	end, err := b.releaseQueryScalar(spec.Frame.End.Offset)
	if err != nil {
		return nil, targets, err
	}
	var startSupport, endSupport, collation uint64
	var asc, nullsFirst bool
	if spec.Explicit && spec.Frame.Unit == parser.FrameRange && (start != nil || end != nil) {
		key := spec.Order[0]
		if start != nil {
			startSupport, err = b.releaseWindowRangeSupport(key, spec.Frame.Start.Offset)
			if err != nil {
				return nil, targets, err
			}
		}
		if end != nil {
			endSupport, err = b.releaseWindowRangeSupport(key, spec.Frame.End.Offset)
			if err != nil {
				return nil, targets, err
			}
		}
		collation, asc, nullsFirst = uint64(key.Expression.ResultUsage().Collation.ID), !key.Desc, key.NullsFirst
	}
	windowName, refName := sqltype.NodeTreeNullToken(), sqltype.NodeTreeNullToken()
	if name != "" {
		windowName = sqltype.NodeTreeToken(name)
	}
	if raw.Name != nil {
		refName = sqltype.NodeTreeToken(raw.Name.Text)
	}
	node, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeWindowClause, windowName, refName,
		sqltype.NodeTreeChild(partition), sqltype.NodeTreeChild(order), sqltype.NodeTreeInt(releaseFrameOptions(raw.Frame)),
		sqltype.NodeTreeChild(start), sqltype.NodeTreeChild(end), sqltype.NodeTreeUint(startSupport), sqltype.NodeTreeUint(endSupport),
		sqltype.NodeTreeUint(collation), sqltype.NodeTreeBool(asc), sqltype.NodeTreeBool(nullsFirst), sqltype.NodeTreeUint(index),
		sqltype.NodeTreeBool(raw.Name != nil && len(raw.Order) == 0 && len(spec.Order) != 0))
	return node, targets, err
}

func releaseFrameOptions(raw *parser.WindowFrame) int64 {
	if raw == nil {
		return 0x002 | 0x020 | 0x400
	}
	var units = [...]int64{0x002, 0x008, 0x004}
	var bounds = [...]int64{0x020, 0x800, 0x200, 0x2000, 0x080}
	var exclusions = [...]int64{0, 0x08000, 0x10000, 0x20000}
	options := int64(1) | units[raw.Unit] | bounds[raw.Start.Kind] | bounds[raw.End.Kind]<<1 | exclusions[raw.Exclusion]
	// The shorthand parser gives its synthetic CURRENT ROW bound the exact
	// starting bound's location. Written BETWEEN retains each bound's token.
	if raw.Start.Pos != raw.End.Pos {
		options |= 0x010
	}
	return options
}

func (b *Binder) releaseWindowRangeSupport(key plan.SortKey, offset expr.Expr) (uint64, error) {
	view := b.BindingCatalog()
	class, ok := view.OperatorClass(ids.OID(key.Comparison.DefaultBtreeOpclass()))
	if ok {
		member, ok := view.FamilySupport(class.Family, class.InputType, ids.OID(offset.ResultUsage().Type.BaseType().ID()), 3)
		if ok {
			return uint64(member.Function), nil
		}
	}
	return 0, fmt.Errorf("stuntgres: missing analyzed window RANGE support")
}

func (b *Binder) releaseQueryScalar(expression expr.Expr) (*sqltype.NodeTreePayload, error) {
	if expression == nil {
		return nil, nil
	}
	if p := releaseExpression(expression); p != nil {
		return p, nil
	}
	if coercion, ok := expression.(plan.CoercionExpr); ok {
		child, err := b.releaseQueryScalar(coercion.Child)
		if err != nil {
			return nil, err
		}
		root, err := b.releaseNativeCast(child, coercion.Child.ResultUsage(), coercion.ResultUsage(), coercion.Plan, coercion.Mode)
		if err != nil || root != nil {
			return root, err
		}
	}
	return nil, fmt.Errorf("stuntgres: missing analyzed scalar metadata for %T", expression)
}
