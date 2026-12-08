package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// These full analyzed expression/Query expectations come from REL_18_6
// primnodes.h, parse_expr.c, parse_coerce.c, pg_operator.dat and pg_proc.dat.
// Native StructuralOutput is not input.
func nteScalarInventoryPayload(t *testing.T, p *fixture.Pair, b fixture.Backend, name string) string {
	t.Helper()
	identity := func(query string) int64 {
		var oid int64
		if err := b.DB.QueryRowContext(p.Ctx, query).Scan(&oid); err != nil {
			t.Fatal(query, err)
		}
		if oid <= 0 {
			t.Fatal("actual scalar identity", query, oid)
		}
		return oid
	}
	relation := identity("SELECT 'nte_source'::regclass::oid")
	v := fixture.NodeTreeVar(1, 1, 23, 0)
	text := fixture.NodeTreeVar(1, 2, 25, 100)
	one, two := fixture.NodeTreeIntOne, fixture.NodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0")
	op := func(oid, proc int64, a, bb string) string {
		return fmt.Sprintf("{OPEXPR :opno %d :opfuncid %d :opresulttype 16 :opretset false :opcollid 0 :inputcollid 0 :args (%s %s) :location -1}", oid, proc, a, bb)
	}
	boolExpr := func(kind string, args ...string) string {
		return "{BOOLEXPR :boolop " + kind + " :args (" + strings.Join(args, " ") + ") :location -1}"
	}
	array := func(multi bool, args ...string) string {
		elements := "<>"
		if len(args) != 0 {
			elements = "(" + strings.Join(args, " ") + ")"
		}
		return fmt.Sprintf("{ARRAYEXPR :array_typeid 1007 :array_collid 0 :element_typeid 23 :elements %s :multidims %t :list_start -1 :list_end -1 :location -1}", elements, multi)
	}
	selected, expression := "(b 8)", ""
	switch name {
	case "identity_user", "identity_session", "current_date", "current_time", "local_time", "local_timestamp":
		op, typ, mod := 10, 19, -1
		switch name {
		case "identity_session":
			op = 12
		case "current_date":
			op, typ = 0, 1082
		case "current_time":
			op, typ, mod = 2, 1266, 2
		case "local_time":
			op, typ, mod = 6, 1083, 2
		case "local_timestamp":
			op, typ, mod = 8, 1114, 2
		}
		expression = fmt.Sprintf("{SQLVALUEFUNCTION :op %d :type %d :typmod %d :location -1}", op, typ, mod)
		selected = "(b)"
	case "field":
		typ := identity("SELECT 'nte_pair'::regtype::oid")
		row := fmt.Sprintf("{ROWEXPR :args (%s %s) :row_typeid %d :row_format 1 :colnames <> :location -1}", one, fixture.NodeTreeTextEAcute, typ)
		expression = "{FIELDSELECT :arg " + row + " :fieldnum 1 :resulttype 23 :resulttypmod -1 :resultcollid 0}"
		selected = "(b)"
	case "row_equal":
		expression = boolExpr("and", op(96, 65, v, one), op(96, 65, one, v))
	case "row_not_equal":
		expression = boolExpr("or", op(518, 144, v, one), op(518, 144, one, v))
	case "not_distinct":
		expression = boolExpr("not", strings.Replace(op(96, 65, v, one), "{OPEXPR", "{DISTINCTEXPR", 1))
	case "between":
		expression = boolExpr("and", op(525, 150, v, one), op(523, 149, v, two))
	case "not_between":
		expression = boolExpr("or", op(97, 66, v, one), op(521, 147, v, two))
	case "bitwise":
		expression = strings.Replace(op(1880, 1898, v, one), ":opresulttype 16", ":opresulttype 23", 1)
	case "like":
		pattern := "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 7 [ 28 0 0 0 -61 -87 37 ]}"
		expression = strings.Replace(op(1209, 850, text, pattern), ":inputcollid 0", ":inputcollid 100", 1)
		selected = "(b 9)"
	case "timezone":
		zone := "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 7 [ 28 0 0 0 85 84 67 ]}"
		stamp := fixture.NodeTreeIntDatum(1114, 8, "0 0 0 0 0 0 0 0")
		expression = strings.Replace(fixture.NodeTreeFunction(2069, 1184, 0, 100, zone, stamp), ":funcformat 0", ":funcformat 3", 1)
		selected = "(b)"
	case "selected_user_routine":
		expression = fixture.NodeTreeFunction(identity("SELECT 'nte_callee(integer)'::regprocedure::oid"), 23, 0, 0, v)
	case "range_constructor":
		return nteRangeConstructorPayload(relation, identity("SELECT 'nte_span'::regtype::oid"), identity("SELECT 'nte_span(integer,integer)'::regprocedure::oid"))
	case "empty_array":
		expression, selected = array(false), "(b)"
	case "multidimensional_array":
		expression = array(true, array(false, v, one), array(false, one, v))
	case "json_predicate":
		expression = "{JSONISPREDICATE :expr " + text + " :format <> :item_type 1 :unique_keys true :location -1}"
		selected = "(b 9)"
	case "json_array":
		expression = "{JSONCONSTRUCTOREXPR :type 2 :args (" + v + ") :func <> :coercion <> :returning {JSONRETURNING :format {JSONFORMAT :format_type 1 :encoding 0 :location -1} :typid 114 :typmod -1} :absent_on_null false :unique false :location -1}"
	case "json_object":
		// JSON object keys retain UNKNOWN's NUL-terminated cstring datum;
		// unlike a text value, no varlena header or default collation is added.
		key := "{CONST :consttype 705 :consttypmod -1 :constcollid 0 :constlen -2 :constbyval false :constisnull false :location -1 :constvalue 3 [ -61 -87 0 ]}"
		expression = "{JSONCONSTRUCTOREXPR :type 1 :args (" + key + " " + v + ") :func <> :coercion <> :returning {JSONRETURNING :format {JSONFORMAT :format_type 1 :encoding 0 :location -1} :typid 114 :typmod -1} :absent_on_null true :unique true :location -1}"
	case "dormant_effect":
		sequence := identity("SELECT 'nte_dormant'::regclass::oid")
		bytes := make([]string, 8)
		for i := range bytes {
			bytes[i] = fmt.Sprint(int8(byte(uint64(sequence) >> (8 * i))))
		}
		ref := fixture.NodeTreeIntDatum(2205, 4, strings.Join(bytes, " "))
		call := fixture.NodeTreeFunction(1574, 20, 0, 0, ref)
		otherwise := strings.Replace(fixture.NodeTreeFunction(481, 20, 0, 0, one), ":funcformat 0", ":funcformat 2", 1)
		expression = "{CASEEXPR :casetype 20 :casecollid 0 :arg <> :args ({CASEWHEN :expr " + fixture.NodeTreeIntDatum(16, 1, "0 0 0 0 0 0 0 0") + " :result " + call + " :location -1}) :defresult " + otherwise + " :location -1}"
		selected = "(b)"
	default:
		t.Fatal("missing full scalar expectation", name)
	}
	query := fixture.NodeTreeReturn(expression)
	query = strings.Replace(query, ":isReturn true", ":isReturn false", 1)
	query = strings.Replace(query, ":resname <>", ":resname v", 1)
	rtable := fmt.Sprintf("({RANGETBLENTRY :alias <> :eref {ALIAS :aliasname nte_source :colnames (\"a\" \"s\")} :rtekind 0 :relid %d :inh true :relkind r :rellockmode 1 :perminfoindex 1 :tablesample <> :lateral false :inFromCl true :securityQuals <>})", relation)
	permissions := fmt.Sprintf("({RTEPERMISSIONINFO :relid %d :inh true :requiredPerms 2 :checkAsUser 0 :selectedCols %s :insertedCols (b) :updatedCols (b)})", relation, selected)
	query = strings.Replace(query, ":rtable <>", ":rtable "+rtable, 1)
	query = strings.Replace(query, ":rteperminfos <>", ":rteperminfos "+permissions, 1)
	query = strings.Replace(query, ":fromlist <>", ":fromlist ({RANGETBLREF :rtindex 1})", 1)
	return "(" + query + ")"
}
