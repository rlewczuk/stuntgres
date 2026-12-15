package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionAttach(t *testing.T) {
	referenceListScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
		run := partitionConstraintRun(t, p, b, prepared)
		run(fixture.Exec("CREATE TABLE parent (s text) PARTITION BY LIST(s)", 0))
		run(fixture.Exec("CREATE TABLE child (s text)", 0))
		run(fixture.Exec("ALTER TABLE parent ATTACH PARTITION child FOR VALUES IN ('a')", 0))
		run(fixture.Exec("INSERT INTO parent VALUES ('a')", 1))
		run(fixture.Select("SELECT * FROM child", []string{"s"}, []string{"TEXT"}, [][]any{{"a"}}))
	})
}

func TestReferenceListPartitionAttachEnum(t *testing.T) {
	referenceListScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
		run := partitionConstraintRun(t, p, b, prepared)
		for _, q := range []string{
			"CREATE TYPE lp_status AS ENUM ('ready','done')",
			"CREATE TABLE lp_root (id int, status lp_status) PARTITION BY RANGE(id)",
			"CREATE INDEX lp_root_id_idx ON lp_root(id)",
			"CREATE TABLE lp_mid (LIKE lp_root INCLUDING INDEXES) PARTITION BY LIST(status)",
			"CREATE TABLE lp_leaf (LIKE lp_mid INCLUDING INDEXES)",
			"CREATE TABLE lp_copies (original oid)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO lp_copies SELECT indexrelid FROM pg_index WHERE indrelid IN ('lp_mid'::regclass,'lp_leaf'::regclass)", 2))
		indexes := func(rows [][]any) {
			run(fixture.Select(`
				SELECT idx.relname, saved.original IS NOT NULL AS retained, parent.relname AS parent
				FROM pg_index i JOIN pg_class idx ON idx.oid=i.indexrelid
				LEFT JOIN lp_copies saved ON saved.original=i.indexrelid
				LEFT JOIN pg_inherits h ON h.inhrelid=i.indexrelid
				LEFT JOIN pg_class parent ON parent.oid=h.inhparent
				WHERE i.indrelid IN ('lp_mid'::regclass,'lp_leaf'::regclass)
				ORDER BY idx.relname`,
				[]string{"relname", "retained", "parent"}, []string{"NAME", "BOOL", "NAME"}, rows))
		}
		membership := func(rows [][]any) {
			run(fixture.Select(`
				SELECT c.relname, p.relname AS parent FROM pg_inherits h
				JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent
				WHERE c.relname IN ('lp_leaf','lp_mid') ORDER BY c.relname`,
				[]string{"relname", "parent"}, []string{"NAME", "NAME"}, rows))
		}
		data := func(table string, rows [][]any) {
			run(fixture.Select("SELECT id,status::text AS status FROM "+table+" ORDER BY id",
				[]string{"id", "status"}, []string{"INT4", "TEXT"}, rows))
		}
		const attach = "ALTER TABLE lp_mid ATTACH PARTITION lp_leaf FOR VALUES IN ('ready')"
		run(fixture.Exec("INSERT INTO lp_leaf VALUES (1,'done')", 1))
		run(fixture.ImplicitError(attach, fixture.Diagnostic{
			Code: "23514", Message: `partition constraint of relation "lp_leaf" is violated by some row`, Schema: "public", Table: "lp_leaf",
		}))
		data("lp_leaf", [][]any{{int64(1), "done"}})
		membership(nil)
		indexes([][]any{{"lp_leaf_id_idx", true, nil}, {"lp_mid_id_idx", true, nil}})

		run(fixture.Exec("UPDATE lp_leaf SET status='ready'", 1))
		run(fixture.Exec(attach, 0))
		run(fixture.Exec("ALTER TABLE lp_root ATTACH PARTITION lp_mid FOR VALUES FROM (0) TO (10)", 0))
		run(fixture.Exec("INSERT INTO lp_root VALUES (2,'ready')", 1))
		want := [][]any{{int64(1), "ready"}, {int64(2), "ready"}}
		data("lp_root", want)
		data("lp_leaf", want)
		membership([][]any{{"lp_leaf", "lp_mid"}, {"lp_mid", "lp_root"}})
		indexes([][]any{{"lp_leaf_id_idx", true, "lp_mid_id_idx"}, {"lp_mid_id_idx", true, "lp_root_id_idx"}})
	})
}
