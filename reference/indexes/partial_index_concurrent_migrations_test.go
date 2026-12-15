package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePartialIndexConcurrentMigrations(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := fixture.ConcurrentIndexConn(t, p, b)
		exec := func(q string, n int64) { fixture.ConcurrentIndexExec(t, p, b, c, q, n) }
		for _, q := range []string{
			"CREATE TABLE runs (id INT, idempotency_key TEXT, readable_status TEXT) PARTITION BY RANGE (id)",
			"CREATE TABLE runs_logged PARTITION OF runs FOR VALUES FROM (0) TO (100)",
			"CREATE UNLOGGED TABLE runs_unlogged PARTITION OF runs FOR VALUES FROM (100) TO (200)",
		} {
			exec(q, 0)
		}
		exec("INSERT INTO runs VALUES (1,'k1','OK'),(2,NULL,'FAILED'),(101,'k2','FAILED'),(102,NULL,'OK')", 4)
		leafIndexes := []struct{ name, query string }{
			{"runs_logged_idem_idx", "CREATE INDEX CONCURRENTLY IF NOT EXISTS runs_logged_idem_idx ON runs_logged (idempotency_key) WHERE idempotency_key IS NOT NULL"},
			{"runs_unlogged_idem_idx", "CREATE INDEX CONCURRENTLY IF NOT EXISTS runs_unlogged_idem_idx ON runs_unlogged (idempotency_key) WHERE idempotency_key IS NOT NULL"},
			{"runs_logged_failed_idx", "CREATE INDEX CONCURRENTLY IF NOT EXISTS runs_logged_failed_idx ON runs_logged (readable_status) WHERE readable_status = 'FAILED'"},
			{"runs_unlogged_failed_idx", "CREATE INDEX CONCURRENTLY IF NOT EXISTS runs_unlogged_failed_idx ON runs_unlogged (readable_status) WHERE readable_status = 'FAILED'"},
		}
		for _, leaf := range leafIndexes {
			exec(leaf.query, 0)
		}
		leafOIDs := concurrentMigrationOIDs(t, p, c, leafIndexes)
		exec("CREATE INDEX IF NOT EXISTS runs_idem_idx ON runs (idempotency_key) WHERE idempotency_key IS NOT NULL", 0)
		exec("CREATE INDEX IF NOT EXISTS runs_failed_idx ON runs (readable_status) WHERE readable_status = 'FAILED'", 0)

		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
			`SELECT p.relname AS parent,c.relname AS child,c.oid::bigint AS oid
				FROM pg_inherits h JOIN pg_class p ON p.oid=h.inhparent JOIN pg_class c ON c.oid=h.inhrelid
				WHERE p.relname IN ('runs_idem_idx','runs_failed_idx')
				ORDER BY p.relname,c.relname`,
			[]string{"parent", "child", "oid"}, []string{"NAME", "NAME", "INT8"},
			[][]any{
				{"runs_failed_idx", "runs_logged_failed_idx", leafOIDs["runs_logged_failed_idx"]},
				{"runs_failed_idx", "runs_unlogged_failed_idx", leafOIDs["runs_unlogged_failed_idx"]},
				{"runs_idem_idx", "runs_logged_idem_idx", leafOIDs["runs_logged_idem_idx"]},
				{"runs_idem_idx", "runs_unlogged_idem_idx", leafOIDs["runs_unlogged_idem_idx"]},
			}))
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
			`SELECT c.relname AS relname,i.indkey::text AS indkey,i.indisunique AS isunique,
				i.indpred IS NOT NULL AS partial,i.indexprs IS NOT NULL AS expression,i.indisready AS ready,
				i.indisvalid AS valid,i.indislive AS live,i.indnkeyatts::bigint AS keys,i.indnatts::bigint AS attrs
				FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
				WHERE c.relname IN ('runs_idem_idx','runs_logged_idem_idx','runs_unlogged_idem_idx',
					'runs_failed_idx','runs_logged_failed_idx','runs_unlogged_failed_idx')
				ORDER BY c.relname`,
			[]string{"relname", "indkey", "isunique", "partial", "expression", "ready", "valid", "live", "keys", "attrs"},
			[]string{"NAME", "TEXT", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "INT8", "INT8"},
			[][]any{
				{"runs_failed_idx", "3", false, true, false, true, true, true, int64(1), int64(1)},
				{"runs_idem_idx", "2", false, true, false, true, true, true, int64(1), int64(1)},
				{"runs_logged_failed_idx", "3", false, true, false, true, true, true, int64(1), int64(1)},
				{"runs_logged_idem_idx", "2", false, true, false, true, true, true, int64(1), int64(1)},
				{"runs_unlogged_failed_idx", "3", false, true, false, true, true, true, int64(1), int64(1)},
				{"runs_unlogged_idem_idx", "2", false, true, false, true, true, true, int64(1), int64(1)},
			}))

		fixture.RunStep(t, p.Ctx, c, b.Recorder,
			fixture.PartialIndexIDs("SELECT id FROM runs WHERE idempotency_key IS NOT NULL ORDER BY id", 1, 101))
		fixture.RunStep(t, p.Ctx, c, b.Recorder,
			fixture.PartialIndexIDs("SELECT id FROM runs WHERE readable_status = 'FAILED' ORDER BY id", 2, 101))
		exec("INSERT INTO runs VALUES (3,'k3','FAILED'),(103,'k4','OK')", 2)
		exec("UPDATE runs SET readable_status='FAILED' WHERE id=103", 1)
		exec("DELETE FROM runs WHERE id=1", 1)
		fixture.RunStep(t, p.Ctx, c, b.Recorder,
			fixture.PartialIndexIDs("SELECT id FROM runs WHERE idempotency_key IS NOT NULL ORDER BY id", 3, 101, 103))
		fixture.RunStep(t, p.Ctx, c, b.Recorder,
			fixture.PartialIndexIDs("SELECT id FROM runs WHERE readable_status = 'FAILED' ORDER BY id", 2, 3, 101, 103))
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
			"SELECT id,idempotency_key,readable_status FROM runs ORDER BY id",
			[]string{"id", "idempotency_key", "readable_status"}, []string{"INT4", "TEXT", "TEXT"},
			[][]any{
				{int64(2), nil, "FAILED"},
				{int64(3), "k3", "FAILED"},
				{int64(101), "k2", "FAILED"},
				{int64(102), nil, "OK"},
				{int64(103), "k4", "FAILED"},
			}))
	})
}

func concurrentMigrationOIDs(t *testing.T, p *fixture.Pair, c *sql.Conn, leaf []struct{ name, query string }) map[string]int64 {
	t.Helper()
	oids := make(map[string]int64, len(leaf))
	for _, index := range leaf {
		var oid int64
		err := c.QueryRowContext(p.Ctx, `SELECT oid::bigint FROM pg_class WHERE relname=$1`, index.name).Scan(&oid)
		if err != nil || oid <= 0 {
			t.Fatalf("leaf index %s identity: %d %v", index.name, oid, err)
		}
		oids[index.name] = oid
	}
	return oids
}
