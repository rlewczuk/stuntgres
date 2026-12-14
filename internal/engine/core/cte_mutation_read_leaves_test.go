package core

import (
	"reflect"
	"testing"
	"unsafe"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
)

func TestCTEMutationReadLeaves(t *testing.T) {
	domain := &ids.Domain{}
	ref := func(oid ids.OID) ids.ObjectRef {
		return domain.Ref(1, ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid})
	}
	rel := func(name string) *catalog.Relation {
		return &catalog.Relation{ObjectName: name}
	}

	t.Run("cteTargetReplacedByRewrite", func(t *testing.T) {
		stmtA := &parser.Insert{}
		stmtB := &parser.Update{}
		defFirst := &plan.CTEDefinition{Statement: stmtA}
		defSecond := &plan.CTEDefinition{Statement: stmtA}
		defOther := &plan.CTEDefinition{Statement: stmtB}

		if cteTargetReplacedByRewrite([]*plan.CTEDefinition{defFirst}, nil, stmtA, 0) {
			t.Fatal("nil rewrites reported replacement")
		}
		if cteTargetReplacedByRewrite([]*plan.CTEDefinition{defFirst}, map[*plan.CTEDefinition]*view.RuleCTECommand{}, stmtA, 0) {
			t.Fatal("empty rewrites reported replacement")
		}

		rewrites := map[*plan.CTEDefinition]*view.RuleCTECommand{
			defFirst:  {Mutation: 0},
			defSecond: {Mutation: 2},
			defOther:  {Mutation: 1},
		}
		if !cteTargetReplacedByRewrite([]*plan.CTEDefinition{defFirst, defSecond}, rewrites, stmtA, 0) {
			t.Fatal("later matching definition owned by another mutation did not trigger replacement")
		}
		if cteTargetReplacedByRewrite([]*plan.CTEDefinition{defFirst, defOther}, rewrites, stmtA, 0) {
			t.Fatal("owning mutation or unrelated statement reported replacement")
		}
		if cteTargetReplacedByRewrite([]*plan.CTEDefinition{defFirst, defOther}, map[*plan.CTEDefinition]*view.RuleCTECommand{defOther: {Mutation: 5}}, stmtA, 0) {
			t.Fatal("nil rewrite for matching definition reported replacement")
		}
	})

	t.Run("no-append-returns-query-sources-without-copy", func(t *testing.T) {
		srcLeaf := exec.Leaf{Ref: ref(10), Relation: rel("src")}
		sources := []exec.Leaf{srcLeaf}

		scope := &StatementScope{}
		binding := &analyze.Binding{QuerySources: sources}
		got := cteMutationReadLeaves(scope, binding)
		if unsafe.SliceData(got) != unsafe.SliceData(sources) || len(got) != 1 || got[0].Ref != srcLeaf.Ref {
			t.Fatalf("zero-mutation no-ref path copied or altered QuerySources: got %+v", got)
		}

		replacedStmt := &parser.Delete{}
		replacedDef := &plan.CTEDefinition{Statement: replacedStmt}
		scope.ActiveMutation = -1
		scope.mutations = []StatementMutation{
			{Statement: &parser.Select{}}, // domainless LockedRef
			{Statement: replacedStmt, MutationTarget: MutationTarget{LockedRef: ref(20), LockedDescriptor: rel("replaced")}},
		}
		binding = &analyze.Binding{
			QuerySources: sources,
			CTEs:         []*plan.CTEDefinition{replacedDef},
			Rule:         analyze.RuleBinding{CTEs: view.RuleCTEsSlotOf(view.RuleCTECommands{replacedDef: {Mutation: 9}})},
		}
		got = cteMutationReadLeaves(scope, binding)
		if unsafe.SliceData(got) != unsafe.SliceData(sources) || len(got) != 1 || got[0].Ref != srcLeaf.Ref {
			t.Fatalf("all-skipped mutations copied or altered QuerySources: got %+v", got)
		}
	})

	t.Run("append-and-fallback-preserve-query-sources-spare-capacity", func(t *testing.T) {
		srcLeaf := exec.Leaf{Ref: ref(10), Relation: rel("src")}
		canary := exec.Leaf{Ref: ref(999), Relation: rel("canary"), Only: true}

		backing := make([]exec.Leaf, 1, 4)
		backing[0] = srcLeaf
		backing[:4][1] = canary
		sources := backing[:1]

		mutRel := rel("target")
		scope := &StatementScope{}
		scope.mutations = []StatementMutation{{
			Statement:      &parser.Insert{},
			MutationTarget: MutationTarget{LockedRef: ref(20), LockedDescriptor: mutRel},
		}}
		scope.StatementMutation = scope.mutations[0]
		binding := &analyze.Binding{QuerySources: sources}
		got := cteMutationReadLeaves(scope, binding)
		if unsafe.SliceData(got) == unsafe.SliceData(sources) {
			t.Fatal("mutation append aliased QuerySources backing array")
		}
		if backing[:4][1].Ref != canary.Ref || backing[:4][1].Relation != canary.Relation {
			t.Fatal("mutation append overwrote QuerySources spare capacity")
		}
		if len(got) != 2 || got[1].Ref != ref(20) || got[1].Relation != mutRel || !got[1].Only {
			t.Fatalf("unexpected mutation append leaves: %+v", got)
		}

		// Zero-length slice with spare capacity on zero-mutation fallback.
		emptyBacking := make([]exec.Leaf, 0, 2)
		emptyBacking[:2][0] = canary
		fallbackRel := rel("fallback")
		fallbackBinding := &analyze.Binding{
			QuerySources: emptyBacking[:0],
			Ref:          ref(30),
			Relation:     fallbackRel,
		}
		gotFallback := cteMutationReadLeaves(&StatementScope{}, fallbackBinding)
		if unsafe.SliceData(gotFallback) == unsafe.SliceData(emptyBacking[:2]) {
			t.Fatal("fallback append aliased QuerySources backing array")
		}
		if emptyBacking[:2][0].Ref != canary.Ref {
			t.Fatal("fallback append overwrote QuerySources spare capacity")
		}
		if len(gotFallback) != 1 || gotFallback[0].Ref != ref(30) || gotFallback[0].Relation != fallbackRel || gotFallback[0].Only {
			t.Fatalf("unexpected fallback leaves: %+v", gotFallback)
		}
	})

	t.Run("active-mutation-reads-statement-mutation-without-mutating-scope", func(t *testing.T) {
		mut0Rel := rel("m0")
		staleRel := rel("stale")
		activeRel := rel("active")
		child0 := exec.Leaf{Ref: ref(101), Relation: rel("c0")}
		child1 := exec.Leaf{Ref: ref(102), Relation: rel("c1"), Only: true}

		scope := &StatementScope{}
		scope.ActiveMutation = 1
		scope.mutations = []StatementMutation{
			{
				Statement:      &parser.Insert{},
				MutationTarget: MutationTarget{LockedRef: ref(10), LockedDescriptor: mut0Rel},
			},
			{
				Statement:      &parser.Update{},
				MutationTarget: MutationTarget{LockedRef: ref(11), LockedDescriptor: staleRel},
			},
		}
		scope.StatementMutation = StatementMutation{
			Statement:      &parser.Update{},
			MutationTarget: MutationTarget{LockedRef: ref(12), LockedDescriptor: activeRel},
			Command:        dml.Command{InheritedTargets: []exec.Leaf{child0, child1}},
		}
		savedMutations := append([]StatementMutation(nil), scope.mutations...)
		savedActive := scope.StatementMutation

		got := cteMutationReadLeaves(scope, &analyze.Binding{})
		want := []exec.Leaf{
			{Ref: ref(10), Relation: mut0Rel, Only: true},
			{Ref: ref(12), Relation: activeRel, Only: true},
			child0,
			child1,
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		if scope.ActiveMutation != 1 || !reflect.DeepEqual(scope.mutations, savedMutations) || !reflect.DeepEqual(scope.StatementMutation, savedActive) {
			t.Fatal("cteMutationReadLeaves mutated scope")
		}
	})

	t.Run("rewrite-filtering-domainless-skip-and-inherited-order", func(t *testing.T) {
		replacedStmt := &parser.Update{}
		ownerStmt := &parser.Insert{}
		deadSelectStmt := &parser.Select{}
		defFirst := &plan.CTEDefinition{Statement: replacedStmt}
		defSecond := &plan.CTEDefinition{Statement: replacedStmt}
		defOwner := &plan.CTEDefinition{Statement: ownerStmt}
		defDeadSelect := &plan.CTEDefinition{Statement: deadSelectStmt}

		ownerRel := rel("owner")
		plainRel := rel("plain")
		inh1 := exec.Leaf{Ref: ref(201), Relation: rel("inh1")}
		inh2 := exec.Leaf{Ref: ref(202), Relation: rel("inh2"), Only: true}

		scope := &StatementScope{}
		scope.ActiveMutation = -1
		scope.mutations = []StatementMutation{
			{
				// Replaced lexical target owned by mutation 2; must not add a read occurrence.
				Statement:      replacedStmt,
				MutationTarget: MutationTarget{LockedRef: ref(100), LockedDescriptor: rel("replaced")},
			},
			{
				// Domainless ref (e.g. non-modifying root SELECT).
				Statement: deadSelectStmt,
			},
			{
				// Owning mutation: rewrite.Mutation == 2 must be kept.
				Statement:      ownerStmt,
				MutationTarget: MutationTarget{LockedRef: ref(200), LockedDescriptor: ownerRel},
				Command:        dml.Command{InheritedTargets: []exec.Leaf{inh1, inh2}},
			},
			{
				// Ordinary mutation with no rewrite entry.
				Statement:      &parser.Delete{},
				MutationTarget: MutationTarget{LockedRef: ref(300), LockedDescriptor: plainRel},
			},
		}

		binding := &analyze.Binding{
			QuerySources: []exec.Leaf{{Ref: ref(50), Relation: rel("query_src")}},
			CTEs:         []*plan.CTEDefinition{defFirst, defSecond, defOwner, defDeadSelect},
			Rule: analyze.RuleBinding{
				CTEs: view.RuleCTEsSlotOf(view.RuleCTECommands{
					defFirst:  {Mutation: 0},
					defSecond: {Mutation: 2}, // later matching definition owned by another mutation
					defOwner:  {Mutation: 2},
				}),
			},
		}

		got := cteMutationReadLeaves(scope, binding)
		want := []exec.Leaf{
			{Ref: ref(50), Relation: rel("query_src")},
			{Ref: ref(200), Relation: ownerRel, Only: true},
			inh1,
			inh2,
			{Ref: ref(300), Relation: plainRel, Only: true},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
}
