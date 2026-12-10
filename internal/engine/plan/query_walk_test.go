package plan_test

import (
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

type tagExpr struct {
	expr.Info
	tag string
}

func (tagExpr) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, nil
}

type compositeCallExpr struct {
	expr.Info
	tag  string
	args []expr.Expr
}

func (compositeCallExpr) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, nil
}

func (c compositeCallExpr) Children() []expr.Expr {
	return c.args
}

func (c compositeCallExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	return compositeCallExpr{Info: info, tag: c.tag, args: children}, nil
}

func tag(name string) expr.Expr {
	return tagExpr{tag: name}
}

func exprTag(e expr.Expr) string {
	if e == nil {
		return "<nil>"
	}
	switch v := e.(type) {
	case tagExpr:
		return v.tag
	case compositeCallExpr:
		return v.tag
	default:
		return "<other>"
	}
}

func visitTags(node plan.Node) []string {
	var seen []string
	plan.QueryExpressions(node, func(e expr.Expr) {
		seen = append(seen, exprTag(e))
	})
	return seen
}

func rewriteTags(t *testing.T, node plan.Node) []string {
	t.Helper()
	var seen []string
	out, err := plan.RewriteQueryExpressions(node, func(e expr.Expr) (expr.Expr, bool, error) {
		seen = append(seen, exprTag(e))
		return e, false, nil
	})
	if err != nil {
		t.Fatalf("unexpected rewrite error: %v", err)
	}
	if out != node {
		t.Fatalf("unchanged rewrite returned different node pointer")
	}
	return seen
}

func assertTags(t *testing.T, label string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
}

func TestQueryWalkParityAndOrder(t *testing.T) {
	t.Run("window_node", func(t *testing.T) {
		node := &plan.WindowNode{
			Child: &plan.SingletonNode{},
			Calls: []plan.WindowCall{
				{
					AnalysisOnly: true,
					Arguments:    []expr.Expr{tag("dead_arg")},
					Argument:     tag("dead_val"),
					Ordinal:      tag("dead_ord"),
					DefaultValue: tag("dead_def"),
					Filter:       tag("dead_flt"),
				},
				{
					Arguments:    []expr.Expr{tag("call_a1"), tag("call_a2")},
					Argument:     tag("call_arg"),
					Ordinal:      tag("call_ord"),
					DefaultValue: tag("call_def"),
					Filter:       tag("call_flt"),
				},
			},
			Specs: []plan.WindowSpec{
				{
					Partition: []expr.Expr{tag("inactive_part")},
					Order:     []plan.SortKey{{Expression: tag("inactive_ord")}},
					Frame:     plan.WindowFrame{Start: plan.WindowBound{Offset: tag("inactive_start")}, End: plan.WindowBound{Offset: tag("inactive_end")}},
				},
				{
					Partition: []expr.Expr{tag("part_1"), tag("part_2")},
					Order:     []plan.SortKey{{Expression: tag("ord_1")}, {Expression: tag("ord_2")}},
					Frame:     plan.WindowFrame{Start: plan.WindowBound{Offset: tag("frame_start")}, End: plan.WindowBound{Offset: tag("frame_end")}},
				},
			},
			SpecIndices: []int{0, 1},
		}
		want := []string{
			"call_a1", "call_a2", "call_arg", "call_ord", "call_def", "call_flt",
			"part_1", "part_2", "ord_1", "ord_2", "frame_start", "frame_end",
		}
		assertTags(t, "QueryExpressions", visitTags(node), want)
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), want)
	})

	t.Run("aggregate_node", func(t *testing.T) {
		call := plan.AggregateCall{
			Arguments: []expr.Expr{tag("arg_1"), tag("arg_2")},
			Direct:    []expr.Expr{tag("dir_1")},
			Order:     []plan.SortKey{{Expression: tag("ord_1")}},
			Filter:    tag("flt_1"),
		}
		node := &plan.AggregateNode{
			Child:     &plan.SingletonNode{},
			Keys:      []expr.Expr{tag("key_1")},
			Dependent: []expr.Expr{tag("dep_1")},
			Calls:     []plan.AggregateCall{call},
		}
		want := []string{"key_1", "dep_1", "arg_1", "arg_2", "dir_1", "ord_1", "flt_1"}
		assertTags(t, "QueryExpressions", visitTags(node), want)
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), want)

		var callSeen []string
		call.Expressions(func(e expr.Expr) {
			callSeen = append(callSeen, exprTag(e))
		})
		assertTags(t, "AggregateCall.Expressions", callSeen, []string{"arg_1", "arg_2", "dir_1", "ord_1", "flt_1"})
	})

	t.Run("set_project_node", func(t *testing.T) {
		call := compositeCallExpr{tag: "srf_call", args: []expr.Expr{tag("srf_a1"), tag("srf_a2")}}
		tpl := &plan.SetTemplate{
			Expressions: []expr.Expr{tag("tpl_expr")},
			Origins:     []expr.Expr{tag("tpl_orig")},
			Scalars:     []expr.Expr{tag("tpl_scalar")},
		}
		node := &plan.SetProjectNode{
			Child:    &plan.SingletonNode{},
			Calls:    []expr.Expr{call},
			Scalars:  []expr.Expr{tag("scalar_1")},
			Template: tpl,
		}
		assertTags(t, "QueryExpressions", visitTags(node), []string{
			"srf_call", "scalar_1", "tpl_expr", "tpl_orig", "tpl_scalar",
		})
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), []string{
			"srf_a1", "srf_a2", "scalar_1", "tpl_expr", "tpl_orig", "tpl_scalar",
		})

		rewritten, err := plan.RewriteQueryExpressions(node, func(e expr.Expr) (expr.Expr, bool, error) {
			if exprTag(e) == "srf_a1" {
				return tag("srf_a1_new"), true, nil
			}
			return e, false, nil
		})
		if err != nil {
			t.Fatalf("unexpected rewrite error: %v", err)
		}
		got := rewritten.(*plan.SetProjectNode)
		if got == node {
			t.Fatalf("expected new *SetProjectNode on call child rewrite")
		}
		gotCall := got.Calls[0].(compositeCallExpr)
		if exprTag(gotCall.args[0]) != "srf_a1_new" || exprTag(gotCall.args[1]) != "srf_a2" {
			t.Fatalf("unexpected rewritten call args: %v, %v", exprTag(gotCall.args[0]), exprTag(gotCall.args[1]))
		}
		if exprTag(node.Calls[0].(compositeCallExpr).args[0]) != "srf_a1" {
			t.Fatalf("original call mutated")
		}
	})

	t.Run("function_from_node", func(t *testing.T) {
		call := compositeCallExpr{tag: "fn_call", args: []expr.Expr{tag("fn_a1"), tag("fn_a2")}}
		node := &plan.FunctionFromNode{
			Calls: []expr.Expr{call},
		}
		assertTags(t, "QueryExpressions", visitTags(node), []string{"fn_call"})
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), []string{"fn_a1", "fn_a2"})

		rewritten, err := plan.RewriteQueryExpressions(node, func(e expr.Expr) (expr.Expr, bool, error) {
			if exprTag(e) == "fn_a2" {
				return tag("fn_a2_new"), true, nil
			}
			return e, false, nil
		})
		if err != nil {
			t.Fatalf("unexpected rewrite error: %v", err)
		}
		got := rewritten.(*plan.FunctionFromNode)
		gotCall := got.Calls[0].(compositeCallExpr)
		if exprTag(gotCall.args[0]) != "fn_a1" || exprTag(gotCall.args[1]) != "fn_a2_new" {
			t.Fatalf("unexpected rewritten call args: %v, %v", exprTag(gotCall.args[0]), exprTag(gotCall.args[1]))
		}
		if exprTag(node.Calls[0].(compositeCallExpr).args[1]) != "fn_a2" {
			t.Fatalf("original call mutated")
		}
	})

	t.Run("sort_node", func(t *testing.T) {
		node := &plan.SortNode{
			Child:   &plan.SingletonNode{},
			Keys:    []plan.SortKey{{Expression: tag("key_1")}, {Expression: tag("key_2")}},
			Outputs: []expr.Expr{tag("out_1"), tag("out_2")},
		}
		want := []string{"key_1", "key_2", "out_1", "out_2"}
		assertTags(t, "QueryExpressions", visitTags(node), want)
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), want)
	})

	t.Run("recursive_union_node", func(t *testing.T) {
		node := &plan.RecursiveUnionNode{
			SetNode: plan.SetNode{
				Left:             &plan.ProjectNode{Child: &plan.SingletonNode{}},
				Right:            &plan.ProjectNode{Child: &plan.SingletonNode{}},
				LeftExpressions:  []expr.Expr{tag("left_1")},
				RightExpressions: []expr.Expr{tag("right_1")},
			},
			Cycle: &plan.CycleRecipe{
				Mark:     tag("cycle_mark"),
				Fallback: tag("cycle_fallback"),
			},
		}
		want := []string{"left_1", "right_1", "cycle_mark", "cycle_fallback"}
		assertTags(t, "QueryExpressions", visitTags(node), want)
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), want)
	})

	t.Run("project_node", func(t *testing.T) {
		node := &plan.ProjectNode{
			Child:               &plan.SingletonNode{},
			Expressions:         []expr.Expr{tag("proj_1")},
			AnalysisExpressions: []expr.Expr{tag("analysis_1")},
		}
		want := []string{"proj_1", "analysis_1"}
		assertTags(t, "QueryExpressions", visitTags(node), want)
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), want)
	})
}

func TestQueryWalkNilSemantics(t *testing.T) {
	t.Run("limit_node", func(t *testing.T) {
		node := &plan.LimitNode{
			Child:  &plan.SingletonNode{},
			Offset: nil,
			Count:  tag("count_1"),
		}
		assertTags(t, "QueryExpressions", visitTags(node), []string{"<nil>", "count_1"})
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), []string{"count_1"})
	})

	t.Run("filter_node", func(t *testing.T) {
		node := &plan.FilterNode{
			Child:     &plan.SingletonNode{},
			Predicate: nil,
		}
		assertTags(t, "QueryExpressions", visitTags(node), []string{"<nil>"})
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), nil)
	})

	t.Run("window_node", func(t *testing.T) {
		node := &plan.WindowNode{
			Child: &plan.SingletonNode{},
			Calls: []plan.WindowCall{
				{Arguments: []expr.Expr{tag("arg_1")}},
			},
			Specs: []plan.WindowSpec{
				{Partition: []expr.Expr{tag("part_1")}},
			},
			SpecIndices: []int{0},
		}
		assertTags(t, "QueryExpressions", visitTags(node), []string{
			"arg_1", "<nil>", "<nil>", "<nil>", "<nil>",
			"part_1", "<nil>", "<nil>",
		})
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), []string{"arg_1", "part_1"})
	})

	t.Run("aggregate_node", func(t *testing.T) {
		node := &plan.AggregateNode{
			Child: &plan.SingletonNode{},
			Calls: []plan.AggregateCall{
				{Arguments: []expr.Expr{tag("arg_1")}, Filter: nil},
			},
		}
		assertTags(t, "QueryExpressions", visitTags(node), []string{"arg_1", "<nil>"})
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), []string{"arg_1"})
	})
}

func TestQueryWalkCopyOnWriteAndControlFlow(t *testing.T) {
	t.Run("unchanged_preserves_pointers_and_backing", func(t *testing.T) {
		tpl := &plan.SetTemplate{
			Expressions: []expr.Expr{tag("tpl_e")},
			Origins:     []expr.Expr{tag("tpl_o")},
			Scalars:     []expr.Expr{tag("tpl_s")},
		}
		node := &plan.SetProjectNode{
			Child:    &plan.SingletonNode{},
			Calls:    []expr.Expr{compositeCallExpr{tag: "c", args: []expr.Expr{tag("a")}}},
			Scalars:  []expr.Expr{tag("s")},
			Template: tpl,
		}
		out, err := plan.RewriteQueryExpressions(node, func(e expr.Expr) (expr.Expr, bool, error) {
			return e, false, nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got := out.(*plan.SetProjectNode)
		if got != node || got.Template != tpl || &got.Calls[0] != &node.Calls[0] || &got.Scalars[0] != &node.Scalars[0] {
			t.Fatalf("unchanged rewrite copied node or backing slices")
		}
	})

	t.Run("targeted_change_copies_only_modified_branch", func(t *testing.T) {
		leftChild := &plan.ProjectNode{
			Child:       &plan.SingletonNode{},
			Expressions: []expr.Expr{tag("left_keep")},
		}
		rightChild := &plan.ProjectNode{
			Child:       &plan.SingletonNode{},
			Expressions: []expr.Expr{tag("right_change"), tag("right_keep")},
		}
		join := &plan.JoinNode{
			Left:      leftChild,
			Right:     rightChild,
			Predicate: tag("pred_keep"),
			Merges:    []expr.Expr{tag("merge_keep")},
		}
		out, err := plan.RewriteQueryExpressions(join, func(e expr.Expr) (expr.Expr, bool, error) {
			if exprTag(e) == "right_change" {
				return tag("right_updated"), true, nil
			}
			return e, false, nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got := out.(*plan.JoinNode)
		if got == join {
			t.Fatalf("expected copied *JoinNode")
		}
		if got.Left != leftChild {
			t.Fatalf("untouched left child was copied")
		}
		if &got.Merges[0] != &join.Merges[0] {
			t.Fatalf("untouched Merges slice was copied")
		}
		gotRight := got.Right.(*plan.ProjectNode)
		if gotRight == rightChild {
			t.Fatalf("modified right child was not copied")
		}
		if exprTag(gotRight.Expressions[0]) != "right_updated" || exprTag(gotRight.Expressions[1]) != "right_keep" {
			t.Fatalf("unexpected right expressions: %v, %v", exprTag(gotRight.Expressions[0]), exprTag(gotRight.Expressions[1]))
		}
		if exprTag(rightChild.Expressions[0]) != "right_change" {
			t.Fatalf("original right child mutated")
		}
	})

	t.Run("first_error_short_circuits", func(t *testing.T) {
		sentinel := errors.New("stop")
		node := &plan.ValuesNode{
			Rows: [][]expr.Expr{
				{tag("r0_0"), tag("r0_1")},
				{tag("r1_0")},
			},
		}
		var seen []string
		out, err := plan.RewriteQueryExpressions(node, func(e expr.Expr) (expr.Expr, bool, error) {
			name := exprTag(e)
			seen = append(seen, name)
			if name == "r0_0" {
				return nil, false, sentinel
			}
			return e, false, nil
		})
		if !errors.Is(err, sentinel) || out != nil {
			t.Fatalf("got (%v, %v), want (nil, %v)", out, err, sentinel)
		}
		assertTags(t, "short-circuit seen", seen, []string{"r0_0"})
	})

	t.Run("rewrite_node_hook_short_circuits", func(t *testing.T) {
		child := &plan.FilterNode{Child: &plan.SingletonNode{}, Predicate: tag("inner_pred")}
		root := &plan.ProjectNode{Child: child, Expressions: []expr.Expr{tag("outer_expr")}}
		replacement := &plan.SingletonNode{}

		exprCalled := false
		out, err := plan.RewriteQueryExpressions(root, func(e expr.Expr) (expr.Expr, bool, error) {
			exprCalled = true
			return e, false, nil
		}, func(n plan.Node) (plan.Node, error) {
			if n == root {
				return replacement, nil
			}
			return n, nil
		})
		if err != nil || out != replacement || exprCalled {
			t.Fatalf("hook replacement failed: out=%v err=%v exprCalled=%v", out, err, exprCalled)
		}

		sentinel := errors.New("hook failure")
		out, err = plan.RewriteQueryExpressions(root, func(e expr.Expr) (expr.Expr, bool, error) {
			exprCalled = true
			return e, false, nil
		}, func(n plan.Node) (plan.Node, error) {
			return nil, sentinel
		})
		if !errors.Is(err, sentinel) || out != nil || exprCalled {
			t.Fatalf("hook error failed: out=%v err=%v exprCalled=%v", out, err, exprCalled)
		}
	})

	t.Run("worktable_scan_opaque", func(t *testing.T) {
		inner := &plan.FilterNode{Child: &plan.SingletonNode{}, Predicate: tag("hidden_pred")}
		node := &plan.WorktableScanNode{
			DerivedNode: plan.DerivedNode{
				Query: &plan.Query{Root: inner},
			},
		}
		assertTags(t, "QueryExpressions", visitTags(node), nil)
		assertTags(t, "RewriteQueryExpressions", rewriteTags(t, node), nil)
	})

	t.Run("unknown_node", func(t *testing.T) {
		unknown := plan.QuerySchema{}
		assertTags(t, "QueryExpressions", visitTags(unknown), nil)
		out, err := plan.RewriteQueryExpressions(unknown, func(e expr.Expr) (expr.Expr, bool, error) {
			return e, false, nil
		})
		if out != nil || err == nil || err.Error() != "stuntgres: invalid query expression rewrite node plan.QuerySchema" {
			t.Fatalf("unexpected result for unknown node: out=%v err=%v", out, err)
		}
	})
}
