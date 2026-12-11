package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	hstoreIndexMatch     = `a=>NULL,b=>2`
	hstoreIndexCrossed   = `a=>2,b=>NULL`
	hstoreIndexFirstFive = `(1,'a=>NULL,b=>2'),(2,'a=>2,b=>NULL'),(3,'a=>"NULL"'),(4,''),(5,NULL)`
	hstoreIndexAllEight  = hstoreIndexFirstFive + `,(6,'b=>2'),(7,'a=>NULL,b=>2'),(8,'""=>""')`
)

func hstoreIndexHeld(t *testing.T, p *fixture.Pair, c *sql.Conn, q string) fixture.HeldStatement {
	t.Helper()
	stmt, err := c.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stmt.Close(); err != nil {
			t.Error(err)
		}
	})
	return fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
}

func hstoreIndexIDs(q string, ids []int64, args ...any) fixture.Step {
	s := hstoreComparisonIDs(q, ids...)
	s.Args = args
	return s
}

func hstoreIndexWhere(table, predicate string, ids ...int64) fixture.Step {
	return hstoreIndexIDs("SELECT id FROM "+table+" WHERE "+predicate+" ORDER BY id", ids)
}

func hstoreIndexWitnesses(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, mutated bool) {
	t.Helper()
	for _, tc := range []struct {
		predicate     string
		before, after []int64
	}{
		{`h @> 'a=>NULL,b=>2'`, []int64{1, 7}, []int64{9}},
		{`h @> 'a=>NULL'`, []int64{1, 7}, []int64{9}},
		{`h @> 'a=>"NULL"'`, []int64{3}, []int64{3}},
		{`h ? 'a'`, []int64{1, 2, 3, 7}, []int64{1, 2, 3, 9}},
		{`h ? 'absent'`, nil, nil},
		{`h ? ''`, []int64{8}, []int64{8}},
		{`h ?| ARRAY['missing',NULL,'b','b']`, []int64{1, 2, 6, 7}, []int64{1, 2, 6, 9}},
		{`h ?& ARRAY['b',NULL,'a','a']`, []int64{1, 2, 7}, []int64{1, 2, 9}},
		{`h ?& '[0:1][2:3]={{b,NULL},{a,a}}'::text[]`, []int64{1, 2, 7}, []int64{1, 2, 9}},
		{`h @> ''::hstore`, []int64{1, 2, 3, 4, 6, 7, 8}, []int64{1, 2, 3, 4, 6, 8, 9}},
		{`h ?& '{}'::text[]`, []int64{1, 2, 3, 4, 6, 7, 8}, []int64{1, 2, 3, 4, 6, 8, 9}},
		{`h ?& ARRAY[NULL::text]`, []int64{1, 2, 3, 4, 6, 7, 8}, []int64{1, 2, 3, 4, 6, 8, 9}},
		{`h ?| '{}'::text[]`, nil, nil},
		{`h ?| ARRAY[NULL::text]`, nil, nil},
		{`h @> NULL::hstore`, nil, nil},
		{`h ? NULL::text`, nil, nil},
		{`h ?| NULL::text[]`, nil, nil},
		{`h ?& NULL::text[]`, nil, nil},
		{`h <@ 'a=>NULL,b=>2'`, []int64{1, 4, 6, 7}, []int64{4, 6, 9}},
		{`'a=>NULL,b=>2' <@ h`, []int64{1, 7}, []int64{9}},
		{`h = 'b=>2,a=>NULL'`, []int64{1, 7}, []int64{9}},
	} {
		ids := tc.before
		if mutated {
			ids = tc.after
		}
		hstoreIndexBoth(t, p, b, c, hstoreIndexWhere("hs_idx_pred", tc.predicate, ids...))
	}
}

func hstoreIndexProjection(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	q := "SELECT id,h @> $1::text::hstore AS exact,h ? $2::text AS present,h ?| $3::text[] AS any_key,h ?& $4::text[] AS all_keys FROM hs_idx_pred ORDER BY id"
	held := hstoreIndexHeld(t, p, c, q)
	for _, tc := range []struct {
		args []any
		rows [][]any
	}{
		{[]any{hstoreIndexMatch, "a", "{missing,NULL,b,b}", "{b,NULL,a,a}"}, [][]any{
			{int64(1), true, true, true, true}, {int64(2), false, true, true, true}, {int64(3), false, true, false, false}, {int64(4), false, false, false, false},
			{int64(5), nil, nil, nil, nil}, {int64(6), false, false, true, false}, {int64(7), true, true, true, true}, {int64(8), false, false, false, false},
		}},
		{[]any{`a=>"NULL"`, "", "{NULL}", "{NULL}"}, [][]any{
			{int64(1), false, false, false, true}, {int64(2), false, false, false, true}, {int64(3), true, false, false, true}, {int64(4), false, false, false, true},
			{int64(5), nil, nil, nil, nil}, {int64(6), false, false, false, true}, {int64(7), false, false, false, true}, {int64(8), false, true, false, true},
		}},
		{[]any{nil, nil, nil, nil}, [][]any{
			{int64(1), nil, nil, nil, nil}, {int64(2), nil, nil, nil, nil}, {int64(3), nil, nil, nil, nil}, {int64(4), nil, nil, nil, nil},
			{int64(5), nil, nil, nil, nil}, {int64(6), nil, nil, nil, nil}, {int64(7), nil, nil, nil, nil}, {int64(8), nil, nil, nil, nil},
		}},
	} {
		s := fixture.Select(q, []string{"id", "exact", "present", "any_key", "all_keys"}, []string{"INT4", "BOOL", "BOOL", "BOOL", "BOOL"}, tc.rows, tc.args...)
		hstoreIndexBoth(t, p, b, c, s)
		hstoreRun(t, p, b, held, s)
	}
}

func TestReferenceHstoreIndexPredicates(t *testing.T) {
	hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		hstoreInstall(t, p, b, c)
		run := func(s fixture.Step) { hstoreRun(t, p, b, c, s) }
		run(fixture.Exec("CREATE TABLE hs_idx_pred(id integer NOT NULL,h hstore)", 0))
		run(fixture.Exec("INSERT INTO hs_idx_pred VALUES "+hstoreIndexAllEight, 8))
		q := "SELECT id FROM hs_idx_pred WHERE h @> $1::text::hstore ORDER BY id"
		held := hstoreIndexHeld(t, p, c, q)
		checkHeld := func(ids ...int64) { hstoreRun(t, p, b, held, hstoreIndexIDs(q, ids, hstoreIndexMatch)) }
		// No indexes, only GiST, only GIN. The PG preference encourages use
		// of the installed search method without treating EXPLAIN as portable.
		hstoreIndexWitnesses(t, p, b, c, false)
		checkHeld(1, 7)
		for _, method := range []string{"gist", "gin"} {
			run(fixture.Exec("CREATE INDEX hs_idx_isolated ON hs_idx_pred USING "+method+"(h)", 0))
			run(fixture.Exec("SET enable_seqscan=off", 0))
			hstoreIndexWitnesses(t, p, b, c, false)
			checkHeld(1, 7)
			run(fixture.Exec("RESET enable_seqscan", 0))
			run(fixture.Exec("DROP INDEX hs_idx_isolated", 0))
		}
		for _, sql := range []string{
			"CREATE INDEX hs_idx_pred_gist ON hs_idx_pred USING gist(h)",
			"CREATE INDEX hs_idx_pred_gin ON hs_idx_pred USING gin(h)",
			"CREATE INDEX hs_idx_pred_btree ON hs_idx_pred(h)",
			"CREATE INDEX hs_idx_pred_hash ON hs_idx_pred USING hash(h)",
			"CREATE UNIQUE INDEX hs_idx_pred_id ON hs_idx_pred(id)",
		} {
			run(fixture.Exec(sql, 0))
		}
		hstoreIndexProjection(t, p, b, c)
		run(fixture.Exec("INSERT INTO hs_idx_pred VALUES (9,'a=>NULL,b=>2')", 1))
		run(fixture.Prepared(fixture.Exec("UPDATE hs_idx_pred SET h=$1::text::hstore WHERE id=1", 1, hstoreIndexCrossed)))
		run(fixture.Exec("DELETE FROM hs_idx_pred WHERE id=7", 1))
		hstoreIndexWitnesses(t, p, b, c, true)
		checkHeld(9)

		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("SAVEPOINT keep_indexes", 0))
		run(fixture.Exec("INSERT INTO hs_idx_pred VALUES (10,'a=>NULL,b=>2')", 1))
		run(hstoreIndexWhere("hs_idx_pred", `h @> 'a=>NULL,b=>2'`, 9, 10))
		run(fixture.Exec("ROLLBACK TO keep_indexes", 0))
		run(hstoreIndexWhere("hs_idx_pred", `h @> 'a=>NULL,b=>2'`, 9))
		run(fixture.Exec("UPDATE hs_idx_pred SET h='a=>NULL,b=>2' WHERE id=4", 1))
		run(hstoreIndexWhere("hs_idx_pred", `h @> 'a=>NULL,b=>2'`, 4, 9))
		run(fixture.Exec("ROLLBACK", 0))
		checkHeld(9)

		duplicate := fixture.ControlsReferenceDiagnostic("23505", `duplicate key value violates unique constraint "hs_idx_pred_id"`)
		duplicate.Detail = `Key (id)=(9) already exists.`
		duplicate.Schema, duplicate.Table, duplicate.Constraint = "public", "hs_idx_pred", "hs_idx_pred_id"
		for _, prepared := range []bool{false, true} {
			hstoreError(t, p, b, c, "INSERT INTO hs_idx_pred VALUES(11,'a=>NULL,b=>2'),(9,'never=>published')", prepared, false, false, duplicate)
			checkHeld(9)
			run(hstoreIndexWhere("hs_idx_pred", "id>0", 1, 2, 3, 4, 5, 6, 8, 9))
			run(hstoreIndexWhere("hs_idx_pred", `h ? 'never'`))
		}
		hstoreComparisonUniqueSetup(t, p, b, c)
		hstoreComparisonUniqueChecks(t, p, b, c)
	})
}
