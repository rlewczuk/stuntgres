package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func (b *Binder) newQueryReleaseState() *queryReleaseState {
	s := &queryReleaseState{}
	rule := b.Target.RuleNamespace
	if rule == nil || rule.Trigger {
		return s
	}
	for i := range b.Query.Scopes {
		if parent := b.Query.Scopes[i].release; parent != nil && parent.ruleOwner {
			return s
		}
	}
	s.ruleOwner = true
	s.rtable = releaseRuleRTEs(rule.Relation, rule.Ref)
	return s
}

func releaseRuleRTEs(relation *catalog.Relation, ref ids.ObjectRef) []*queryReleaseRTE {
	names := releaseRelationNames(relation, nil)
	entries := make([]*queryReleaseRTE, 2)
	for i, name := range [...]string{"old", "new"} {
		entries[i] = &queryReleaseRTE{kind: sqltype.NodeTreeRelationRTE, relation: relation, ref: ref, alias: name, name: name, columns: names, lockMode: 1, permission: releaseSelectPerm}
	}
	return entries
}

// RuleNothingNodeTree freezes an unqualified rule's genuine CMD_NOTHING
// action. Its two pseudo entries remain present even when they are unused.
func RuleNothingNodeTree(owner *catalog.Relation) (*sqltype.NodeTreePayload, error) {
	if owner == nil {
		return nil, fmt.Errorf("stuntgres: missing rule owner")
	}
	state := queryReleaseState{rtable: releaseRuleRTEs(owner, ids.ObjectRef{Address: owner.Address()})}
	return state.freezeRuleNothing()
}

// PrepareRuleQualification establishes the owner scope before subqueries in
// the qualification can resolve correlated OLD or NEW.
func (b *Binder) PrepareRuleQualification() {
	b.releaseState()
}

// RuleQualificationUses returns the genuine analyzed OLD/NEW use bits.
func (b *Binder) RuleQualificationUses() [2]bool {
	if s := b.Query.Release; s != nil && s.ruleOwner {
		return [2]bool{len(s.rtable[0].selected) != 0, len(s.rtable[1].selected) != 0}
	}
	return [2]bool{}
}

// CaptureRuleNothing retains the qualification's checked pseudo row usage.
func (b *Binder) CaptureRuleNothing(condition expr.Expr) (*sqltype.NodeTreePayload, error) {
	if condition == nil || b.Target.RuleNamespace == nil || b.Target.RuleNamespace.Trigger {
		return nil, fmt.Errorf("stuntgres: missing checked rule qualification")
	}
	return b.releaseState().freezeRuleNothing()
}

func (s *queryReleaseState) freezeRuleNothing() (*sqltype.NodeTreePayload, error) {
	rtable, permissions, err := s.freezeRangeTable()
	if err != nil {
		return nil, err
	}
	from, err := releaseFromExpr(nil, nil)
	if err != nil {
		return nil, err
	}
	return (sqltype.NodeTreeQueryFields{CommandType: 7, RTable: rtable, RTEPermInfos: permissions, JoinTree: from}).Freeze()
}

func (b *Binder) releaseRuleColumn(side uint32, attnum int32) {
	if b.Target.RuleNamespace == nil || b.Target.RuleNamespace.Trigger {
		return
	}
	s := b.releaseState()
	if s.ruleWholeRowDepth != 0 {
		return
	}
	if !s.ruleOwner {
		s = nil
		for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
			if scope := b.Query.Scopes[i].release; scope != nil && scope.ruleOwner {
				s = scope
				break
			}
		}
	}
	if s != nil && s.ruleWholeRowDepth == 0 {
		s.rtable[side-1].selected = append(s.rtable[side-1].selected, uint32(attnum+7))
	}
}

func (b *Binder) releaseRuleFrom(from []*sqltype.NodeTreePayload) ([]*sqltype.NodeTreePayload, error) {
	s := b.releaseState()
	rule := b.Target.RuleNamespace
	if rule == nil || !s.ruleOwner {
		return from, nil
	}
	useOld := len(s.rtable[0].selected) != 0 || rule.QualificationUses[0]
	useNew := len(s.rtable[1].selected) != 0 || rule.QualificationUses[1]
	if !useOld && (rule.Event != "UPDATE" || !useNew) {
		return from, nil
	}
	old, err := releaseRangeRef(1)
	if err != nil {
		return nil, err
	}
	return append(append([]*sqltype.NodeTreePayload(nil), from...), old), nil
}

func (b *Binder) releaseRuleWholeRow(side uint32, usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	b.releaseRuleColumn(side, 0)
	return QueryVarTree(QueryVar{VarNo: int(side), VarNoSyn: int(side)}, b.RuleQueryLevels(), usage)
}

// RuleQueryLevels locates the genuine Query owning OLD/NEW. Trigger WHEN and
// direct scalar owners do not introduce an additional Query lexical level.
func (b *Binder) RuleQueryLevels() uint64 {
	if b.Target.RuleNamespace == nil || b.Target.RuleNamespace.Trigger {
		return 0
	}
	if b.Query.Release == nil || b.Query.Release.ruleOwner {
		return 0
	}
	var levels uint64 = 1
	for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
		s := b.Query.Scopes[i].release
		if s == nil {
			continue
		}
		if s.ruleOwner {
			return levels
		}
		levels++
	}
	return 0
}
