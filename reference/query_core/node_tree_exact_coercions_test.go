package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func nteRoutineExpression(t *testing.T, inputs, result, expression, payload string) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("CREATE FUNCTION nte_expression("+inputs+") RETURNS "+result+" RETURN "+expression, 0))
			fixture.NodeTreeRoutes(t, p, b, "SELECT prosqlbody FROM pg_proc WHERE proname='nte_expression'", fixture.NodeTreeReturn(payload), nil, "")
		})
	}
}

func TestReferenceNodeTreeExactRepresentationCoercions(t *testing.T) {
	p := fixture.NodeTreeParameter(1, 23, 0)
	text := fixture.NodeTreeParameter(1, 25, 100)
	array := fixture.NodeTreeParameter(1, 1007, 0)
	one := fixture.NodeTreeIntOne
	two := fixture.NodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0")
	values := "{ARRAYEXPR :array_typeid 1007 :array_collid 0 :element_typeid 23 :elements (" + one + " " + two + ") :multidims false :list_start -1 :list_end -1 :location -1}"
	cast := func(child string, format string) string {
		return strings.Replace(fixture.NodeTreeFunction(481, 20, 0, 0, child), ":funcformat 0", ":funcformat "+format, 1)
	}
	for _, tc := range []struct{ name, inputs, result, expression, payload string }{
		{"cast", "x integer", "bigint", "x::bigint", cast(p, "1")},
		{"io_cast", "x text", "integer", "x::integer", "{COERCEVIAIO :arg " + text + " :resulttype 23 :resultcollid 0 :coerceformat 1 :location -1}"},
		{"relabel", "x varchar", "text", "x::text", "{RELABELTYPE :arg " + fixture.NodeTreeParameter(1, 1043, 100) + " :resulttype 25 :resulttypmod -1 :resultcollid 100 :relabelformat 1 :location -1}"},
		{"collate", "x text", "text", "x COLLATE \"C\"", "{COLLATEEXPR :arg " + text + " :collOid 950 :location -1}"},
		{"array_element", "x integer[]", "integer", "x[1]", "{SUBSCRIPTINGREF :refcontainertype 1007 :refelemtype 23 :refrestype 23 :reftypmod -1 :refcollid 0 :refupperindexpr (" + one + ") :reflowerindexpr <> :refexpr " + array + " :refassgnexpr <>}"},
		{"array_slice", "x integer[]", "integer[]", "x[1:1]", "{SUBSCRIPTINGREF :refcontainertype 1007 :refelemtype 23 :refrestype 1007 :reftypmod -1 :refcollid 0 :refupperindexpr (" + one + ") :reflowerindexpr (" + one + ") :refexpr " + array + " :refassgnexpr <>}"},
		{"array_cast", "x integer[]", "bigint[]", "x::bigint[]", "{ARRAYCOERCEEXPR :arg " + array + " :elemexpr " + cast("{CASETESTEXPR :typeId 23 :typeMod -1 :collation 0}", "1") + " :resulttype 1016 :resulttypmod -1 :resultcollid 0 :coerceformat 1 :location -1}"},
		{"in_list", "x integer", "boolean", "x IN(1,2)", "{SCALARARRAYOPEXPR :opno 96 :opfuncid 65 :hashfuncid 0 :negfuncid 0 :useOr true :inputcollid 0 :args (" + p + " " + values + ") :location -1}"},
		{"array_any", "x integer", "boolean", "x=ANY(ARRAY[1,2])", "{SCALARARRAYOPEXPR :opno 96 :opfuncid 65 :hashfuncid 0 :negfuncid 0 :useOr true :inputcollid 0 :args (" + p + " " + values + ") :location -1}"},
		{"array_all", "x integer", "boolean", "x=ALL(ARRAY[1,2])", "{SCALARARRAYOPEXPR :opno 96 :opfuncid 65 :hashfuncid 0 :negfuncid 0 :useOr false :inputcollid 0 :args (" + p + " " + values + ") :location -1}"},
		{"row_compare", "x integer", "boolean", "ROW(x,1)<ROW(1,x)", "{ROWCOMPAREEXPR :cmptype 1 :opnos (o 97 97) :opfamilies (o 1976 1976) :inputcollids (o 0 0) :largs (" + p + " " + one + ") :rargs (" + one + " " + p + ")}"},
		{"simple_case", "x integer", "integer", "CASE x WHEN 1 THEN x ELSE 1 END", "{CASEEXPR :casetype 23 :casecollid 0 :arg " + p + " :args ({CASEWHEN :expr " + fixture.NodeTreeIntOp(96, 16, "{CASETESTEXPR :typeId 23 :typeMod -1 :collation 0}", one) + " :result " + p + " :location -1}) :defresult " + one + " :location -1}"},
	} {
		t.Run(tc.name, func(t *testing.T) { nteRoutineExpression(t, tc.inputs, tc.result, tc.expression, tc.payload) })
	}
}
