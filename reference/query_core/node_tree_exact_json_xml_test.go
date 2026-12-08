package reference_test

import (
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func nteJSONBehavior(kind int, expression string, coerce bool) string {
	return fmt.Sprintf("{JSONBEHAVIOR :btype %d :expr %s :coerce %t :location -1}", kind, expression, coerce)
}
func nteJSONPath(op int, result int, collation int, empty, onError string, io, omit bool) string {
	return fmt.Sprintf("{JSONEXPR :op %d :column_name <> :formatted_expr %s :format {JSONFORMAT :format_type 0 :encoding 0 :location -1} :path_spec %s :returning {JSONRETURNING :format {JSONFORMAT :format_type 0 :encoding 0 :location -1} :typid %d :typmod -1} :passing_names <> :passing_values <> :on_empty %s :on_error %s :use_io_coercion %t :use_json_coercion false :wrapper 0 :omit_quotes %t :collation %d :location -1}", op, fixture.NodeTreeParameter(1, 3802, 0), fixture.NodeTreeParameter(2, 4072, 0), result, empty, onError, io, omit, collation)
}

func TestReferenceNodeTreeExactRepresentationSQLJSON(t *testing.T) {
	null := fixture.NodeTreeNull(23, 4, true, 0)
	nullConverted := nteJSONBehavior(0, null, true)
	falseValue := fixture.NodeTreeIntDatum(16, 1, "0 0 0 0 0 0 0 0")
	for _, tc := range []struct{ name, result, expression, payload string }{
		{"exists", "boolean", "JSON_EXISTS(d,p)", nteJSONPath(0, 16, 0, "<>", nteJSONBehavior(4, falseValue, false), false, false)},
		{"exists_error", "boolean", "JSON_EXISTS(d,p ERROR ON ERROR)", nteJSONPath(0, 16, 0, "<>", nteJSONBehavior(1, "<>", false), false, false)},
		{"value", "text", "JSON_VALUE(d,p)", nteJSONPath(2, 25, 100, nullConverted, nullConverted, false, true)},
		{"value_integer", "integer", "JSON_VALUE(d,p RETURNING integer)", nteJSONPath(2, 23, 0, nteJSONBehavior(0, null, false), nteJSONBehavior(0, null, false), true, true)},
		{"query", "jsonb", "JSON_QUERY(d,p)", nteJSONPath(1, 3802, 0, nullConverted, nullConverted, false, false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nteRoutineExpression(t, "d jsonb,p jsonpath", tc.result, tc.expression, tc.payload)
		})
	}
}

func nteXML(op int, name, named, names, args string, option, typ int) string {
	return fmt.Sprintf("{XMLEXPR :op %d :name %s :named_args %s :arg_names %s :args %s :xmloption %d :indent false :type %d :typmod -1 :location -1}", op, name, named, names, args, option, typ)
}
func TestReferenceNodeTreeExactRepresentationXML(t *testing.T) {
	pi := nteXML(4, "x", "<>", "<>", "<>", 0, 142)
	text := "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 8 [ 32 0 0 0 60 120 47 62 ]}"
	for _, tc := range []struct{ name, inputs, result, expression, payload string }{
		{"parse_document", "", "xml", "XMLPARSE(DOCUMENT '<x/>' PRESERVE WHITESPACE)", nteXML(3, "<>", "<>", "<>", "("+text+" "+fixture.NodeTreeIntDatum(16, 1, "1 0 0 0 0 0 0 0")+")", 0, 142)},
		{"parse_content", "", "xml", "XMLPARSE(CONTENT '<x/>' STRIP WHITESPACE)", nteXML(3, "<>", "<>", "<>", "("+text+" "+fixture.NodeTreeIntDatum(16, 1, "0 0 0 0 0 0 0 0")+")", 1, 142)},
		{"serialize", "", "text", "XMLSERIALIZE(CONTENT XMLPI(NAME x) AS text)", nteXML(6, "<>", "<>", "<>", "("+pi+")", 1, 25)},
		{"document_predicate", "x xml", "boolean", "x IS DOCUMENT", nteXML(7, "<>", "<>", "<>", "("+fixture.NodeTreeParameter(1, 142, 0)+")", 0, 142)},
		{"element", "", "xml", "XMLELEMENT(NAME x,1)", nteXML(1, "x", "<>", "<>", "("+fixture.NodeTreeIntOne+")", 0, 142)},
		{"forest", "", "xml", "XMLFOREST(1 AS x)", nteXML(2, "<>", "("+fixture.NodeTreeIntOne+")", "(\"x\")", "<>", 0, 142)},
		{"concat", "x xml", "xml", "XMLCONCAT(x,x)", nteXML(0, "<>", "<>", "<>", "("+fixture.NodeTreeParameter(1, 142, 0)+" "+fixture.NodeTreeParameter(1, 142, 0)+")", 0, 142)},
		{"root", "x xml", "xml", "XMLROOT(x,VERSION NO VALUE)", nteXML(5, "<>", "<>", "<>", "("+fixture.NodeTreeParameter(1, 142, 0)+" "+fixture.NodeTreeNull(25, -1, false, 100)+" "+fixture.NodeTreeIntDatum(23, 4, "3 0 0 0 0 0 0 0")+")", 0, 142)},
	} {
		t.Run(tc.name, func(t *testing.T) { nteRoutineExpression(t, tc.inputs, tc.result, tc.expression, tc.payload) })
	}
}
