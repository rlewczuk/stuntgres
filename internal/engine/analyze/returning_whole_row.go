package analyze

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) returningWholeRow(
	name string,
	relation *catalog.Relation,
	frame uint32,
	aliases *returningAliases,
	pos parser.Position,
	wholeRow bool,
) (expr.Expr, bool, error) {
	if aliases == nil || aliases.mode != returningInsert && aliases.mode != returningMerge {
		return nil, false, nil
	}
	old := false
	side := plan.MergeDefaultSide
	switch {
	case name == aliases.target:
	case aliases.old != "" && name == aliases.old:
		old = true
		side = plan.MergeOldSide
	case aliases.new != "" && name == aliases.new:
		side = plan.MergeNewSide
	default:
		return nil, false, nil
	}
	view := b.BindingCatalog()
	descriptor, ok := view.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(relation.RowType)})
	if !ok || descriptor.OwningRelation != relation.Address() || descriptor.SQLType.CompositeLen() != len(relation.Columns) {
		return nil, true, fmt.Errorf("stuntgres: RETURNING named row descriptor is missing")
	}
	b.Target.returningReadRequired = true
	if wholeRow {
		b.Target.WholeRowRead = true
	}
	members := make([]expr.Expr, len(relation.Columns))
	scope := &queryBindingScope{relation: relation, frame: frame, returning: aliases}
	purpose := b.rowMemberPurpose(wholeRow)
	for i := range members {
		if aliases.mode == returningMerge && side == plan.MergeDefaultSide {
			column := b.columnAtOf(relation, i, pos, purpose).(plan.ColumnExpr)
			column.Frame = frame
			members[i] = column
		} else {
			members[i] = b.returningColumnInScope(scope, i, pos, !old, false, purpose)
		}
	}
	info := b.Info(sqltype.Usage{Type: descriptor.SQLType, Typmod: -1}, pos, expr.Properties{RowDependent: true})
	b.releaseReturningVar(&info, frame, 0, releaseReturningSide(side == plan.MergeNewSide, side != plan.MergeDefaultSide), true)
	return plan.ReturningWholeRowExpr{
		Info: info, Members: members, Scope: 1, Frame: frame, Old: old, Merge: aliases.mode == returningMerge, Side: side,
		WholeSource: b.frozenMutationWholeRow(b.Target.Ref, name, frame, name != aliases.target),
	}, true, nil
}
