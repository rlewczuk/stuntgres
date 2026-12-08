package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// These fixed-field helpers are independently transcribed REL_18_6 fixtures,
// not wrappers around production node schemas, codecs, printers or counters.
func nteRelabel(child string, typ, coll int64, format int) string {
	return fmt.Sprintf("{RELABELTYPE :arg %s :resulttype %d :resulttypmod -1 :resultcollid %d :relabelformat %d :location -1}", child, typ, coll, format)
}
func nteTextConst(length int, bytes string) string {
	return fmt.Sprintf("{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue %d [ %s ]}", length, bytes)
}
func nteCase(typ, coll int64, branches []string, otherwise string) string {
	return fmt.Sprintf("{CASEEXPR :casetype %d :casecollid %d :arg <> :args (%s) :defresult %s :location -1}", typ, coll, strings.Join(branches, " "), otherwise)
}
func nteWhen(condition, result string) string {
	return "{CASEWHEN :expr " + condition + " :result " + result + " :location -1}"
}
func nteOperator(oid, function, result, coll, input int64, a, b string) string {
	return fmt.Sprintf("{OPEXPR :opno %d :opfuncid %d :opresulttype %d :opretset false :opcollid %d :inputcollid %d :args (%s %s) :location -1}", oid, function, result, coll, input, a, b)
}

func nteCitextTemplate(f pgProcInstalledBody, citext int64) string {
	p := func(n int) string { return fixture.NodeTreeParameter(n, 25, 100) }
	a := nteRelabel(fixture.NodeTreeParameter(1, citext, 100), 25, 100, 1)
	b := nteRelabel(fixture.NodeTreeParameter(2, citext, 100), 25, 100, 1)
	i := nteTextConst(5, "20 0 0 0 105")
	c := nteTextConst(5, "20 0 0 0 99")
	zero := fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0")
	call := func(oid, result int64, args ...string) string {
		return fixture.NodeTreeFunction(oid, result, 100, 100, args...)
	}
	escaped := call(2285, 25, b, nteTextConst(19, "76 0 0 0 40 91 94 97 45 122 65 45 90 95 48 45 57 93 41"), nteTextConst(8, "32 0 0 0 92 92 92 49"), nteTextConst(5, "20 0 0 0 103"))
	var expression string
	retset := false
	switch f.name {
	case "strpos":
		expression = fixture.NodeTreeFunction(868, 23, 0, 100, call(870, 25, a), call(870, 25, b))
	case "replace":
		expression = call(2285, 25, a, escaped, nteRelabel(fixture.NodeTreeParameter(3, citext, 100), 25, 100, 1), nteTextConst(6, "24 0 0 0 103 105"))
	case "split_part":
		expression = "{SUBSCRIPTINGREF :refcontainertype 1009 :refelemtype 25 :refrestype 25 :reftypmod -1 :refcollid 100 :refupperindexpr (" + fixture.NodeTreeParameter(3, 23, 0) + ") :reflowerindexpr <> :refexpr " + call(2768, 1009, a, escaped, i) + " :refassgnexpr <>}"
	case "translate":
		expression = call(878, 25, call(878, 25, a, call(870, 25, b), p(3)), call(871, 25, b), p(3))
	default:
		identities := map[string]struct {
			oid, result int64
			set         bool
		}{
			"regexp_match": {3397, 1009, false}, "regexp_matches": {2764, 1009, true}, "regexp_replace": {2285, 25, false}, "regexp_split_to_array": {2768, 1009, false}, "regexp_split_to_table": {2766, 25, true},
		}
		selected, ok := identities[f.name]
		if !ok {
			panic("not a released citext body")
		}
		flag := i
		if f.caseExpr {
			n := 3
			if f.name == "regexp_replace" {
				n = 4
			}
			formal := p(n)
			condition := nteOperator(96, 65, 16, 0, 0, fixture.NodeTreeFunction(868, 23, 0, 100, formal, c), zero)
			flag = nteCase(25, 100, []string{nteWhen(condition, nteOperator(654, 1258, 25, 100, 100, formal, i))}, formal)
		}
		args := []string{a, b}
		if f.name == "regexp_replace" {
			args = append(args, p(3))
		}
		args = append(args, flag)
		expression = call(selected.oid, selected.result, args...)
		retset = selected.set
		if retset {
			expression = strings.Replace(expression, ":funcretset false", ":funcretset true", 1)
		}
	}
	body := fixture.NodeTreeReturn(expression)
	if retset {
		body = strings.Replace(body, ":hasTargetSRFs false", ":hasTargetSRFs true", 1)
	}
	return body
}

func nteEarthTemplate(t *testing.T, p *fixture.Pair, b fixture.Backend, f pgProcInstalledBody) string {
	t.Helper()
	identity := func(signature string) int64 {
		var oid int64
		if err := b.DB.QueryRowContext(p.Ctx, "SELECT $1::regprocedure::oid", signature).Scan(&oid); err != nil {
			t.Fatal(signature, err)
		}
		if oid <= 0 {
			t.Fatal(signature, oid)
		}
		return oid
	}
	var earthType, cubeType int64
	if err := b.DB.QueryRowContext(p.Ctx, "SELECT '"+pgProcEarthSchema+".earth'::regtype::oid").Scan(&earthType); err != nil {
		t.Fatal(err)
	}
	if err := b.DB.QueryRowContext(p.Ctx, "SELECT '"+pgProcCubeSchema+".cube'::regtype::oid").Scan(&cubeType); err != nil {
		t.Fatal(err)
	}
	call := func(oid, result int64, args ...string) string {
		return fixture.NodeTreeFunction(oid, result, 0, 0, args...)
	}
	earth := call(identity(pgProcEarthSchema+".earth()"), 701)
	numbers := map[string]string{"0": "0 0 0 0 0 0 0 0", "1": "0 0 0 0 0 0 -16 63", "2": "0 0 0 0 0 0 0 64", "-1": "0 0 0 0 0 0 -16 -65", "90": "0 0 0 0 0 -128 86 64", "-90": "0 0 0 0 0 -128 86 -64", "radius": "0 0 0 0 -82 84 88 65"}
	number := func(value string) string { return fixture.NodeTreeIntDatum(701, 8, numbers[value]) }
	op := func(symbol, left, right string) string {
		var oid, function int64
		if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid,oprcode::oid FROM pg_operator WHERE oprnamespace=11 AND oprname=$1 AND oprleft=701 AND oprright=701", symbol).Scan(&oid, &function); err != nil {
			t.Fatal(symbol, err)
		}
		result := int64(701)
		if symbol == "<" || symbol == ">" {
			result = 16
		}
		return nteOperator(oid, function, result, 0, 0, left, right)
	}
	a, bb := fixture.NodeTreeParameter(1, 701, 0), fixture.NodeTreeParameter(2, 701, 0)
	twice := func() string { return op("*", number("2"), earth) }
	coord := func(n int) string {
		return call(identity(pgProcCubeSchema+".cube_ll_coord("+pgProcCubeSchema+".cube,integer)"), 701, nteRelabel(fixture.NodeTreeParameter(1, earthType, 0), cubeType, 0, 2), fixture.NodeTreeIntDatum(23, 4, fmt.Sprintf("%d 0 0 0 0 0 0 0", n)))
	}
	var expression string
	switch f.name {
	case "earth":
		expression = number("radius")
	case "sec_to_gc", "gc_to_sec":
		denominator, limit, top, trig := twice(), number("1"), op("*", call(1610, 701), earth), int64(1600)
		if f.name == "gc_to_sec" {
			denominator, limit, top, trig = earth, call(1610, 701), twice(), 1604
		}
		expression = nteCase(701, 0, []string{nteWhen(op("<", a, number("0")), number("0")), nteWhen(op(">", op("/", a, denominator), limit), top)}, op("*", twice(), call(trig, 701, op("/", a, twice()))))
	case "ll_to_earth":
		lat, lon := call(1609, 701, a), call(1609, 701, bb)
		x := op("*", op("*", earth, call(1605, 701, lat)), call(1605, 701, lon))
		y := op("*", op("*", earth, call(1605, 701, lat)), call(1604, 701, lon))
		z := op("*", earth, call(1604, 701, lat))
		cubeOne := identity(pgProcCubeSchema + ".cube(double precision)")
		cubeAppend := identity(pgProcCubeSchema + ".cube(" + pgProcCubeSchema + ".cube,double precision)")
		expression = fmt.Sprintf("{COERCETODOMAIN :arg %s :resulttype %d :resulttypmod -1 :resultcollid 0 :coercionformat 1 :location -1}", call(cubeAppend, cubeType, call(cubeAppend, cubeType, call(cubeOne, cubeType, x), y), z), earthType)
	case "latitude":
		ratio := op("/", coord(3), earth)
		expression = nteCase(701, 0, []string{nteWhen(op("<", ratio, number("-1")), number("-90")), nteWhen(op(">", ratio, number("1")), number("90"))}, call(1608, 701, call(1600, 701, ratio)))
	case "longitude":
		expression = call(1608, 701, call(1603, 701, coord(2), coord(1)))
	default:
		t.Fatal("not a released earth body", f.name)
	}
	return fixture.NodeTreeReturn(expression)
}
