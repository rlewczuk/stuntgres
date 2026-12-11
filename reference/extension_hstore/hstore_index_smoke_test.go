package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

const hstoreIndexSmokeTable = "hs_idx_smoke"

type hstoreIndexSmokeStatements struct {
	exists, contains fixture.HeldStatement
}

func hstoreIndexSmokePrepare(t *testing.T, p *fixture.Pair, c *sql.Conn) hstoreIndexSmokeStatements {
	t.Helper()
	return hstoreIndexSmokeStatements{
		exists:   hstoreIndexHeld(t, p, c, "SELECT id FROM "+hstoreIndexSmokeTable+" WHERE h ? $1::text ORDER BY id"),
		contains: hstoreIndexHeld(t, p, c, "SELECT id FROM "+hstoreIndexSmokeTable+" WHERE h @> $1::text::hstore ORDER BY id"),
	}
}

func hstoreIndexSmokeMatches(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, held hstoreIndexSmokeStatements, exists, contains []int64) {
	t.Helper()
	for _, tc := range []struct {
		statement fixture.HeldStatement
		value     string
		ids       []int64
	}{
		{held.exists, "a", exists},
		{held.contains, hstoreIndexMatch, contains},
	} {
		s := hstoreIndexIDs(tc.statement.SQL, tc.ids, tc.value)
		hstoreIndexBoth(t, p, b, c, s)
		hstoreRun(t, p, b, tc.statement, s)
	}
	hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(hstoreIndexSmokeTable, `h = 'b=>2,a=>NULL'`, contains...))
}

func hstoreIndexSmokeLoaded(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, held hstoreIndexSmokeStatements) {
	t.Helper()
	const table = hstoreIndexSmokeTable
	hstoreIndexPersistentKeys(t, p, b, c, table, false)
	hstoreIndexBoth(t, p, b, c, hstoreIndexDataStep(b, table, [][]any{
		{int64(2), `"a"=>NULL, "b"=>"2"`}, {int64(3), `"a"=>"NULL"`}, {int64(4), ""}, {int64(5), nil},
	}))
	hstoreIndexSmokeMatches(t, p, b, c, held, []int64{2, 3}, []int64{2})
	hstoreRun(t, p, b, c, fixture.Prepared(fixture.Exec("INSERT INTO "+table+" VALUES (6,$1::text::hstore)", 1, hstoreIndexMatch)))
	hstoreIndexSmokeMatches(t, p, b, c, held, []int64{2, 3, 6}, []int64{2, 6})
}

func TestReferenceHstoreIndexFeatureSmoke(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, hstoreIndexSchema)
	hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		const table = hstoreIndexSmokeTable
		hstoreIndexSetup(t, p, b, c, table, hstoreIndexFirstFive, 5, false)
		hstoreIndexPersistentKeys(t, p, b, c, table, false)
		held := hstoreIndexSmokePrepare(t, p, c)
		hstoreIndexSmokeMatches(t, p, b, c, held, []int64{1, 2, 3}, []int64{1})
		hstoreIndexBoth(t, p, b, c, fixture.Select("SELECT h @> 'a=>NULL,b=>2' AS matched FROM "+table+" WHERE id=5", []string{"matched"}, []string{"BOOL"}, [][]any{{nil}}))
		hstoreRun(t, p, b, c, fixture.Prepared(fixture.Exec("UPDATE "+table+" SET h=$1::text::hstore WHERE id=2", 1, hstoreIndexMatch)))
		hstoreRun(t, p, b, c, fixture.Exec("DELETE FROM "+table+" WHERE id=1", 1))
		hstoreIndexSmokeMatches(t, p, b, c, held, []int64{2, 3}, []int64{2})
		hstoreIndexBadSiglen(t, p, b, c, table, hstoreIndexSchema+".gist_hstore_ops")
		if !b.PG {
			dump := hstoreIndexDump(t, p)
			hstoreIndexResetRestore(t, p, b, c, table, dump)
			hstoreIndexPostgresReplay(t, p, dump, func(t *testing.T, pg fixture.Backend, conn *sql.Conn) {
				hstoreIndexSmokeLoaded(t, p, pg, conn, hstoreIndexSmokePrepare(t, p, conn))
			})
		}
		hstoreIndexSmokeLoaded(t, p, b, c, held)
	})
}
