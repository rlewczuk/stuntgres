package reference_test

import (
	"database/sql"
	"encoding/json"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceLtreeArrayGiSTFeatureSmoke(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION ltree", 0))
		run(fixture.Exec("CREATE TABLE la(id integer NOT NULL, v ltree[])", 0))
		run(fixture.Exec(`INSERT INTO la VALUES
			(1, '[0:2]={Top.Z,Top.A,Top.Z}'),
			(2, '{Z.Top,A.Top}'),
			(3, '{Top.Z,Z.Top}'),
			(4, '{}'),
			(5, NULL),
			(6, '{Other}')`, 6))
		run(fixture.Exec("CREATE INDEX la_i ON la USING gist(v gist__ltree_ops(siglen=1))", 0))

		// Direct and held query return only 1 and 3.
		run(laGiSTIDsStep("SELECT id FROM la WHERE v ~ 'Top.Z'::lquery ORDER BY id", []int64{1, 3}))
		const heldSQL = "SELECT id FROM la WHERE v ~ $1::text::lquery ORDER BY id"
		held := classHeld(t, p, conn, heldSQL)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(heldSQL, []int64{1, 3}, "Top.Z"))

		// First-match values, retained bounds/duplicates on row 1, whole NULL projects nil.
		run(laGiSTCustomSelect(b,
			"SELECT id, v, v ?~ 'Top.*'::lquery AS first_val FROM la WHERE v ~ 'Top.Z'::lquery ORDER BY id",
			[]string{"id", "v", "first_val"}, []string{"INT4", "_LTREE", "LTREE"},
			[][]any{
				{int64(1), "[0:2]={Top.Z,Top.A,Top.Z}", "Top.Z"},
				{int64(3), "{Top.Z,Z.Top}", "Top.Z"},
			}))
		run(laGiSTCustomSelect(b,
			"SELECT id, v FROM la WHERE id = 5",
			[]string{"id", "v"}, []string{"INT4", "_LTREE"},
			[][]any{{int64(5), nil}}))

		// Verify class, storage type, and {siglen=1}.
		run(fixture.Select(`SELECT k.opcname,
       k.opckeytype='public.ltree_gist'::regtype::oid AND a.atttypid=k.opckeytype AS storage,
       a.attoptions::text AS options
FROM pg_index i
JOIN pg_opclass k ON k.oid=i.indclass[0]
JOIN pg_attribute a ON a.attrelid=i.indexrelid AND a.attnum=1
WHERE i.indexrelid='public.la_i'::regclass::oid`,
			[]string{"opcname", "storage", "options"}, []string{"NAME", "BOOL", "TEXT"},
			[][]any{{"gist__ltree_ops", true, "{siglen=1}"}}))

		// Real PostgreSQL external boundary: verify physical GiST index scan with lossy recheck.
		if b.PG {
			laGiSTSmokePGExplain(t, p, conn)
		}
	})
}

func laGiSTSmokePGExplain(t *testing.T, p *fixture.Pair, conn *sql.Conn) {
	t.Helper()
	tx, err := conn.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(p.Ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(p.Ctx, "SET LOCAL enable_bitmapscan = off"); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	const explainSQL = "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF, FORMAT JSON) SELECT id FROM la WHERE v ~ 'Top.Z'::lquery"
	if err := tx.QueryRowContext(p.Ctx, explainSQL).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	type planNode struct {
		NodeType       string     `json:"Node Type"`
		IndexName      string     `json:"Index Name"`
		ActualRows     float64    `json:"Actual Rows"`
		RecheckRemoved int64      `json:"Rows Removed by Index Recheck"`
		Plans          []planNode `json:"Plans"`
	}
	var doc []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) != 1 {
		t.Fatalf("unexpected EXPLAIN JSON: %s (%v)", raw, err)
	}
	var found bool
	var visit func(planNode)
	visit = func(n planNode) {
		if n.IndexName == "la_i" {
			found = true
			if n.ActualRows != 2 || n.RecheckRemoved != 1 {
				t.Fatalf("la_i EXPLAIN: Actual Rows=%v (want 2), Rows Removed by Index Recheck=%d (want 1)\n%s",
					n.ActualRows, n.RecheckRemoved, raw)
			}
		}
		for _, child := range n.Plans {
			visit(child)
		}
	}
	visit(doc[0].Plan)
	if !found {
		t.Fatalf("la_i not used in EXPLAIN:\n%s", raw)
	}
}
