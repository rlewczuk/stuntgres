package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePartialIndexConcurrentLifecycleTargets(t *testing.T) {
	targets := []struct {
		name  string
		setup []string
		table string
	}{
		{
			name:  "unlogged",
			setup: []string{"CREATE UNLOGGED TABLE t (id INT, a INT)"},
			table: "t",
		},
		{
			name: "logged-leaf",
			setup: []string{
				"CREATE TABLE p (id INT, a INT) PARTITION BY RANGE (id)",
				"CREATE TABLE leaf PARTITION OF p FOR VALUES FROM (0) TO (100)",
			},
			table: "leaf",
		},
		{
			name: "unlogged-leaf",
			setup: []string{
				"CREATE TABLE p (id INT, a INT) PARTITION BY RANGE (id)",
				"CREATE UNLOGGED TABLE leaf PARTITION OF p FOR VALUES FROM (0) TO (100)",
			},
			table: "leaf",
		},
	}
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				c, reader, builder := fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b)
				readerPID, builderPID := fixture.ConcurrentIndexPID(t, p, b, reader), fixture.ConcurrentIndexPID(t, p, b, builder)
				for _, q := range target.setup {
					fixture.ConcurrentIndexExec(t, p, b, c, q, 0)
				}
				fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO "+target.table+" VALUES (1,10),(2,NULL),(3,30)", 3)
				create := "CREATE INDEX CONCURRENTLY IF NOT EXISTS ix ON " + target.table + " (a) WHERE a IS NOT NULL"
				valid := stuntgres.IndexState{Ready: true, Valid: true, Live: true}
				worker := fixture.ConcurrentIndexStart(t, p, builder, create, true)
				if err := worker.Join(t, p); err != nil {
					t.Fatal(err)
				}
				oid := concurrentTargetMetadata(t, p, c, "ix", target.table, valid)
				concurrentTargetSkip(t, p, b, create, "ix", target.table, oid, valid)
				fixture.ConcurrentIndexExec(t, p, b, c, "DROP INDEX ix", 0)

				fixture.ConcurrentIndexExec(t, p, b, reader, "BEGIN ISOLATION LEVEL REPEATABLE READ", 0)
				fixture.RunStep(t, p.Ctx, reader, b.Recorder,
					fixture.PartialIndexIDs("SELECT id FROM "+target.table+" WHERE a IS NOT NULL ORDER BY id", 1, 3))
				worker = fixture.ConcurrentIndexStart(t, p, builder, create, true)
				invalid := stuntgres.IndexState{Ready: true, Live: true}
				fixture.ConcurrentIndexWait(t, p, b, "ix", invalid, builderPID, readerPID, "waiting for old snapshots")
				cancelPartialConcurrentBuild(t, p, b, builderPID, worker.Cancel, worker.Join)
				fixture.ConcurrentIndexWait(t, p, b, "ix", invalid, 0, 0, "")
				if !b.PG {
					fixture.ConcurrentIndexDumpInvalid(t, p, "ix")
				}
				invalidOID := concurrentTargetMetadata(t, p, c, "ix", target.table, invalid)
				fixture.ConcurrentIndexExec(t, p, b, reader, "COMMIT", 0)
				concurrentTargetSkip(t, p, b, create, "ix", target.table, invalidOID, invalid)
				fixture.ConcurrentIndexExec(t, p, b, c, "DROP INDEX ix", 0)
				fixture.ConcurrentIndexExec(t, p, b, c, create, 0)
				concurrentTargetMetadata(t, p, c, "ix", target.table, valid)
			})
		})
	}
}

func concurrentTargetSkip(t *testing.T, p *fixture.Pair, b fixture.Backend, create, name, table string, oid int64, want stuntgres.IndexState) {
	t.Helper()
	var notices []fixture.Diagnostic
	_, skipping, recorder := fixture.NoticeReferencePool(t, p, b.PG, &notices)
	fixture.RunStep(t, p.Ctx, skipping, recorder, fixture.Exec(create, 0))
	notice := fixture.Diagnostic{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "42P07", Message: `relation "` + name + `" already exists, skipping`}
	if len(notices) != 1 || notices[0] != notice {
		t.Fatalf("IF NOT EXISTS notices: got %+v, want %+v", notices, notice)
	}
	if after := concurrentTargetMetadata(t, p, skipping, name, table, want); after != oid {
		t.Fatalf("IF NOT EXISTS replaced %s: oid %d became %d", name, oid, after)
	}
}

func concurrentTargetMetadata(t *testing.T, p *fixture.Pair, c *sql.Conn, name, table string, want stuntgres.IndexState) int64 {
	t.Helper()
	var oid, keys, attrs int64
	var columns string
	var unique, partial, expression bool
	var state stuntgres.IndexState
	err := c.QueryRowContext(p.Ctx, `SELECT indexrelid::bigint,indnkeyatts,indnatts,indkey::text,
		indisunique,indpred IS NOT NULL,indexprs IS NOT NULL,indisready,indisvalid,indislive
		FROM pg_catalog.pg_index WHERE indexrelid=$1::regclass AND indrelid=$2::regclass`, name, table).
		Scan(&oid, &keys, &attrs, &columns, &unique, &partial, &expression, &state.Ready, &state.Valid, &state.Live)
	if err != nil {
		t.Fatalf("read %s metadata: %v", name, err)
	}
	if oid <= 0 || keys != 1 || attrs != 1 || columns != "2" || unique || !partial || expression || state != want {
		t.Fatalf("%s: oid=%d keys=%d attrs=%d indkey=%q unique=%t partial=%t expression=%t state=%+v; want positive oid, 1 key/attr, indkey \"2\", nonunique partial without key expressions, state %+v",
			name, oid, keys, attrs, columns, unique, partial, expression, state, want)
	}
	return oid
}
