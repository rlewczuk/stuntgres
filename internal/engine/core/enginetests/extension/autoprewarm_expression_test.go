package extension_test

import (
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func TestAutoprewarmExpressionIdentity(t *testing.T) {
	e := engine.New()
	ext := prewarmInstalled(t, e)
	view := e.CatalogRead()
	foreign := engine.New()
	enginetest.Run(t, foreign, "CREATE SCHEMA shift_autoprewarm_identities")
	foreignExt := prewarmInstalled(t, foreign)
	retain := func(d *sqltype.Descriptor) *sqltype.Descriptor { return d }

	for _, tc := range []struct {
		name string
		kind functions.AutoprewarmKind
		typ  sqltype.ID
		slot int
	}{
		{"autoprewarm_start_worker", functions.AutoprewarmStart, sqltype.Void, 1},
		{"autoprewarm_dump_now", functions.AutoprewarmDump, sqltype.Int8, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binder := enginetest.ExpressionBinder(t, t.Context(), e, sqltype.InputEnvironment{}, nil)
			binder.Clause.AggregateClause = "FROM"
			binder.Query.Namespace = &analyze.QueryNamespace{}
			node, err := binder.BindFunctionSource(enginetest.FunctionCall(tc.name))
			if err != nil {
				t.Fatal(err)
			}
			n := node.(plan.InstalledAutoprewarmExpr)
			p := view.MustProcedure(ext.Members[tc.slot])
			ref := view.Domain().Ref(view.Epoch(), p.Address())
			typ, _ := view.LookupType(tc.typ)
			if n.Kind != tc.kind || n.Procedure != p || n.RoutineReference != p || n.Ref != ref || n.ResultUsage() != typ.Usage() {
				t.Fatal("binder lost the exact declaration, reference or result type", n)
			}
			if len(n.Children()) != 0 || n.PlanningFold() != expr.FoldNever || exec.PlannedVolatility(n) != expr.Volatile ||
				!n.Properties().StageDependent || plan.GenerationImmutable(n) || !exec.StrictScalarFunctionSource(n) ||
				!analyze.ClosedPgstattupleDefault(n, view) {
				t.Fatal("lost volatile strict scalar semantics", n)
			}
			written, ok, err := n.Written(expr.WrittenFunction)
			if err != nil || !ok || written.Count != 0 || len(written.Args) != 0 {
				t.Fatal("unexpected zero-input written form", written, ok, err)
			}

			info := expr.InfoOf(n)
			rebuilds := []func() (expr.Expr, error){
				func() (expr.Expr, error) { return n.Rebuild(info, nil) },
				func() (expr.Expr, error) { return expr.Substitute(n, info, nil) },
				func() (expr.Expr, error) { return n.Rereference(n.ReferenceOperands(), ref, nil) },
			}
			for _, rebuild := range rebuilds {
				copy, err := rebuild()
				if err != nil || !n.SameSourceOccurrence(copy) || expr.InfoOf(copy) != info {
					t.Fatal("reconstruction lost original call identity or provenance", copy, err)
				}
			}
			otherOccurrence := n
			otherOccurrence.Occurrence++
			wrongKind := n
			wrongKind.Kind = 255
			if n.SameSourceOccurrence(otherOccurrence) || !n.SameGroup(otherOccurrence, nil, false) || n.SameGroup(wrongKind, nil, false) {
				t.Fatal("source occurrence and structural equality conflated distinct calls")
			}
			if _, err := n.Rebuild(info, []expr.Expr{n}); err == nil {
				t.Fatal("rebuild accepted an operand")
			}
			if _, err := n.Rereference(expr.ReferenceOperands{Count: 1, Inline: [8]expr.Expr{n}}, ref, nil); err == nil {
				t.Fatal("reference remap accepted an operand")
			}
			lost := info
			lost.RoutineReference = nil
			if _, err := expr.Substitute(n, lost, nil); err == nil {
				t.Fatal("substitution accepted a missing procedure capability")
			}
			if _, changed, err := stored.RetagTypes(view, n, retain); err != nil || changed {
				t.Fatal("identity retag did not preserve the original immutable expression", changed, err)
			}

			forgedType := *typ
			for _, bad := range []struct {
				name   string
				change func(*plan.InstalledAutoprewarmExpr)
			}{
				{"kind", func(n *plan.InstalledAutoprewarmExpr) { n.Kind = 255 }},
				{"oid", func(n *plan.InstalledAutoprewarmExpr) { n.Ref.Address.ObjectID++ }},
				{"epoch", func(n *plan.InstalledAutoprewarmExpr) { n.Ref.Epoch++ }},
				{"domain", func(n *plan.InstalledAutoprewarmExpr) { n.Ref = foreign.CatalogRead().Domain().Ref(ref.Epoch, ref.Address) }},
				{"flags", func(n *plan.InstalledAutoprewarmExpr) { n.Property.StageDependent = false }},
				{"result generation", func(n *plan.InstalledAutoprewarmExpr) { n.Usage = forgedType.Usage() }},
				{"procedure", func(n *plan.InstalledAutoprewarmExpr) { n.Procedure = nil }},
				{"routine reference", func(n *plan.InstalledAutoprewarmExpr) { n.RoutineReference = nil }},
			} {
				forged := n
				bad.change(&forged)
				if _, _, err := stored.RetagTypes(view, forged, retain); err == nil {
					t.Fatal("retag admitted forged", bad.name)
				}
				if _, _, err := stored.RetagTypes(view, forged, func(*sqltype.Descriptor) *sqltype.Descriptor { return typ }); err == nil {
					t.Fatal("destination type mapping laundered forged", bad.name)
				}
				if _, err := (stored.Deparser{Catalog: view}).SQL(t.Context(), forged, stored.DeparseParent{}); err == nil {
					t.Fatal("render admitted forged", bad.name)
				}
			}
			for _, bad := range []struct {
				name   string
				change func(*catalog.Procedure)
			}{
				{"strictness", func(p *catalog.Procedure) { p.Strict = false }},
				{"set flag", func(p *catalog.Procedure) { p.Installed.ReturnsSet = true }},
				{"parallel flag", func(p *catalog.Procedure) { p.Installed.Parallel = 's' }},
				{"signature", func(p *catalog.Procedure) { p.Signature = "20" }},
				{"result", func(p *catalog.Procedure) { p.Result = 23 }},
				{"origin slot", func(p *catalog.Procedure) { origin := *p.Origin; origin.Declaration = 0; p.Origin = &origin }},
			} {
				state := catalog.CloneState(view.State())
				forged := *p
				bad.change(&forged)
				state.UnbindName(catalog.DescriptorNameKey(p))
				state.SetDescriptor(forged.Address(), &forged)
				state.BindName(catalog.DescriptorNameKey(&forged), forged.Address())
				call := n.Autoprewarm
				call.RoutineReference = &forged
				if err := extension.ValidateAutoprewarmCall(e.Catalog.Read(state), &forged, call); err == nil {
					t.Fatal("validator admitted forged", bad.name)
				}
			}
			var deps []ids.ObjectRef
			text, err := (stored.ScalarRenderer{Dependencies: &deps}).SQL(t.Context(), view, n)
			if err != nil || text != `"public"."`+tc.name+`"()` || !slices.Contains(deps, ref) {
				t.Fatal("stored scalar rendering lost current name or dependency", text, deps, err)
			}
			if tc.kind == functions.AutoprewarmDump {
				manual := prewarmExpression(t, e).PgPrewarm
				manual.RoutineReference = p // The dump also returns bigint.
				if extension.ValidatePgPrewarmCall(view, p, manual) == nil {
					t.Fatal("manual prewarm accepted the incompatible released dump symbol")
				}
			}
		})
	}

	enginetest.Run(t, e, "CREATE VIEW autoprewarm_shape AS SELECT autoprewarm_dump_now() AS dumped")
	originalView := e.CatalogRead()
	old, oldCall := autoprewarmViewCall(t, e, originalView)
	if _, err := foreign.ReplaceCatalog(t.Context(), e, originalView); err != nil {
		t.Fatal(err)
	}
	currentView := foreign.CatalogRead()
	next, nextCall := autoprewarmViewCall(t, foreign, currentView)
	current := currentView.MustProcedure(foreignExt.Members[2])
	if old == next || old.Query() == next.Query() || oldCall.Ref.Domain() == nextCall.Ref.Domain() ||
		oldCall.Ref.Epoch == nextCall.Ref.Epoch || oldCall.Ref.Address == nextCall.Ref.Address ||
		nextCall.Ref.Address != current.Address() || nextCall.RoutineReference != nextCall.Procedure ||
		nextCall.Procedure == oldCall.Procedure || nextCall.Procedure.Owner != current.Owner ||
		nextCall.Kind != oldCall.Kind || oldCall.Kind != functions.AutoprewarmDump {
		t.Fatal("cross-domain replacement did not remint the selected call", oldCall, nextCall)
	}
	if _, err := (stored.Deparser{Catalog: currentView}).SQL(t.Context(), oldCall, stored.DeparseParent{}); err == nil {
		t.Fatal("original owner authority accepted in the replacement catalog")
	}
	if _, err := (stored.Deparser{Catalog: originalView}).SQL(t.Context(), oldCall, stored.DeparseParent{}); err != nil {
		t.Fatal("replacement modified the original accepted declaration shape", err)
	}
	if _, err := (stored.Deparser{Catalog: currentView}).SQL(t.Context(), nextCall, stored.DeparseParent{}); err != nil {
		t.Fatal("replacement failed to render the reminted expression", err)
	}
}

func autoprewarmViewCall(t *testing.T, e *core.Engine, view catalog.Read) (*stored.View, plan.InstalledAutoprewarmExpr) {
	t.Helper()
	ref := enginetest.CatalogRef(t, e, view, "autoprewarm_shape")
	def := stored.ViewOf(view.MustRelation(ref.Address))
	node := def.Query().Root.(*plan.ProjectNode).Expressions[0].(plan.InstalledAutoprewarmExpr)
	dep := catalog.ExpressionDependency{Ref: node.Ref, Revision: node.Procedure.Revision()}
	if !slices.Contains(def.Dependencies(), dep) {
		t.Fatal("stored view omitted the exact procedure dependency", dep, def.Dependencies())
	}
	for _, ref := range def.RoutineRefs() {
		if ref == node.Ref {
			return def, node
		}
	}
	t.Fatal("stored view omitted the genuine written routine reference", node.Ref)
	return nil, plan.InstalledAutoprewarmExpr{}
}
