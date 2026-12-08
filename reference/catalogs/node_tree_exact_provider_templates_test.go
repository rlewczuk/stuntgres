package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// The complete cube-array Query is independently specified from REL_18_6
// primnodes.h/parse_expr.c and the oracle's cube payload.
// Explicit coercion of a literal ARRAY coerces its elements, not an already-built
// array value. Numeric 1.0/2.0 retain dscale1 in their physical NumericShort header.
func nteCubeArrayPayload(t *testing.T, p *fixture.Pair, b fixture.Backend) string {
	t.Helper()
	var cube, constructor int64
	if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'cube'::regtype::oid").Scan(&cube); err != nil {
		t.Fatal(err)
	}
	if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'cube(double precision[])'::regprocedure::oid").Scan(&constructor); err != nil {
		t.Fatal(err)
	}
	if cube <= 0 || constructor <= 0 {
		t.Fatal("actual cube identities", cube, constructor)
	}
	cast := func(bytes string) string {
		numeric := "{CONST :consttype 1700 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 8 [ " + bytes + " ]}"
		return strings.Replace(fixture.NodeTreeFunction(1746, 701, 0, 0, numeric), ":funcformat 0", ":funcformat 1", 1)
	}
	array := "{ARRAYEXPR :array_typeid 1022 :array_collid 0 :element_typeid 701 :elements (" + cast("32 0 0 0 -128 -128 1 0") + " " + cast("32 0 0 0 -128 -128 2 0") + ") :multidims false :list_start -1 :list_end -1 :location -1}"
	expression := fixture.NodeTreeFunction(constructor, cube, 0, 0, array)
	return nteList(nteSelectQuery("<>", "<>", "<>", "<>", []string{nteTarget(expression, 1, "v", 0, 0, 0, false)}, false))
}

// Complete provider Query images retain analyzed arguments, never an evaluated
// provider result. Installation identities come from each consuming catalog;
// literal physical inputs follow the released contrib type layouts.
func nteProviderPayload(t *testing.T, p *fixture.Pair, b fixture.Backend, name string) string {
	t.Helper()
	if name == "cube" {
		return nteCubeArrayPayload(t, p, b)
	}
	identity := func(signature string) int64 {
		return ntePhysicalIdentity(t, p, b, "SELECT '"+signature+"'::regprocedure::oid")
	}
	typ := func(name string) int64 {
		return ntePhysicalIdentity(t, p, b, "SELECT '"+name+"'::regtype::oid")
	}
	call := func(signature string, result, coll, input int64, args ...string) string {
		return fixture.NodeTreeFunction(identity(signature), result, coll, input, args...)
	}
	var expression string
	switch name {
	case "cube_spatial":
		cube := typ("cube")
		one := nteByrefConst(cube, 0, -1, 16, "64 0 0 0 1 0 0 -128 0 0 0 0 0 0 -16 63")
		two := nteByrefConst(cube, 0, -1, 16, "64 0 0 0 1 0 0 -128 0 0 0 0 0 0 0 64")
		expression = call("cube_distance(cube,cube)", 701, 0, 0, one, two)
	case "earth":
		zero := fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0")
		cast := strings.Replace(fixture.NodeTreeFunction(316, 701, 0, 0, zero), ":funcformat 0", ":funcformat 1", 1)
		expression = call("ll_to_earth(double precision,double precision)", typ("earth"), 0, 0, cast, cast)
	case "soundex":
		expression = call("soundex(text)", 25, 100, 100, fixture.NodeTreeTextEAcute)
	case "metaphone":
		expression = call("metaphone(text,integer)", 25, 100, 100, nteText("hello"), fixture.NodeTreeIntDatum(23, 4, "4 0 0 0 0 0 0 0"))
	case "dmetaphone":
		expression = call("dmetaphone(text)", 25, 100, 100, nteText("hello"))
	case "levenshtein":
		expression = call("levenshtein(text,text)", 23, 0, 100, fixture.NodeTreeTextEAcute, nteText("e"))
	case "uuid":
		expression = call("uuid_generate_v5(uuid,text)", 2950, 0, 100, call("uuid_ns_dns()", 2950, 0, 0), nteText("example"))
	case "digest":
		expression = call("digest(text,text)", 17, 0, 100, fixture.NodeTreeTextEAcute, nteText("sha256"))
	case "hmac":
		expression = call("hmac(text,text,text)", 17, 0, 100, fixture.NodeTreeTextEAcute, nteText("key"), nteText("sha256"))
	case "citext":
		expression = nteByrefConst(typ("citext"), 100, -1, 6, "24 0 0 0 -61 -87")
	case "hstore":
		expression = nteByrefConst(typ("hstore"), 0, -1, 19, "76 0 0 0 1 0 0 -128 2 0 0 -128 3 0 0 0 -61 -87 120")
	case "ltree":
		expression = nteByrefConst(typ("ltree"), 0, -1, 24, "96 0 0 0 2 0 0 0 1 0 97 0 0 0 0 0 1 0 98 0 0 0 0 0")
	default:
		t.Fatal("missing full provider expectation", name)
	}
	return nteList(nteSelectQuery("<>", "<>", "<>", "<>", []string{nteTarget(expression, 1, "v", 0, 0, 0, false)}, false))
}
