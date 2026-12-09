package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePgTrgmIndexFeatureSmoke(t *testing.T) {
	for _, am := range []string{"gin", "gist"} {
		t.Run(am, func(t *testing.T) {
			pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
				run := pgTrgmRun(t, p, b, c)
				run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
				run(fixture.Exec("CREATE TABLE docs(id integer,s text)", 0))
				class := am + "_trgm_ops"
				var options any
				if am == "gist" {
					class += "(siglen=1)"
					options = "{siglen=1}"
					run(fixture.Exec("SET enable_bitmapscan=off", 0))
				}
				run(fixture.Exec("CREATE INDEX trgm_smoke ON docs USING "+am+" (s "+class+")", 0))
				run(fixture.Exec("INSERT INTO docs VALUES(1,'cat'),(2,'CAT'),(3,'cat cat'),(4,''),(5,NULL)", 5))
				run(fixture.Select(`SELECT attoptions,pg_index_column_has_property(attrelid,1,'distance_orderable') AS distance
					FROM pg_attribute WHERE attrelid='trgm_smoke'::regclass AND attnum=1`, []string{"attoptions", "distance"},
					[]string{"_TEXT", "BOOL"}, [][]any{{options, am == "gist"}},
				))
				run(fixture.Exec("SET enable_seqscan=off", 0))
				const like = "SELECT id FROM docs WHERE s LIKE '%' ORDER BY id"
				pgTrgmIndexPath(t, p, b, c, like, am, "trgm_smoke", "")
				run(pgTrgmIndexIDs(like, []int64{1, 2, 3, 4}))
				pgTrgmIndexPath(t, p, b, c, "SELECT id FROM docs WHERE s='cat' ORDER BY id", am, "trgm_smoke", "")
				const eq = pgTrgmIndexControlEquality
				held := pgTrgmIndexHold(t, p, b, c, eq)
				held(pgTrgmIndexIDs(eq, []int64{1}, "cat"))
				pgTrgmIndexPath(t, p, b, c, "SELECT id FROM docs ORDER BY s <-> 'cat' LIMIT 2", am, "trgm_smoke", "<-> ")
				run(fixture.Prepared(fixture.Select("SELECT id,s <-> $1::text AS d FROM docs ORDER BY d NULLS LAST,id LIMIT 2",
					[]string{"id", "d"}, []string{"INT4", "FLOAT4"}, [][]any{{int64(1), float64(0)}, {int64(2), float64(0)}}, "cat")))
				run(fixture.Exec("UPDATE docs SET s='dog' WHERE id=1", 1))
				held(pgTrgmIndexIDs(eq, nil, "cat"))
				run(fixture.Exec("INSERT INTO docs VALUES(6,'cat')", 1))
				held(pgTrgmIndexIDs(eq, []int64{6}, "cat"))
				if !b.PG {
					dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
					if !strings.Contains(dump, `"public"."`+am+`_trgm_ops"`) {
						t.Fatal("Dump omitted qualified trigram class")
					}
					if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
						t.Fatal(err)
					}
					if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
						t.Fatal(err)
					}
					pgTrgmIndexPath(t, p, b, c, "SELECT id FROM docs WHERE s='cat' ORDER BY id", am, "trgm_smoke", "")
					held(pgTrgmIndexIDs(eq, []int64{6}, "cat"))
					run(fixture.Exec("INSERT INTO docs VALUES(7,'cat')", 1))
					held(pgTrgmIndexIDs(eq, []int64{6, 7}, "cat"))
				}
			})
		})
	}
}
