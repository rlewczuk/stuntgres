package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// Independent PostgreSQL 18.6 payloads, including the unexecuted assignment
// casts in the seeded SQL declarations and amcheck's typed NULLs.
func TestReferenceNodeTreeExactRepresentationLiteralRoutineDefaults(t *testing.T) {
	zero := fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0")
	falseValue := fixture.NodeTreeIntDatum(16, 1, "0 0 0 0 0 0 0 0")
	trueValue := fixture.NodeTreeIntDatum(16, 1, "1 0 0 0 0 0 0 0")
	coerceFloat := func(function int64, arg string) string {
		return strings.Replace(fixture.NodeTreeFunction(function, 701, 0, 0, arg), ":funcformat 0", ":funcformat 2", 1)
	}
	const textNFC = "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 7 [ 28 0 0 0 78 70 67 ]}"
	const textNone = "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 8 [ 32 0 0 0 110 111 110 101 ]}"
	const textJSONNull = "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 17 [ 68 0 0 0 117 115 101 95 106 115 111 110 95 110 117 108 108 ]}"
	const numericZero = "{CONST :consttype 1700 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 6 [ 24 0 0 0 -128 -128 ]}"
	const emptyTextArray = "{CONST :consttype 1009 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 16 [ 64 0 0 0 0 0 0 0 0 0 0 0 25 0 0 0 ]}"
	const emptyJSONB = "{CONST :consttype 3802 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 8 [ 32 0 0 0 0 0 0 32 ]}"
	cases := []struct {
		oids []int
		args []string
	}{
		{[]int{3436}, []string{trueValue, fixture.NodeTreeIntDatum(23, 4, "60 0 0 0 0 0 0 0")}},
		{[]int{3779}, []string{falseValue, falseValue}},
		{[]int{3786}, []string{falseValue, falseValue, falseValue}},
		{[]int{3782, 3783, 3784, 3785}, []string{emptyTextArray}},
		{[]int{3464}, []string{zero, zero, zero, zero, zero, zero, coerceFloat(1746, numericZero)}},
		{[]int{3577, 3578, 3579, 3261, 3960, 3961}, []string{falseValue}},
		{[]int{1177, 1179, 1180, 2023, 2030, 4005, 4006, 4007, 4008, 4009}, []string{emptyJSONB, falseValue}},
		{[]int{4350, 4351}, []string{textNFC}},
		{[]int{6212}, []string{coerceFloat(316, zero), coerceFloat(316, fixture.NodeTreeIntOne)}},
		{[]int{3305, 1268}, []string{trueValue}},
		{[]int{5054}, []string{trueValue, textJSONNull}},
	}
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, tc := range cases {
				payload := "(" + strings.Join(tc.args, " ") + ")"
				for _, oid := range tc.oids {
					fixture.NodeTreeRead(t, p, b, b.DB, fmt.Sprintf("SELECT proargdefaults FROM pg_proc WHERE oid=%d", oid), &payload)
				}
			}
			nodeTreeExec(t, p, b, "CREATE EXTENSION amcheck")
			bigintNull := fixture.NodeTreeNull(20, 8, true, 0)
			payload := "(" + strings.Join([]string{falseValue, falseValue, textNone, bigintNull, bigintNull}, " ") + ")"
			fixture.NodeTreeRoutes(t, p, b, "SELECT proargdefaults FROM pg_proc WHERE proname='verify_heapam'", payload, nil, "")
		})
	}
}
