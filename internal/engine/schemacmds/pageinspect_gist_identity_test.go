package schemacmds_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestPageinspectGISTIdentity(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	enginetest.RoleExecute(t, e, op, "CREATE EXTENSION pageinspect")
	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	b.Clause.AggregateClause = "SELECT"
	view := e.CatalogRead()
	for member, tc := range []struct {
		name  string
		types []sqltype.ID
		names []string
	}{
		{"gist_page_opaque_info", []sqltype.ID{3220, 3220, 20, 1009}, []string{"lsn", "nsn", "rightlink", "flags"}},
		{"gist_page_items_bytea", []sqltype.ID{21, 27, 21, 16, 17}, []string{"itemoffset", "ctid", "itemlen", "dead", "key_data"}},
		{"gist_page_items", []sqltype.ID{21, 27, 21, 16, 25}, []string{"itemoffset", "ctid", "itemlen", "dead", "keys"}},
	} {
		for _, named := range []bool{false, true} {
			args := []parser.Expr{parser.LiteralExpr{Value: parser.Value{Kind: parser.StringValue, Text: "\\x"}}}
			var labels []parser.Identifier
			signature := "17"
			slots := [6]uint8{}
			if member == 2 {
				signature = "17,2205"
				slots[1] = 1
				args = append(args, parser.LiteralExpr{Value: parser.Value{Kind: parser.StringValue, Text: "0"}})
			}
			if named {
				labels = []parser.Identifier{{Text: "page"}}
				if member == 2 {
					args[0], args[1] = args[1], args[0]
					labels = []parser.Identifier{{Text: "index_oid"}, {Text: "page"}}
					slots = [6]uint8{1, 0}
				}
			}
			raw := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: tc.name}}}, Args: args, ArgNames: labels}
			bound, err := b.BindFunctionProvider(raw)
			if err != nil {
				t.Fatal(err)
			}
			n := bound.(plan.InstalledPageinspectExpr)
			if n.Member != tc.name || n.Procedure.Signature != catalog.ProcedureSignature(signature) || n.Procedure.Display.Source != tc.name || n.RoutineReference != n.Procedure || n.Slots != slots {
				t.Fatalf("GiST identity for %s (named=%t): member=%s signature=%s source=%s same routine=%t slots=%v, want %v",
					tc.name, named, n.Member, n.Procedure.Signature, n.Procedure.Display.Source, n.RoutineReference == n.Procedure, n.Slots, slots)
			}
			parallel := byte('s')
			if member == 2 {
				parallel = 'r'
			}
			if n.Procedure.Installed.Parallel != parallel || !n.Procedure.Strict || n.Procedure.Volatility != expr.Volatile {
				t.Fatal("GiST routine properties", n.Procedure)
			}
			allowed, set := n.SourceAllowed()
			if !allowed || set != (member > 0) || n.PlanningFold() != expr.FoldNever || n.PreflightFold() != expr.PreflightChildren {
				t.Fatal("GiST evaluation contract")
			}
			d := n.ResultUsage().Type
			if d.CompositeLen() != len(tc.types) {
				t.Fatal("GiST width")
			}
			for i, id := range tc.types {
				field := d.CompositeMember(i)
				if field.Attribute != int32(i+1) || field.Name != tc.names[i] || field.Usage != view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(id)}).SQLType.Usage() {
					t.Fatal("GiST OUT identity", i, field)
				}
			}
			if allocations := testing.AllocsPerRun(100, func() {
				if err := n.ValidateArguments(n.Args); err != nil {
					panic(err)
				}
			}); allocations != 0 {
				t.Fatal("GiST validation allocated", allocations)
			}
			for _, rebuild := range []func(expr.Info, []expr.Expr) (expr.Expr, error){n.Rebuild, func(i expr.Info, c []expr.Expr) (expr.Expr, error) { return expr.Substitute(n, i, c) }} {
				children := append([]expr.Expr(nil), n.Args...)
				out, err := rebuild(n.Info, children)
				if err != nil {
					t.Fatal(err)
				}
				copy := out.(plan.InstalledPageinspectExpr)
				children[0] = nil
				if copy.Ref != n.Ref || copy.Procedure != n.Procedure || copy.Args[0] != n.Args[0] {
					t.Fatal("GiST rebuild lost immutable authority")
				}
				copy.Args[0] = nil
				if n.Args[0] == nil {
					t.Fatal("GiST child alias")
				}
			}
			fields := make([]sqltype.CompositeMember, d.CompositeLen())
			for i := range fields {
				fields[i] = d.CompositeMember(i)
			}
			fields[0].Name = "forged"
			shape, err := sqltype.RecordShape(fields)
			if err != nil {
				t.Fatal(err)
			}
			// Stored validation rebinds within the same owner; epoch rejection belongs
			// to ValidatePageinspectIdentity below, as in the existing GIN units.
			for _, mutate := range []func(*plan.InstalledPageinspectExpr){func(x *plan.InstalledPageinspectExpr) { x.Member = "brin_page_type" }, func(x *plan.InstalledPageinspectExpr) { x.Ref.Address.SubID = 1 }, func(x *plan.InstalledPageinspectExpr) { x.RoutineReference = nil }, func(x *plan.InstalledPageinspectExpr) { x.Usage = shape.Usage() }} {
				bad := n
				mutate(&bad)
				if err := stored.ValidateInstalledPageinspect(bad, view); err == nil {
					t.Fatal("forged GiST carrier accepted")
				}
			}
			if err := stored.ValidateInstalledPageinspect(n, engine.New().CatalogRead()); err == nil {
				t.Fatal("foreign GiST domain accepted")
			}
			badRef := n.Ref
			badRef.Epoch++
			if err := extension.ValidatePageinspectIdentity(view, n.Procedure, badRef); err == nil {
				t.Fatal("foreign GiST epoch accepted")
			}
			for _, mutate := range []func(*catalog.Procedure){func(p *catalog.Procedure) { p.Display.Source = "forged" }, func(p *catalog.Procedure) { p.Implementation = new(extension.PageinspectProvider) }} {
				state := catalog.CloneState(view.State())
				bad := *n.Procedure
				mutate(&bad)
				state.SetDescriptor(bad.Address(), &bad)
				if _, err := extension.ProcedureSymbol(e.Catalog.Read(state), &bad); err == nil {
					t.Fatal("forged GiST provider/source accepted")
				}
			}
			if err := stored.ValidateInstalledPageinspect(n, view); err != nil {
				t.Fatal("GiST rejection mutated original", err)
			}
		}
	}
}
