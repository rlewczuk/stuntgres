package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

const (
	multicolumnGINDefinition  = `gin(a,v,b)`
	multicolumnGiSTDefinition = `gist(r,p,z)`
	multicolumnBRINDefinition = `brin(n,s,id) WITH(pages_per_range=2)`
)

func multicolumnGINSeed(run func(fixture.Step)) {
	run(fixture.Exec(`CREATE TABLE mc_gin(id integer,a integer[],v tsvector,b integer[])`, 0))
	run(fixture.Exec(`INSERT INTO mc_gin VALUES
		(1,'{2}','cat:1','{9}'),(2,'{2}','dog:1','{9}'),(3,'{9}','cat:1','{8}'),
		(4,'{}','','{9}'),(5,NULL,'cat:1','{9}'),(6,'{2}',NULL,NULL)`, 6))
}

func multicolumnGiSTSeed(run func(fixture.Step)) {
	run(fixture.Exec(`CREATE TABLE mc_gist(id integer,r int4range,p point,z int4range)`, 0))
	run(fixture.Exec(`INSERT INTO mc_gist VALUES
		(1,'[1,3)','(0,0)','[7,9)'),(2,'[1,3)','(9,9)','[7,9)'),(3,'[7,9)','(0,0)','empty'),
		(4,'empty','(9,9)','[7,9)'),(5,NULL,'(0,0)','[7,9)'),(6,'[1,3)',NULL,NULL)`, 6))
}

func TestReferenceIndexMulticolumnSubsets(t *testing.T) {
	type subset struct {
		name, predicate string
		ids             []int64
	}
	for _, tc := range []struct {
		method, table, definition string
		seed                      func(func(fixture.Step))
		subsets                   []subset
		sparse                    subset
		heldPredicate             string
		heldArgs                  []any
	}{
		{
			method: "gin", table: "mc_gin", definition: multicolumnGINDefinition, seed: multicolumnGINSeed,
			subsets: []subset{
				{"first", `a @> '{2}'::integer[]`, []int64{1, 2, 6}},
				{"later", `v @@ 'cat'::tsquery`, []int64{1, 3, 5}},
				{"combined", `a @> '{2}'::integer[] AND v @@ 'cat'::tsquery`, []int64{1}},
				{"nonmember", `v @@ 'cat'::tsquery AND a <> '{2}'::integer[]`, []int64{3}},
			},
			sparse:        subset{"sparse", `v @@ 'cat'::tsquery AND b @> '{9}'::integer[]`, []int64{1, 5}},
			heldPredicate: `v @@ $1::tsquery AND b @> $2::integer[]`,
			heldArgs:      []any{"cat", "{9}"},
		},
		{
			method: "gist", table: "mc_gist", definition: multicolumnGiSTDefinition, seed: multicolumnGiSTSeed,
			subsets: []subset{
				{"first", `r @> 2`, []int64{1, 2, 6}},
				{"later", `p ~= '(0,0)'::point`, []int64{1, 3, 5}},
				{"combined", `r @> 2 AND p ~= '(0,0)'::point`, []int64{1}},
				{"nonmember", `r <> '[1,3)'::int4range`, []int64{3, 4}},
			},
			sparse:        subset{"sparse", `p ~= '(0,0)'::point AND z @> 8`, []int64{1, 5}},
			heldPredicate: `p ~= $1::point AND z @> $2::integer`,
			heldArgs:      []any{"(0,0)", 8},
		},
		{
			method: "brin", table: "t", definition: multicolumnBRINDefinition, seed: brinIndexSeed,
			subsets: []subset{
				{"first", `n >= 4`, []int64{2, 3, 5, 6}},
				{"later", `s < 'g'`, []int64{1, 3, 6}},
				{"combined", `n >= 4 AND s < 'g'`, []int64{3, 6}},
				{"lossy_empty", `n >= 4 AND s = 'a'`, nil},
				{"nonmember", `n >= 4 AND s LIKE 'd%'`, []int64{3, 6}},
			},
			sparse:        subset{"sparse", `s < 'g' AND id < 5`, []int64{1, 3}},
			heldPredicate: `s < $1::text AND id < $2::integer`,
			heldArgs:      []any{"g", 5},
		},
	} {
		t.Run(tc.method, func(t *testing.T) {
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				tc.seed(run)
				query := func(predicate string) string {
					return "SELECT id FROM " + tc.table + " WHERE " + predicate + " ORDER BY id"
				}
				heldSQL := query(tc.heldPredicate)
				held := classHeld(t, p, conn, heldSQL)
				check := func(t *testing.T) {
					for _, sub := range tc.subsets {
						t.Run(sub.name, func(t *testing.T) {
							classRoutes(t, p, b, conn, ginIDs(query(sub.predicate), sub.ids))
						})
					}
					t.Run(tc.sparse.name, func(t *testing.T) {
						classRoutes(t, p, b, conn, ginIDs(query(tc.sparse.predicate), tc.sparse.ids))
					})
					t.Run("held_sparse", func(t *testing.T) {
						fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(heldSQL, tc.sparse.ids, tc.heldArgs...))
					})
				}

				// Both phases use the same fixed predicate truths, not captured results.
				t.Run("without_index", check)
				run(fixture.Exec("CREATE INDEX mc_"+tc.method+"_i ON "+tc.table+" USING "+tc.definition, 0))
				t.Run("with_index", check)
			})
		})
	}
}
