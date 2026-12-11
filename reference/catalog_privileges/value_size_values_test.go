package reference_test

import (
	"testing"
	"stuntgres/reference/fixture"
)

var valueSizeNames = []string{"pg_column_size","pg_column_compression","pg_column_toast_chunk_id"}

func valueSizeTriple(expression string, size any) fixture.Step {
	return fixture.Select("SELECT pg_column_size("+expression+") AS n,pg_column_compression("+expression+") AS c,pg_column_toast_chunk_id("+expression+") AS t", []string{"n","c","t"}, []string{"INT4","TEXT","OID"}, [][]any{{size,nil,nil}})
}

// Expectations are source-derived from PG18 varlena.c and the type-owned
// released layouts, not learned from the embedded engine.
func TestReferenceValueSizeValues(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, tc := range []struct { expression string; size any }{
		{"1::integer",int64(4)}, {"true",int64(1)}, {"1::smallint",int64(2)}, {"1::bigint",int64(8)},
		{"'abc'",int64(4)}, {"''",int64(1)}, {"'é'",int64(3)},
		{"'abc'::text",int64(7)}, {"''::text",int64(4)}, {"'é'::text",int64(6)},
		{"'abc'::varchar",int64(7)}, {"'abc'::char(5)",int64(9)},
		{`'\x0001ff'::bytea`,int64(7)}, {`'\x'::bytea`,int64(4)},
		{"NULL",nil}, {"NULL::text",nil}, {"NULL::integer",nil}, {"NULL::bytea",nil},
		{"('abc'::unknown)",int64(4)}, {"('abc'::text)::unknown",int64(4)},
	} {
		step := valueSizeTriple(tc.expression,tc.size)
		p.Step(t,step); p.Step(t,fixture.Prepared(step))
	}
	p.Step(t,fixture.Exec("CREATE DOMAIN value_size_domain AS text",0))
	for _, expression := range []string{"'abc'::value_size_domain","('abc'::value_size_domain)::text"} {
		step := valueSizeTriple(expression,int64(7));p.Step(t,step);p.Step(t,fixture.Prepared(step))
	}
}

func TestReferenceValueSizeHeld(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() { t.Run(backend.Name,func(t *testing.T) {
		q := "SELECT pg_column_size($1::text) AS n,pg_column_compression($1::text) AS c,pg_column_toast_chunk_id($1::text) AS t"
		statement,err := backend.DB.PrepareContext(p.Ctx,q);if err!=nil { t.Fatal(err) };defer statement.Close()
		held := fixture.HeldStatement{Executor:backend.DB,Statement:statement,SQL:q}
		for _, tc := range []struct { input any; size any }{{"abc",int64(7)},{"é",int64(6)},{nil,nil},{"",int64(4)},{"longer",int64(10)}} {
			step := fixture.Select(q,[]string{"n","c","t"},[]string{"INT4","TEXT","OID"},[][]any{{tc.size,nil,nil}},tc.input)
			fixture.RunStep(t,p.Ctx,held,backend.Recorder,step)
		}
	}) }
}
