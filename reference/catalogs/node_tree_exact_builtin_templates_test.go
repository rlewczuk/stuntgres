package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// Complete RETURN-body declaration inventory, independently transcribed from
// REL_18_6 system_functions.sql. Catalog SELECT/ATOMIC owners are specified in
// the Query inventory separately; no display recipe is analyzed as a shortcut.
var nteBuiltinReturnInputs = map[int64][]int64{
	879: {25, 23}, 880: {25, 23}, 2325: {2205}, 5023: {1700, 3220},
	1296: {1083, 1082}, 1298: {1266, 1082}, 1848: {1186, 1083},
	2546: {1186, 1082}, 2547: {1186, 1266}, 2548: {1186, 1114}, 2549: {1186, 1184}, 2550: {23, 1082}, 2631: {20, 869},
	1305: {1184, 1186, 1184, 1186}, 1306: {1184, 1184, 1184, 1186}, 1307: {1184, 1186, 1184, 1184},
	1309: {1083, 1186, 1083, 1186}, 1310: {1083, 1083, 1083, 1186}, 1311: {1083, 1186, 1083, 1083},
	2042: {1114, 1186, 1114, 1186}, 2043: {1114, 1114, 1114, 1186}, 2044: {1114, 1186, 1114, 1114},
	1384: {25, 1082}, 1426: {602, 600}, 1481: {1700}, 1741: {1700}, 1544: {718}, 1708: {1700}, 1710: {1700},
	1810: {17}, 1811: {25}, 1812: {1560}, 2059: {1114}, 3935: {1186}, 3936: {1184}, 2074: {25, 25, 25},
}

func nteBuiltinReturn(t *testing.T, p *fixture.Pair, b fixture.Backend, owner int64) string {
	t.Helper()
	inputs, ok := nteBuiltinReturnInputs[owner]
	if !ok {
		t.Fatal("not a released RETURN owner", owner)
	}
	param := func(n int) string {
		collation := int64(0)
		if inputs[n-1] == 25 {
			collation = 100
		}
		return fixture.NodeTreeParameter(n, inputs[n-1], collation)
	}
	integer := func(n int) string { return fixture.NodeTreeIntDatum(23, 4, fmt.Sprintf("%d 0 0 0 0 0 0 0", n)) }
	function := func(oid, result, input int64, format int, args ...string) string {
		collation := int64(0)
		if result == 25 {
			collation = 100
		}
		call := fixture.NodeTreeFunction(oid, result, collation, input, args...)
		return strings.Replace(call, ":funcformat 0", fmt.Sprintf(":funcformat %d", format), 1)
	}
	operator := func(symbol string, leftType, rightType, result int64, left, right string) string {
		var oid, implementation int64
		if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid,oprcode::oid FROM pg_operator WHERE oprnamespace=11 AND oprname=$1 AND oprleft=$2::oid AND oprright=$3::oid", symbol, leftType, rightType).Scan(&oid, &implementation); err != nil {
			t.Fatal(owner, symbol, err)
		}
		return nteOperator(oid, implementation, result, 0, 0, left, right)
	}
	var leaf string
	switch owner {
	case 879, 880:
		callee := int64(873)
		if owner == 880 {
			callee = 874
		}
		leaf = function(callee, 25, 100, 0, param(1), param(2), nteTextConst(5, "20 0 0 0 32"))
	case 2325:
		leaf = function(2332, 20, 100, 0, param(1), nteTextConst(8, "32 0 0 0 109 97 105 110"))
	case 5023, 1296, 1298, 1848, 2546, 2547, 2548, 2549, 2550, 2631:
		results := map[int64]int64{5023: 3220, 1296: 1114, 1298: 1184, 1848: 1083, 2546: 1114, 2547: 1266, 2548: 1114, 2549: 1184, 2550: 1082, 2631: 869}
		leaf = operator("+", inputs[1], inputs[0], results[owner], param(2), param(1))
	case 1305, 1306, 1307, 1309, 1310, 1311, 2042, 2043, 2044:
		base := inputs[0]
		end1, end2 := param(2), param(4)
		if inputs[1] == 1186 {
			end1 = operator("+", base, 1186, base, param(1), param(2))
		}
		if inputs[3] == 1186 {
			end2 = operator("+", base, 1186, base, param(3), param(4))
		}
		var selected int64
		if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid FROM pg_proc WHERE pronamespace=11 AND proname='overlaps' AND proargtypes[0]=$1::oid AND proargtypes[1]=$1::oid AND proargtypes[2]=$1::oid AND proargtypes[3]=$1::oid", base).Scan(&selected); err != nil {
			t.Fatal(err)
		}
		leaf = function(selected, 16, 0, 3, param(1), end1, param(3), end2)
	case 1384:
		leaf = function(2021, 701, 100, 0, param(1), function(2024, 1114, 0, 1, param(2)))
	case 1426:
		leaf = function(137, 16, 0, 0, param(2), param(1))
	case 1481, 1741:
		leaf = function(1736, 1700, 0, 0, function(1740, 1700, 0, 2, integer(10)), param(1))
	case 1544:
		leaf = function(1475, 604, 0, 0, integer(12), param(1))
	case 1708:
		leaf = function(1707, 1700, 0, 0, param(1), integer(0))
	case 1710:
		leaf = function(1709, 1700, 0, 0, param(1), integer(0))
	case 1810, 1811:
		callee, input := int64(720), int64(0)
		if owner == 1811 {
			callee, input = 1374, 100
		}
		leaf = operator("*", 23, 23, 23, function(callee, 23, input, 0, param(1)), integer(8))
	case 1812:
		leaf = function(1681, 23, 0, 0, param(1))
	case 2059:
		leaf = function(2058, 1186, 0, 0, function(2024, 1114, 0, 1, "{SQLVALUEFUNCTION :op 0 :type 1082 :typmod -1 :location -1}"), param(1))
	case 3935, 3936:
		clock := function(2649, 1184, 0, 0)
		first := param(1)
		if owner == 3935 {
			first = operator("+", 1184, 1186, 1184, clock, first)
		}
		epoch := nteTextConst(9, "36 0 0 0 101 112 111 99 104")
		difference := operator("-", 1700, 1700, 1700, function(6203, 1700, 100, 3, epoch, first), function(6203, 1700, 100, 3, epoch, clock))
		leaf = function(2626, 2278, 0, 0, function(1746, 701, 0, 2, difference))
	case 2074:
		var substring int64
		if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'pg_catalog.substring(text,text)'::regprocedure::oid").Scan(&substring); err != nil {
			t.Fatal(err)
		}
		leaf = function(substring, 25, 100, 0, param(1), function(1986, 25, 100, 0, param(2), param(3)))
	default:
		t.Fatal("missing RETURN fixture", owner)
	}
	return fixture.NodeTreeReturn(leaf)
}

func TestReferenceNodeTreeExactRepresentationBuiltinReturns(t *testing.T) {
	// Stable order makes a failed oracle field easy to locate without relying
	// on map iteration or allocating an expected value from native output.
	for _, owner := range []int64{879, 880, 2325, 5023, 1296, 1298, 1848, 2546, 2547, 2548, 2549, 2550, 2631, 1305, 1306, 1307, 1309, 1310, 1311, 2042, 2043, 2044, 1384, 1426, 1481, 1741, 1544, 1708, 1710, 1810, 1811, 1812, 2059, 3935, 3936, 2074} {
		t.Run(fmt.Sprint(owner), func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					payload := nteBuiltinReturn(t, p, b, owner)
					fixture.NodeTreeRoutes(t, p, b, fmt.Sprintf("SELECT prosqlbody FROM pg_proc WHERE oid=%d", owner), payload, nil, "")
				})
			}
		})
	}
}
