package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// Each row owns a fully instantiated release expression under a checked RETURN
// Query. No expected field is obtained from StructuralOutput or a native codec.
func TestReferenceNodeTreeExactRepresentationExpressions(t *testing.T) {
	param := fixture.NodeTreeParameter(1, 23, 0)
	one := fixture.NodeTreeIntOne
	for _, tc := range []struct{ name, inputs, result, expression, payload string }{
		{"parameter", "x integer", "integer", "$1", param},
		{"repeated_parameter", "x integer", "integer", "$1+$1", fixture.NodeTreeIntOp(551, 23, param, param)},
		{"operator", "x integer", "integer", "x+1", fixture.NodeTreeIntOp(551, 23, param, one)},
		{"current_timestamp", "", "timestamptz", "CURRENT_TIMESTAMP(2)", fixture.NodeTreeTimestamp},
		{"null_test", "x integer", "boolean", "x IS NULL", "{NULLTEST :arg " + param + " :nulltesttype 0 :argisrow false :location -1}"},
		{"not_null_test", "x integer", "boolean", "x IS NOT NULL", "{NULLTEST :arg " + param + " :nulltesttype 1 :argisrow false :location -1}"},
		{"truth_test", "x boolean", "boolean", "x IS TRUE", "{BOOLEANTEST :arg " + fixture.NodeTreeParameter(1, 16, 0) + " :booltesttype 0 :location -1}"},
		{"logical", "x boolean", "boolean", "(NOT x)", "{BOOLEXPR :boolop not :args (" + fixture.NodeTreeParameter(1, 16, 0) + ") :location -1}"},
		{"distinct", "x integer", "boolean", "x IS DISTINCT FROM 1", "{DISTINCTEXPR :opno 96 :opfuncid 65 :opresulttype 16 :opretset false :opcollid 0 :inputcollid 0 :args (" + param + " " + one + ") :location -1}"},
		{"nullif", "x integer", "integer", "NULLIF(x,1)", "{NULLIFEXPR :opno 96 :opfuncid 65 :opresulttype 23 :opretset false :opcollid 0 :inputcollid 0 :args (" + param + " " + one + ") :location -1}"},
		{"coalesce", "x integer", "integer", "COALESCE(x,1)", "{COALESCEEXPR :coalescetype 23 :coalescecollid 0 :args (" + param + " " + one + ") :location -1}"},
		{"greatest", "x integer", "integer", "GREATEST(x,1)", "{MINMAXEXPR :minmaxtype 23 :minmaxcollid 0 :inputcollid 0 :op 0 :args (" + param + " " + one + ") :location -1}"},
		{"least", "x integer", "integer", "LEAST(x,1)", "{MINMAXEXPR :minmaxtype 23 :minmaxcollid 0 :inputcollid 0 :op 1 :args (" + param + " " + one + ") :location -1}"},
		{"array", "x integer", "integer[]", "ARRAY[x,1]", "{ARRAYEXPR :array_typeid 1007 :array_collid 0 :element_typeid 23 :elements (" + param + " " + one + ") :multidims false :list_start -1 :list_end -1 :location -1}"},
		{"row", "x integer", "record", "ROW(x,1)", "{ROWEXPR :args (" + param + " " + one + ") :row_typeid 2249 :row_format 2 :colnames (\"f1\" \"f2\") :location -1}"},
		{"case", "x integer", "integer", "CASE WHEN x>1 THEN x ELSE 1 END", "{CASEEXPR :casetype 23 :casecollid 0 :arg <> :args ({CASEWHEN :expr " + fixture.NodeTreeIntOp(521, 16, param, one) + " :result " + param + " :location -1}) :defresult " + one + " :location -1}"},
		{"text_function", "x text", "text", "lower(x)", fixture.NodeTreeFunction(870, 25, 100, 100, fixture.NodeTreeParameter(1, 25, 100))},
		{"json_scalar", "", "json", "JSON_SCALAR(1)", "{JSONCONSTRUCTOREXPR :type 6 :args (" + one + ") :func <> :coercion <> :returning {JSONRETURNING :format {JSONFORMAT :format_type 1 :encoding 0 :location -1} :typid 114 :typmod -1} :absent_on_null false :unique false :location -1}"},
		{"xml_pi", "", "xml", "XMLPI(NAME x)", "{XMLEXPR :op 4 :name x :named_args <> :arg_names <> :args <> :xmloption 0 :indent false :type 142 :typmod -1 :location -1}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					q := "CREATE FUNCTION nte_expression(" + tc.inputs + ") RETURNS " + tc.result + " RETURN " + tc.expression
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(q, 0))
					fixture.NodeTreeRoutes(t, p, b, "SELECT prosqlbody FROM pg_proc WHERE proname='nte_expression'", fixture.NodeTreeReturn(tc.payload), nil, "")
				})
			}
		})
	}
}

func TestReferenceNodeTreeExactRepresentationCheckedBodies(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("CREATE FUNCTION nte_atomic() RETURNS integer BEGIN ATOMIC SELECT 1; END", 0))
			fixture.NodeTreeRoutes(t, p, b, "SELECT prosqlbody FROM pg_proc WHERE proname='nte_atomic'", "(("+fixture.NodeTreeSelect(fixture.NodeTreeIntOne)+"))", nil, "")
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT nte_atomic() AS v", []string{"v"}, []string{"INT4"}, [][]any{{int64(1)}}))
		})
	}
}
