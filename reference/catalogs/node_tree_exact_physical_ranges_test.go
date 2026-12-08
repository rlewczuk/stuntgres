package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationPhysicalRanges(t *testing.T) {
	// 4533/4534/4535 are metadata-only identities, not Concrete native
	// descriptors or multirange companions: timestamp_range_test.go:17,
	// timestamptz_range_test.go:17, date_range_test.go:16. Their finite range
	// counterparts below are admitted; do not manufacture multirange input.
	for _, tc := range []struct {
		typ, input string
		oid        int64
		size       int
		image      string
	}{
		{"int8range", "[1,2)", 3926, 25, "100 0 0 0 86 15 0 0 1 0 0 0 0 0 0 0 2 0 0 0 0 0 0 0 2"},
		{"daterange", "[2000-01-01,2000-01-02)", 3912, 17, "68 0 0 0 72 15 0 0 0 0 0 0 1 0 0 0 2"},
		{"tsrange", "[2000-01-01,2000-01-01 00:00:00.000001)", 3908, 25, "100 0 0 0 68 15 0 0 0 0 0 0 0 0 0 0 1 0 0 0 0 0 0 0 2"},
		{"tstzrange", "[2000-01-01 00:00:00+00,2000-01-01 00:00:00.000001+00)", 3910, 25, "100 0 0 0 70 15 0 0 0 0 0 0 0 0 0 0 1 0 0 0 0 0 0 0 2"},
		{"numrange", "empty", 3906, 9, "36 0 0 0 66 15 0 0 1"},
		{"int8multirange", "{[1,2)}", 4536, 32, "-128 0 0 0 -72 17 0 0 1 0 0 0 2 0 0 0 1 0 0 0 0 0 0 0 2 0 0 0 0 0 0 0"},
		{"nummultirange", "{}", 4532, 12, "48 0 0 0 -76 17 0 0 0 0 0 0"},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					nodeTreeExec(t, p, b, "CREATE TABLE nte_range_extra(v "+tc.typ+" DEFAULT '"+tc.input+"'::"+tc.typ+")")
					fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_range_extra'::regclass", nteByrefConst(tc.oid, 0, -1, tc.size, tc.image), nil, "")
				})
			}
		})
	}
}
