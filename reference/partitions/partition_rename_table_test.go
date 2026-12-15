package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePartitionRenameTable(t *testing.T) {
	cases := []struct {
		name    string
		indexed bool
	}{
		{name: "plain"},
		{name: "indexed", indexed: true},
	}
	for _, tc := range cases {
		for _, route := range []struct {
			name     string
			prepared bool
		}{{name: "direct"}, {name: "prepared", prepared: true}} {
			t.Run(tc.name+"/"+route.name, func(t *testing.T) {
				fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					tableRenameScenario(t, p, b, tc.indexed, route.prepared)
				})
			})
		}
	}
}

func tableRenameScenario(t *testing.T, p *fixture.Pair, b fixture.Backend, indexed, prepared bool) {
	t.Helper()
	runOn := func(x fixture.Executor, s fixture.Step) {
		s.Prepared = prepared
		fixture.RunStep(t, p.Ctx, x, b.Recorder, s)
	}
	run := func(s fixture.Step) { runOn(b.DB, s) }
	assertMissing := func(parent, leaf string) {
		t.Helper()
		run(fixture.Select("SELECT count(*) FROM pg_class WHERE relname IN ($1, $2)",
			[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}, parent, leaf))
	}

	run(fixture.Exec("CREATE TABLE p_new (k int) PARTITION BY RANGE(k)", 0))
	run(fixture.Exec("CREATE TABLE c_new PARTITION OF p_new FOR VALUES FROM (0) TO (1)", 0))
	if indexed {
		run(fixture.Exec("CREATE INDEX rename_table_idx ON p_new (k)", 0))
	}
	before := partitionRenameOIDs(t, p, b, "p_new", "c_new", indexed)

	run(fixture.Exec("ALTER TABLE p_new RENAME TO p", 0))
	run(fixture.Exec("ALTER TABLE c_new RENAME TO c", 0))
	assertMissing("p_new", "c_new")
	if after := partitionRenameOIDs(t, p, b, "p", "c", indexed); after != before {
		t.Fatalf("partition or index inheritance OIDs changed after rename: got %v, want %v", after, before)
	}
	run(fixture.Exec("INSERT INTO p VALUES (0)", 1))
	run(fixture.RangePartitionRows("SELECT k FROM c", 0))

	tx, err := b.DB.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	runOn(tx, fixture.Exec("ALTER TABLE p RENAME TO p_pending", 0))
	runOn(tx, fixture.RangePartitionError("ALTER TABLE c RENAME TO p_pending", "42P07",
		`relation "p_pending" already exists`, fixture.Diagnostic{}))
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	assertMissing("p_pending", "p_new")
	if after := partitionRenameOIDs(t, p, b, "p", "c", indexed); after != before {
		t.Fatalf("partition or index inheritance OIDs changed after rollback: got %v, want %v", after, before)
	}
	run(fixture.Exec("INSERT INTO p VALUES (0)", 1))
	run(fixture.RangePartitionRows("SELECT k FROM c", 0, 0))
}

func partitionRenameOIDs(t *testing.T, p *fixture.Pair, b fixture.Backend, parent, leaf string, indexed bool) [4]int64 {
	t.Helper()
	var oids [4]int64
	if err := b.DB.QueryRowContext(p.Ctx, `SELECT h.inhparent::bigint, h.inhrelid::bigint
		FROM pg_inherits h
		JOIN pg_class parent ON parent.oid = h.inhparent
		JOIN pg_class leaf ON leaf.oid = h.inhrelid
		WHERE parent.relname = $1 AND leaf.relname = $2`, parent, leaf).Scan(&oids[0], &oids[1]); err != nil {
		t.Fatalf("table inheritance for %s and %s: %v", parent, leaf, err)
	}
	if indexed {
		if err := b.DB.QueryRowContext(p.Ctx, `SELECT h.inhparent::bigint, h.inhrelid::bigint
			FROM pg_inherits h
			JOIN pg_index parent_index ON parent_index.indexrelid = h.inhparent
			JOIN pg_index leaf_index ON leaf_index.indexrelid = h.inhrelid
			WHERE parent_index.indrelid = $1::oid AND leaf_index.indrelid = $2::oid`,
			oids[0], oids[1]).Scan(&oids[2], &oids[3]); err != nil {
			t.Fatalf("index inheritance for %s and %s: %v", parent, leaf, err)
		}
	}
	return oids
}
