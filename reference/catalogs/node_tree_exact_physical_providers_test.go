package reference_test

import (
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationPhysicalProviders(t *testing.T) {
	for _, tc := range []struct {
		name, extension, typ, input string
		width, size                 int
		image                       string
	}{
		{"seg", "seg", "seg", "1", 12, 12, "0 0 -128 63 0 0 -128 63 1 1 0 0"},
		{"seg_precision", "seg", "seg", "<1.00 .. >2.0", 12, 12, "0 0 -128 63 0 0 0 64 3 2 60 62"},
		{"query_int", "intarray", "query_int", "1", -1, 16, "64 0 0 0 1 0 0 0 2 0 0 0 1 0 0 0"},
		{"query_int_binary", "intarray", "query_int", "1&2", -1, 32, "-128 0 0 0 3 0 0 0 2 0 0 0 1 0 0 0 2 0 0 0 2 0 0 0 3 0 -2 -1 38 0 0 0"},
		{"query_int_not", "intarray", "query_int", "!1", -1, 24, "96 0 0 0 2 0 0 0 2 0 0 0 1 0 0 0 3 0 -1 -1 33 0 0 0"},
		{"lquery_wildcard", "ltree", "lquery", "*", -1, 32, "-128 0 0 0 1 0 0 0 0 0 0 0 0 0 0 0 16 0 0 0 0 0 0 0 -1 -1 0 0 0 0 0 0"},
		{"cube_box", "cube", "cube", "(1),(2)", -1, 24, "96 0 0 0 1 0 0 0 0 0 0 0 0 0 -16 63 0 0 0 0 0 0 0 64"},
		{"hstore_null", "hstore", "hstore", "a=>NULL", -1, 17, "68 0 0 0 1 0 0 -128 1 0 0 -128 1 0 0 64 97"},
		{"hstore_empty", "hstore", "hstore", "", -1, 8, "32 0 0 0 0 0 0 -128"},
		{"ltree_alignment", "ltree", "ltree", "abcdefghi", -1, 24, "96 0 0 0 1 0 0 0 9 0 97 98 99 100 101 102 103 104 105 0 0 0 0 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					nodeTreeExec(t, p, b, "CREATE EXTENSION "+tc.extension)
					defer nodeTreeExec(t, p, b, "DROP TABLE IF EXISTS nte_extra_provider", "DROP EXTENSION "+tc.extension+" CASCADE")
					typ := ntePhysicalIdentity(t, p, b, "SELECT '"+tc.typ+"'::regtype::oid")
					nodeTreeExec(t, p, b, "CREATE TABLE nte_extra_provider(v "+tc.typ+" DEFAULT '"+tc.input+"'::"+tc.typ+")")
					fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_extra_provider'::regclass", nteByrefConst(typ, 0, tc.width, tc.size, tc.image), nil, "")
				})
			}
		})
	}
}

func TestReferenceNodeTreeExactRepresentationPhysicalISN(t *testing.T) {
	// REL_18_6 isn.c stores canonical EAN13<<1 | invalid, not the input's
	// decimal spelling, ISBN-10 checksum or lexical hyphen grouping.
	for _, tc := range []struct {
		typ, input string
		canonical  int64
	}{
		{"ean13", "9780123456786", 9780123456786},
		{"isbn", "123456789X", 9781234567897},
		{"isbn13", "123456789X", 9781234567897},
		{"ismn", "M123456785", 9790123456785},
		{"ismn13", "M123456785", 9790123456785},
		{"issn", "12345679", 9771234567003},
		{"issn13", "12345679", 9771234567003},
		{"upc", "123456789012", 123456789012},
	} {
		for _, invalid := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/invalid_%t", tc.typ, invalid), func(t *testing.T) {
				p := fixture.NewScenario(t)
				for _, b := range p.Backends() {
					t.Run(b.Name, func(t *testing.T) {
						nodeTreeExec(t, p, b, "CREATE EXTENSION isn")
						defer nodeTreeExec(t, p, b, "DROP TABLE IF EXISTS nte_isn", "DROP EXTENSION isn CASCADE")
						typ := ntePhysicalIdentity(t, p, b, "SELECT '"+tc.typ+"'::regtype::oid")
						input, bits := tc.input, tc.canonical*2
						if invalid {
							input += "!"
							bits++
						}
						nodeTreeExec(t, p, b, "CREATE TABLE nte_isn(v "+tc.typ+" DEFAULT '"+input+"'::"+tc.typ+")")
						fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_isn'::regclass", fixture.NodeTreeIntDatum(int(typ), 8, nteOIDBytes(bits, 8)), nil, "")
					})
				}
			})
		}
	}
}

func TestReferenceNodeTreeExactRepresentationPhysicalComplex(t *testing.T) {
	// Independent REL_18_6 ts_type.h/ltree.h layouts, checked against
	// PostgreSQL 18.6. TSQuery uses legacy CRC32 (a=17b7bebc,
	// b=8ebeef06); ltree uses traditional CRC32 (a=e8b7be43,b=71beeff9).
	// Query records retain their own operand order, flags and relative links;
	// numeric range endpoints each use the five-byte short numeric form.
	for _, tc := range []struct {
		name, extension, typ, input string
		size                        int
		image                       string
	}{
		{"tsquery_operand", "", "tsquery", "a", 22, "88 0 0 0 1 0 0 0 1 0 0 0 -68 -66 -73 23 1 0 0 0 97 0"},
		{"tsquery_phrase", "", "tsquery", "a <2> b:*A", 48, "-64 0 0 0 3 0 0 0 2 4 2 0 2 0 0 0 0 0 0 0 1 8 1 0 6 -17 -66 -114 1 32 0 0 1 0 0 0 -68 -66 -73 23 1 0 0 0 97 0 98 0"},
		{"lquery_modifiers", "ltree", "lquery", "!a*@|b%{1,2}", 64, "0 1 0 0 1 0 0 0 1 0 0 0 0 0 0 0 48 0 55 0 2 0 1 0 2 0 0 0 0 0 0 0 67 -66 -73 -24 1 0 3 97 0 0 0 0 0 0 0 0 -7 -17 -66 113 1 0 4 98 0 0 0 0 0 0 0 0"},
		{"ltxtquery_operand", "ltree", "ltxtquery", "a", 22, "88 0 0 0 1 0 0 0 2 0 0 0 67 -66 -73 -24 0 1 0 0 97 0"},
		{"ltxtquery_boolean", "ltree", "ltxtquery", "a%@ & !b*", 60, "-16 0 0 0 4 0 0 0 3 0 3 0 38 0 0 0 0 0 0 0 3 0 1 0 33 0 0 0 0 0 0 0 2 0 0 0 -7 -17 -66 113 1 1 2 0 2 0 0 0 67 -66 -73 -24 6 1 0 0 97 0 98 0"},
		{"numrange_packed", "", "numrange", "[1,2)", 19, "76 0 0 0 66 15 0 0 11 0 -128 1 0 11 0 -128 2 0 2"},
		{"nummultirange_packed", "", "nummultirange", "{[1,2)}", 28, "112 0 0 0 -76 17 0 0 1 0 0 0 2 0 0 0 11 0 -128 1 0 11 0 -128 2 0 0 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					if tc.extension != "" {
						nodeTreeExec(t, p, b, "CREATE EXTENSION "+tc.extension)
						defer nodeTreeExec(t, p, b, "DROP TABLE IF EXISTS nte_complex", "DROP EXTENSION "+tc.extension+" CASCADE")
					}
					typ := ntePhysicalIdentity(t, p, b, "SELECT '"+tc.typ+"'::regtype::oid")
					nodeTreeExec(t, p, b, "CREATE TABLE nte_complex(v "+tc.typ+" DEFAULT '"+tc.input+"'::"+tc.typ+")")
					query := "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_complex'::regclass"
					fixture.NodeTreeRoutes(t, p, b, query, nteByrefConst(typ, 0, -1, tc.size, tc.image), nil, "")
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT count(*) AS n FROM nte_complex", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
				})
			}
		})
	}
}
