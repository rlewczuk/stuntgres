package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationInstalledChecks(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE EXTENSION cube", "CREATE EXTENSION earthdistance")
			value := "{COERCETODOMAINVALUE :typeId @CUBE@ :typeMod -1 :collation 0 :location -1}"
			cubeOrigin := "{CONST :consttype @CUBE@ :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 16 [ 64 0 0 0 1 0 0 -128 0 0 0 0 0 0 0 0 ]}"
			identity := map[string]string{
				"CUBE":     "SELECT oid FROM pg_type WHERE typname='cube'",
				"POINT":    "SELECT oid FROM pg_proc WHERE proname='cube_is_point'",
				"DIM":      "SELECT oid FROM pg_proc WHERE proname='cube_dim'",
				"DISTANCE": "SELECT oid FROM pg_proc WHERE proname='cube_distance'",
				"RADIUS":   "SELECT oid FROM pg_proc WHERE proname='earth' AND pronargs=0",
			}
			function := func(id, result, args string) string {
				return "{FUNCEXPR :funcid " + id + " :funcresulttype " + result + " :funcretset false :funcvariadic false :funcformat 0 :funccollid 0 :inputcollid 0 :args " + args + " :location -1}"
			}
			point := function("@POINT@", "16", "("+value+")")
			dimension := nteOperator(523, 149, 16, 0, 0, function("@DIM@", "23", "("+value+")"), fixture.NodeTreeIntDatum(23, 4, "3 0 0 0 0 0 0 0"))
			distance := function("@DISTANCE@", "701", "("+value+" "+cubeOrigin+")")
			radius := function("@RADIUS@", "701", "<>")
			ratio := nteOperator(593, 217, 701, 0, 0, distance, radius)
			delta := nteOperator(592, 219, 701, 0, 0, ratio, fixture.NodeTreeIntDatum(701, 8, "0 0 0 0 0 0 -16 63"))
			absolute := function("1395", "701", "("+delta+")")
			surface := nteOperator(672, 295, 16, 0, 0, absolute, fixture.NodeTreeIntDatum(701, 8, "-115 -19 -75 -96 -9 -58 -80 62"))
			payloads := strings.Split(fixture.NodeTreeIdentities(t, p, b, strings.Join([]string{dimension, point, surface}, "\n"), identity), "\n")
			for i, name := range [...]string{"not_3d", "not_point", "on_surface"} {
				fixture.NodeTreeRoutes(t, p, b, "SELECT conbin FROM pg_constraint WHERE contypid='earth'::regtype AND conname='"+name+"'", payloads[i], nil, "")
			}
		})
	}
}
