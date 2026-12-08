package analyze

import (
	"sort"

	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func releaseLockStrength(mode lock.Mode) int64 {
	switch mode {
	case lock.ForKeyShare:
		return 1
	case lock.ForShare:
		return 2
	case lock.ForNoKeyUpdate:
		return 3
	case lock.ForUpdate:
		return 4
	default:
		return 0
	}
}

func (b *Binder) releaseRowMarks(query *parser.Select) (*sqltype.NodeTreePayload, error) {
	state := b.releaseState()
	var marks []struct {
		index  int
		mark   plan.RowMark
		pushed bool
	}
	for i, rte := range state.rtable {
		var local, effective plan.RowMark
		switch rte.kind {
		case sqltype.NodeTreeRelationRTE:
			if rte.table == nil {
				continue
			}
			if admission := b.Query.lockAdmission.Queries[query]; admission != nil {
				if slot, ok := admission.Indices[rte.table]; ok && slot < len(admission.Marks) {
					local = admission.Marks[slot]
				}
			}
			effective = b.Query.lockAdmission.TableMark(rte.table)
			if effective.Mode != 0 {
				rte.lockMode = 2
				rte.permission |= releaseSelectPerm | releaseUpdatePerm
			}
		case sqltype.NodeTreeSubqueryRTE:
			for order, clause := range query.Locking {
				selected := len(clause.Targets) == 0
				for _, target := range clause.Targets {
					selected = selected || len(target.Parts) == 1 && target.Parts[0].Text == rte.name
				}
				if selected {
					local = plan.MergeQueryRowMark(local, plan.RowMark{Mode: RowLockMode(string(clause.Mode)), Wait: clause.Wait, Order: order + 1})
				}
			}
			effective = local
		}
		if effective.Mode != 0 {
			marks = append(marks, struct {
				index  int
				mark   plan.RowMark
				pushed bool
			}{i + 1, effective, local.Mode == 0})
		}
	}
	sort.SliceStable(marks, func(i, j int) bool { return marks[i].mark.Order < marks[j].mark.Order })
	nodes := make([]*sqltype.NodeTreePayload, len(marks))
	for i, m := range marks {
		var err error
		nodes[i], err = sqltype.NewNodeTreeNode(sqltype.NodeTreeRowMarkClause,
			sqltype.NodeTreeUint(uint64(m.index)), sqltype.NodeTreeInt(releaseLockStrength(m.mark.Mode)), sqltype.NodeTreeInt(int64(m.mark.Wait)), sqltype.NodeTreeBool(m.pushed))
		if err != nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeList(nodes...)
}
