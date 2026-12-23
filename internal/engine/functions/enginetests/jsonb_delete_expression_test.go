package enginetests_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func TestJSONBDeleteRetagAndReconstruction(t *testing.T) {
	ctx, eng := context.Background(), engine.New()
	view := eng.CatalogRead()
	for _, tc := range []struct {
		q, want  string
		expanded bool
		labels   []string
		// toggled is whether the node stays valid with Variadic inverted.
		toggled bool
	}{
		{`SELECT jsonb_delete('{"a":1,"b":2}','a')`, `{"b": 2}`, false, nil, true},
		{`SELECT jsonb_delete('{"a":1,"b":2}','a','z',NULL)`, `{"b": 2}`, true, nil, false},
		{`SELECT jsonb_delete(from_json => '{"a":1,"b":2}',VARIADIC path_elems => '{b}'::text[])`, `{"a": 1}`, false, []string{"from_json", "path_elems"}, false},
	} {
		t.Run(tc.q, func(t *testing.T) {
			b := enginetest.ExpressionBinder(t, ctx, eng, sqltype.InputEnvironment{}, nil)
			original := jsonbSetUnitBind(t, b, tc.q).(functions.JSONBDelete)
			if err := original.Validate(); err != nil || original.Expanded() != tc.expanded {
				t.Fatal(original, err)
			}
			fresh := jsonObjectUnitTypes()
			next, changed, err := stored.RetagTypes(view, original, func(d *sqltype.Descriptor) *sqltype.Descriptor { return fresh[d.ID()] })
			if err != nil || !changed {
				t.Fatal(next, changed, err)
			}
			n := next.(functions.JSONBDelete)
			for i, arg := range n.Args {
				if arg.ResultUsage().Type != fresh[original.Args[i].ResultUsage().Type.ID()] {
					t.Fatal("lost exact owner", i)
				}
			}
			value, err := n.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
			if err != nil || value.Type() != fresh[sqltype.JSONB] {
				t.Fatal(value, err)
			}
			if text, err := fresh[sqltype.JSONB].Output(ctx, value); err != nil || text != tc.want {
				t.Fatal(text, err)
			}
			spec, err := n.Render()
			if err != nil || spec.Form != expr.FormCall || spec.Variadic != original.Variadic || len(spec.Args) != len(original.Args) {
				t.Fatal("replay presentation", spec, err)
			}
			for i, label := range tc.labels {
				if spec.Args[i].Label != label {
					t.Fatal("lost label", spec.Args)
				}
			}
			mapped, err := stored.RemapExpression(original, func(ref ids.ObjectRef) ids.ObjectRef { return ref }, nil)
			if err != nil || !analyze.SameGroupExpression(original, mapped) {
				t.Fatal(mapped, err)
			}
			if _, err := original.Rebuild(original.Info, original.Args[:1]); err == nil {
				t.Fatal("lost key admitted")
			}
			bad := original
			bad.Variadic = !bad.Variadic
			if err := bad.Validate(); (err == nil) != tc.toggled {
				t.Fatal("inverted VARIADIC", err)
			}
			if !tc.expanded && tc.labels == nil {
				labelled := original
				labelled.Variadic, labelled.Labels = true, []string{"", "path_elems"}
				if err := labelled.Validate(); err == nil {
					t.Fatal("label admitted on a key that is not an array")
				}
			}
		})
	}
}
