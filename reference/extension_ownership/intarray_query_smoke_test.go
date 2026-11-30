package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceIntarrayQueryFeatureSmoke(t *testing.T) {
	intarrayQueryScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		s := fixture.Select(`SELECT ARRAY[1,2] OPERATOR(ia_provider.@@) '1&2'::ia_provider.query_int AS matched,
			'1&!2'::ia_provider.query_int OPERATOR(ia_provider.~~) ARRAY[1,2] AS rejected,
			'{}'::integer[] OPERATOR(ia_provider.@@) '!1'::ia_provider.query_int AS empty_not`,
			[]string{"matched", "rejected", "empty_not"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{true, false, true}})
		s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			cols, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			intarrayQueryBoolMetadata(t, cols, false, b.PG)
		}
		intarrayQueryBoth(t, p, b, c, s)
		intarrayQuerySeed(t, p, b, c)
		intarrayQueryBoth(t, p, b, c, intarrayQueryView(b))
		if !b.PG {
			dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
				t.Fatal(err)
			}
		}
		intarrayQueryBoth(t, p, b, c, intarrayQueryWrongRowStep())
		intarrayQueryBoth(t, p, b, c, intarrayQueryView(b))
	})
}
