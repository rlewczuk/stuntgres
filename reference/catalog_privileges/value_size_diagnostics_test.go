package reference_test

import (
	"strings"
	"testing"
	"stuntgres/reference/fixture"
)

func TestReferenceValueSizeDiagnostics(t *testing.T) {
	p:=fixture.NewScenario(t)
	p.Step(t,fixture.Exec("CREATE TABLE value_size_cells(id integer,t text)",0))
	p.Step(t,fixture.Exec("INSERT INTO value_size_cells VALUES(1,'abc')",1))
	for _,name:=range valueSizeNames {
		for _,prepared:=range []bool{false,true} {
			for _,tc:=range []struct{query string;diagnostic fixture.Diagnostic;stage string}{
				{"SELECT "+name+"()",fixture.Diagnostic{Code:"42883",Message:"function "+name+"() does not exist",Hint:"No function matches the given name and argument types. You might need to add explicit type casts.",Position:fixture.Position(8)},"prepare"},
				{"SELECT "+name+"(NULL,NULL)",fixture.Diagnostic{Code:"42883",Message:"function "+name+"(unknown, unknown) does not exist",Hint:"No function matches the given name and argument types. You might need to add explicit type casts.",Position:fixture.Position(8)},"prepare"},
				{"SELECT "+name+"(1,true)",fixture.Diagnostic{Code:"42883",Message:"function "+name+"(integer, boolean) does not exist",Hint:"No function matches the given name and argument types. You might need to add explicit type casts.",Position:fixture.Position(8)},"prepare"},
				{"SELECT public."+name+"(1)",fixture.Diagnostic{Code:"42883",Message:"function public."+name+"(integer) does not exist",Hint:"No function matches the given name and argument types. You might need to add explicit type casts.",Position:fixture.Position(8)},"prepare"},
				{"SELECT absent_schema."+name+"(1)",fixture.Diagnostic{Code:"3F000",Message:`schema "absent_schema" does not exist`,Position:fixture.Position(8)},"prepare"},
				{"SELECT "+name+"(missing_payload) FROM value_size_cells",fixture.Diagnostic{Code:"42703",Message:`column "missing_payload" does not exist`,Position:fixture.Position(9+len(name))},"prepare"},
				{"/*é*/ SELECT "+name+"(missing_payload) FROM value_size_cells",fixture.Diagnostic{Code:"42703",Message:`column "missing_payload" does not exist`,Position:fixture.Position(15+len(name))},"prepare"},
				{"SELECT "+name+"('bad'::integer)",fixture.Diagnostic{Code:"22P02",Message:`invalid input syntax for type integer: "bad"`,Position:fixture.Position(9+len(name))},"prepare"},
				{"SELECT "+name+"(1/0)",fixture.Diagnostic{Code:"22012",Message:"division by zero"},"execute"},
				{"SELECT "+name+"(*)",fixture.Diagnostic{Code:"42883",Message:"function "+name+"() does not exist",Hint:"No function matches the given name and argument types. You might need to add explicit type casts.",Position:fixture.Position(8)},"prepare"},
			} {
				s:=fixture.ImplicitError(tc.query,tc.diagnostic);s.SelectRows=true;s.Prepared=prepared
				if prepared { s.ErrorStage=tc.stage }
				p.Step(t,s)
			}
			// A boolean, array and composite are all valid ANY calls. The NULL
			// result inspectors must still demand division/conversion failures.
			for _,expression:=range []string{"true","'{1,2}'::integer[]","ROW(1::integer)"} {
				var value any
				if name=="pg_column_size" { value=int64(1);if strings.HasPrefix(expression,"'") { value=int64(32) };if strings.HasPrefix(expression,"ROW") { value=int64(28) } }
				s:=fixture.Select("SELECT "+name+"("+expression+") AS v",[]string{"v"},[]string{map[string]string{"pg_column_size":"INT4","pg_column_compression":"TEXT","pg_column_toast_chunk_id":"OID"}[name]},[][]any{{value}});s.Prepared=prepared;p.Step(t,s)
			}
		}
	}
	p.Step(t,fixture.Select("SELECT id,t FROM value_size_cells ORDER BY id",[]string{"id","t"},[]string{"INT4","TEXT"},[][]any{{int64(1),"abc"}}))
}
