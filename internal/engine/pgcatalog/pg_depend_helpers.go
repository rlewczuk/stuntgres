package pgcatalog

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

func (r *dependCollector) add(dependent, referenced ids.ObjectAddress, flavor byte) {
	if referenced.ObjectID != 0 && !r.runtime.Pinned(r.catalog, referenced) {
		r.edges = append(r.edges, DependEdge{dependent, referenced, flavor})
	}
}

func (r *dependCollector) attribute(relation ids.ObjectAddress, sub int32) ids.ObjectAddress {
	relation.SubID = sub
	return relation
}

func (r *dependCollector) expression(owner ids.ObjectAddress, expr expr.Expr, parent ids.ObjectAddress, localFlavor byte) error {
	refs, err := r.runtime.ExpressionReferences(r.ctx, r.catalog, expr)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		flavor := byte('n')
		if ref.ClassID == parent.ClassID && ref.ObjectID == parent.ObjectID {
			flavor = localFlavor
		}
		r.add(owner, ref, flavor)
	}
	return nil
}
