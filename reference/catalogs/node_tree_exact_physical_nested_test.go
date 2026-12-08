package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationPhysicalNestedIdentity(t *testing.T) {
	for _, tc := range []struct{ subtype, setup, endpoint, identity string }{
		{"regclass", "CREATE TABLE nte_endpoint(v integer)", "nte_endpoint", "SELECT oid FROM pg_class WHERE relname='nte_endpoint'"},
		{"regtype", "CREATE TYPE nte_endpoint AS ENUM('x')", "nte_endpoint", "SELECT oid FROM pg_type WHERE typname='nte_endpoint'"},
		{"regprocedure", "CREATE FUNCTION nte_endpoint() RETURNS integer RETURN 1", "nte_endpoint()", "SELECT oid FROM pg_proc WHERE proname='nte_endpoint'"},
	} {
		t.Run(tc.subtype, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					nodeTreeExec(t, p, b, tc.setup, "CREATE TYPE nte_identity_span AS RANGE(SUBTYPE="+tc.subtype+",SUBTYPE_OPCLASS=pg_catalog.oid_ops,MULTIRANGE_TYPE_NAME=nte_identity_spans)", "CREATE TYPE nte_identity_pair AS(v "+tc.subtype+")")
					endpoint := ntePhysicalIdentity(t, p, b, tc.identity)
					rangeType := ntePhysicalIdentity(t, p, b, "SELECT 'nte_identity_span'::regtype::oid")
					multiType := ntePhysicalIdentity(t, p, b, "SELECT 'nte_identity_spans'::regtype::oid")
					pairType := ntePhysicalIdentity(t, p, b, "SELECT 'nte_identity_pair'::regtype::oid")
					arrayType := ntePhysicalIdentity(t, p, b, "SELECT typarray FROM pg_type WHERE oid='"+tc.subtype+"'::regtype")
					elementType := ntePhysicalIdentity(t, p, b, "SELECT '"+tc.subtype+"'::regtype::oid")
					word := nteOIDBytes(endpoint, 4)
					// oid_ops-backed aliases are continuous: equal inclusive ends
					// stay [x,x], with flags LB_INC|UB_INC=6, no int canonicalizer.
					nodeTreeExec(t, p, b, "CREATE TABLE nte_nested(r nte_identity_span DEFAULT '[\""+tc.endpoint+"\",\""+tc.endpoint+"\"]'::nte_identity_span,m nte_identity_spans DEFAULT '{[\""+tc.endpoint+"\",\""+tc.endpoint+"\"]}'::nte_identity_spans,a "+tc.subtype+"[] DEFAULT '{\""+tc.endpoint+"\"}'::"+tc.subtype+"[],c nte_identity_pair DEFAULT '(\""+tc.endpoint+"\")'::nte_identity_pair)")
					for _, value := range []struct{ column, payload string }{
						{"r", nteByrefConst(rangeType, 0, -1, 17, "68 0 0 0 "+nteOIDBytes(rangeType, 4)+" "+word+" "+word+" 6")},
						{"m", nteByrefConst(multiType, 0, -1, 24, "96 0 0 0 "+nteOIDBytes(multiType, 4)+" 1 0 0 0 6 0 0 0 "+word+" "+word)},
						{"a", nteByrefConst(arrayType, 0, -1, 28, "112 0 0 0 1 0 0 0 0 0 0 0 "+nteOIDBytes(elementType, 4)+" 1 0 0 0 1 0 0 0 "+word)},
						{"c", nteByrefConst(pairType, 0, -1, 28, "112 0 0 0 -1 -1 -1 -1 "+nteOIDBytes(pairType, 4)+" -1 -1 -1 -1 0 0 1 0 0 0 24 0 "+word)},
					} {
						query := "SELECT d.adbin FROM pg_attrdef d JOIN pg_attribute a ON a.attrelid=d.adrelid AND a.attnum=d.adnum WHERE d.adrelid='nte_nested'::regclass AND a.attname='" + value.column + "'"
						fixture.NodeTreeRoutes(t, p, b, query, value.payload, nil, "")
					}
				})
			}
		})
	}
}

func TestReferenceNodeTreeExactRepresentationPhysicalCompositeNull(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE TYPE nte_null_pair AS(a integer,b text)", "CREATE TABLE nte_null_composite(v nte_null_pair DEFAULT '(1,)'::nte_null_pair)")
			typ := ntePhysicalIdentity(t, p, b, "SELECT 'nte_null_pair'::regtype::oid")
			// natts2, HEAP_HASNULL1, hoff24; t_bits[0]=1 means only a
			// is non-NULL. A NULL text field contributes no varwidth flag.
			image := "112 0 0 0 -1 -1 -1 -1 " + nteOIDBytes(typ, 4) + " -1 -1 -1 -1 0 0 2 0 1 0 24 1 1 0 0 0"
			fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_null_composite'::regclass", nteByrefConst(typ, 0, -1, 28, image), nil, "")
		})
	}
}
