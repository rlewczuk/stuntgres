package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePageinspectGISTRangeExpression(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		exec := func(query string) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(query, 0))
		}
		exec("SET search_path TO public")
		exec("SET quote_all_identifiers TO off")
		exec("CREATE TYPE public.review_range AS RANGE (subtype=integer)")
		exec("CREATE TABLE public.gist_owner_probe(lo_bound integer, hi_bound integer)")
		exec("CREATE INDEX gist_owner_probe_idx ON public.gist_owner_probe USING gist(review_range(lo_bound, hi_bound))")

		const index = "public.gist_owner_probe_idx"
		oid := gistTypeOID(t, p, c, "public.review_range")
		// The long varlena stores the live type OID, two int4 bounds and RANGE_LB_INC.
		page := gistImage(1, gistTuple(gistRange(oid, append(brinLE32(1), brinLE32(5)...), 2), nil))
		query := gistQuery(2)
		st, err := c.PrepareContext(p.Ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		held := fixture.HeldStatement{Executor: c, Statement: st, SQL: query}
		check := func(col string) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				"SELECT pg_get_indexdef($1::regclass, 1, true) AS key",
				[]string{"key"}, []string{"TEXT"}, [][]any{{col}}, index,
			))
			s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(25), false, `(` + col + `)=("[1,5)")`}})
			s.Args[1] = index
			s = gistMetadata(s, b.PG, false)
			gistBoth(t, p, b, c, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}

		const bare = "review_range(lo_bound, hi_bound)"
		const qualified = "public." + bare
		check(bare)
		exec("SET search_path TO pg_catalog")
		check(qualified)
		exec("CREATE FUNCTION gist_part.review_range(bigint, bigint) RETURNS bigint LANGUAGE SQL IMMUTABLE RETURN $1")
		exec("SET search_path TO gist_part, public")
		check(bare)
		exec("CREATE FUNCTION gist_part.review_range(integer, integer, integer DEFAULT 0) RETURNS integer LANGUAGE SQL IMMUTABLE RETURN $1")
		check(qualified)
		exec("DROP FUNCTION gist_part.review_range(integer, integer, integer)")
		exec("CREATE PROCEDURE gist_part.review_range(integer, integer, integer DEFAULT 0) LANGUAGE SQL AS 'SELECT 1'")
		check(qualified)
		exec("DROP PROCEDURE gist_part.review_range(integer, integer, integer)")
		check(bare)
		exec("CREATE FUNCTION gist_part.review_range(integer, integer) RETURNS integer LANGUAGE SQL IMMUTABLE RETURN $1")
		check(qualified)
		exec("SET search_path TO public, gist_part")
		check(bare)
		exec("ALTER FUNCTION public.review_range(integer, integer) RENAME TO old_review_range")
		exec("CREATE FUNCTION public.review_range(VARIADIC integer[]) RETURNS integer LANGUAGE SQL IMMUTABLE RETURN 1")
		exec("CREATE FUNCTION public.review_range(integer, VARIADIC integer[]) RETURNS integer LANGUAGE SQL IMMUTABLE RETURN 1")
		exec("ALTER FUNCTION public.old_review_range(integer, integer) RENAME TO review_range")
		check(bare)
	})
}
