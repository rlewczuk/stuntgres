package reference_test

import (
	"database/sql"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func statioSysNames(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor, predicate string, names ...string) {
	t.Helper()
	var want [][]any
	for _, name := range names {
		want = append(want, []any{name})
	}
	s := fixture.Select("SELECT indexrelname FROM pg_statio_sys_indexes WHERE "+predicate+" ORDER BY indexrelname", []string{"indexrelname"}, []string{"NAME"}, want)
	vacuumRun(t, p, b, c, s)
	vacuumRun(t, p, b, c, fixture.Prepared(s))
}

func statioSysShared(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, predicate string) [][]any {
	t.Helper()
	var result [][]any
	for _, first := range []string{"pg_statio_all_indexes", "pg_statio_sys_indexes"} {
		statioExec(t, p, b, c, "SET stats_fetch_consistency='snapshot'", "BEGIN")
		second := "pg_statio_sys_indexes"
		if first == second {
			second = "pg_statio_all_indexes"
		}
		a := statioRows(t, p, b, c, "SELECT * FROM "+first+" WHERE "+predicate+" ORDER BY indexrelname")
		z := statioRows(t, p, b, c, "SELECT * FROM "+second+" WHERE "+predicate+" ORDER BY indexrelname")
		if !reflect.DeepEqual(a, z) {
			t.Fatal("named ALL/SYS shared cut", first, a, z)
		}
		result = a
		statioExec(t, p, b, c, "ROLLBACK", "SET stats_fetch_consistency='none'")
	}
	return result
}

func TestReferenceStatioSysIndexesMembership(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "PG_TOAST", "xpg_toast", "PG_CATALOG", "information_schema_extra")
	copyProgressScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := vacuumConn(t, p, b)
		t.Cleanup(func() {
			copyProgressExec(t, p.Ctx, c, "ROLLBACK")
			copyProgressExec(t, p.Ctx, c, "DROP VIEW IF EXISTS information_schema.statio_sys_view")
			copyProgressExec(t, p.Ctx, c, "DROP MATERIALIZED VIEW IF EXISTS information_schema.statio_sys_mat")
			copyProgressExec(t, p.Ctx, c, "DROP SEQUENCE IF EXISTS information_schema.statio_sys_seq")
			copyProgressExec(t, p.Ctx, c, "DROP TABLE IF EXISTS information_schema.statio_sys_part CASCADE")
			copyProgressExec(t, p.Ctx, c, "DROP TABLE IF EXISTS information_schema.statio_sys_tbl CASCADE")
			copyProgressExec(t, p.Ctx, c, "DROP TABLE IF EXISTS information_schema.statio_sys_pub CASCADE")
		})
		// Bootstrap pg_catalog system indexes are present in SYS with valid pg_class/pg_index links.
		boot := fixture.Select(
			"SELECT s.schemaname,s.relname,s.indexrelname,s.relid=c.oid AS parent_link,s.indexrelid=i.oid AS index_link,s.relid=x.indrelid AS indexed_parent,s.indexrelid=x.indexrelid AS indexed_id FROM pg_statio_sys_indexes s JOIN pg_class c ON c.oid=s.relid JOIN pg_class i ON i.oid=s.indexrelid JOIN pg_index x ON x.indexrelid=s.indexrelid WHERE s.indexrelname='pg_class_oid_index'",
			[]string{"schemaname", "relname", "indexrelname", "parent_link", "index_link", "indexed_parent", "indexed_id"},
			[]string{"NAME", "NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL"},
			[][]any{{"pg_catalog", "pg_class", "pg_class_oid_index", true, true, true, true}},
		)
		vacuumRun(t, p, b, c, boot)
		vacuumRun(t, p, b, c, fixture.Prepared(boot))
		statioUserNames(t, p, b, c, "indexrelname='pg_class_oid_index'")

		// Create system-schema and user-schema objects across tables, matviews, partitions, views, sequences, temp, and boundary schemas.
		statioExec(t, p, b, c,
			"CREATE TABLE information_schema.statio_sys_tbl(k integer)",
			"CREATE INDEX statio_sys_tbl_i ON information_schema.statio_sys_tbl(k)",
			"CREATE MATERIALIZED VIEW information_schema.statio_sys_mat AS SELECT k FROM information_schema.statio_sys_tbl",
			"CREATE INDEX statio_sys_mat_i ON information_schema.statio_sys_mat(k)",
			"CREATE VIEW information_schema.statio_sys_view AS SELECT k FROM information_schema.statio_sys_tbl",
			"CREATE SEQUENCE information_schema.statio_sys_seq",
			"CREATE TABLE information_schema.statio_sys_part(k integer) PARTITION BY RANGE(k)",
			"CREATE TABLE information_schema.statio_sys_leaf PARTITION OF information_schema.statio_sys_part FOR VALUES FROM(0) TO(10)",
			"CREATE INDEX statio_sys_leaf_i ON information_schema.statio_sys_leaf(k)",
			"CREATE TABLE statio_sys_pub(k integer)",
			"CREATE INDEX statio_sys_pub_i ON statio_sys_pub USING hash(k)",
			"CREATE TEMP TABLE statio_sys_tmp(k integer)",
			"CREATE INDEX statio_sys_tmp_i ON statio_sys_tmp(k)",
			"CREATE TABLE statio_sys_up(k integer) PARTITION BY RANGE(k)",
			"CREATE TABLE statio_sys_uleaf PARTITION OF statio_sys_up FOR VALUES FROM(0) TO(10)",
			"CREATE INDEX statio_sys_uleaf_i ON statio_sys_uleaf(k)",
			`CREATE SCHEMA "PG_TOAST"`,
			`CREATE TABLE "PG_TOAST".statio_sys_bnd(k integer)`,
			`CREATE INDEX statio_sys_bnd_up ON "PG_TOAST".statio_sys_bnd(k)`,
			"CREATE SCHEMA xpg_toast",
			"CREATE TABLE xpg_toast.statio_sys_bnd(k integer)",
			"CREATE INDEX statio_sys_bnd_x ON xpg_toast.statio_sys_bnd(k)",
			`CREATE SCHEMA "PG_CATALOG"`,
			`CREATE TABLE "PG_CATALOG".statio_sys_bnd(k integer)`,
			`CREATE INDEX statio_sys_bnd_cat ON "PG_CATALOG".statio_sys_bnd(k)`,
			"CREATE SCHEMA information_schema_extra",
			"CREATE TABLE information_schema_extra.statio_sys_bnd(k integer)",
			"CREATE INDEX statio_sys_bnd_info ON information_schema_extra.statio_sys_bnd(k)",
		)
		vacuumRun(t, p, b, c, fixture.Exec("INSERT INTO statio_sys_pub VALUES(1)", 1))

		// System-schema table, matview, and partition leaf are in SYS & ALL, excluded from USER.
		statioSysNames(t, p, b, c, "relname IN ('statio_sys_tbl','statio_sys_mat','statio_sys_leaf')", "statio_sys_leaf_i", "statio_sys_mat_i", "statio_sys_tbl_i")
		statioNamesFor(t, p, b, c, "relname IN ('statio_sys_tbl','statio_sys_mat','statio_sys_leaf')", "statio_sys_leaf_i", "statio_sys_mat_i", "statio_sys_tbl_i")
		statioUserNames(t, p, b, c, "relname IN ('statio_sys_tbl','statio_sys_mat','statio_sys_leaf')")

		// Partitioned roots, views, sequences, user/temp/boundary schemas are excluded from SYS.
		statioSysNames(t, p, b, c, "relname IN ('statio_sys_part','statio_sys_view','statio_sys_seq','statio_sys_up','statio_sys_uleaf','statio_sys_pub','statio_sys_tmp','statio_sys_bnd')")
		statioNamesFor(t, p, b, c, "relname IN ('statio_sys_part','statio_sys_view','statio_sys_seq','statio_sys_up')")
		statioUserNames(t, p, b, c, "relname IN ('statio_sys_pub','statio_sys_tmp','statio_sys_uleaf','statio_sys_bnd')", "statio_sys_bnd_cat", "statio_sys_bnd_info", "statio_sys_bnd_up", "statio_sys_bnd_x", "statio_sys_pub_i", "statio_sys_tmp_i", "statio_sys_uleaf_i")

		// Under snapshot consistency, SYS U USER = ALL and SYS ∩ USER = ∅ with identical 7-column values.
		predicate := "relname IN ('statio_sys_tbl','statio_sys_mat','statio_sys_leaf','statio_sys_pub','statio_sys_tmp','statio_sys_uleaf','statio_sys_bnd')"
		statioExec(t, p, b, c, "SET stats_fetch_consistency='snapshot'", "BEGIN")
		all := statioRows(t, p, b, c, "SELECT * FROM pg_statio_all_indexes WHERE "+predicate+" ORDER BY indexrelname")
		sys := statioRows(t, p, b, c, "SELECT * FROM pg_statio_sys_indexes WHERE "+predicate+" ORDER BY indexrelname")
		user := statioRows(t, p, b, c, "SELECT * FROM pg_statio_user_indexes WHERE "+predicate+" ORDER BY indexrelname")
		if len(sys) != 3 || len(user) != 7 || len(all) != 10 {
			t.Fatal("partition counts", len(all), len(sys), len(user))
		}
		allByID := make(map[any][]any, len(all))
		for _, row := range all {
			allByID[row[1]] = row
		}
		seen := make(map[any]string, len(all))
		for _, row := range sys {
			if want, ok := allByID[row[1]]; !ok || !reflect.DeepEqual(row, want) {
				t.Fatal("SYS row mismatch with ALL", row, want)
			}
			seen[row[1]] = "sys"
		}
		for _, row := range user {
			if prev, dup := seen[row[1]]; dup {
				t.Fatal("SYS and USER overlap", prev, row)
			}
			if want, ok := allByID[row[1]]; !ok || !reflect.DeepEqual(row, want) {
				t.Fatal("USER row mismatch with ALL", row, want)
			}
			seen[row[1]] = "user"
		}
		if len(seen) != len(all) {
			t.Fatal("SYS U USER != ALL", len(seen), len(all))
		}
		statioExec(t, p, b, c, "ROLLBACK", "SET stats_fetch_consistency='none'")

		// ALTER TABLE ... SET SCHEMA between public and information_schema moves membership while preserving OIDs and counters.
		statioTouch(t, p, b, "statio_sys_pub")
		pubOID := statioIdentity(t, p, c, "statio_sys_pub")
		pubIdxOID := statioIdentity(t, p, c, "statio_sys_pub_i")
		statioExec(t, p, b, c, "SET stats_fetch_consistency='snapshot'", "BEGIN")
		pair := statioUserPair(t, p, c, "statio_sys_pub_i")
		statioExec(t, p, b, c, "ALTER TABLE statio_sys_pub SET SCHEMA information_schema")
		if statioIdentity(t, p, c, "information_schema.statio_sys_pub") != pubOID || statioIdentity(t, p, c, "information_schema.statio_sys_pub_i") != pubIdxOID {
			t.Fatal("SET SCHEMA to information_schema changed OIDs")
		}
		statioSysNames(t, p, b, c, "relname='statio_sys_pub'", "statio_sys_pub_i")
		statioUserNames(t, p, b, c, "relname='statio_sys_pub'")
		if got := statioSysPair(t, p, c, "statio_sys_pub_i"); got != pair {
			t.Fatal("SET SCHEMA to information_schema lost counters", got, pair)
		}
		statioExec(t, p, b, c, "ALTER TABLE information_schema.statio_sys_pub SET SCHEMA public")
		if statioIdentity(t, p, c, "statio_sys_pub") != pubOID || statioIdentity(t, p, c, "statio_sys_pub_i") != pubIdxOID {
			t.Fatal("SET SCHEMA back to public changed OIDs")
		}
		statioUserNames(t, p, b, c, "relname='statio_sys_pub'", "statio_sys_pub_i")
		statioSysNames(t, p, b, c, "relname='statio_sys_pub'")
		if got := statioUserPair(t, p, c, "statio_sys_pub_i"); got != pair {
			t.Fatal("SET SCHEMA back to public lost counters", got, pair)
		}
		statioExec(t, p, b, c, "COMMIT", "SET stats_fetch_consistency='none'")

		// DROP INDEX / DROP TABLE removes identities; rolled-back drop preserves them; held prepared reflects drop.
		held, err := c.PrepareContext(p.Ctx, "SELECT * FROM pg_statio_sys_indexes WHERE relname='statio_sys_tbl' ORDER BY indexrelname")
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		statioExec(t, p, b, c, "BEGIN", "DROP INDEX information_schema.statio_sys_tbl_i", "ROLLBACK")
		statioSysNames(t, p, b, c, "relname='statio_sys_tbl'", "statio_sys_tbl_i")
		rows, err := held.QueryContext(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := statioConsumeRows(t, rows, b.PG); len(got) != 1 || got[0][4] != "statio_sys_tbl_i" {
			t.Fatal("rolled-back drop affected held prepared", got)
		}
		statioExec(t, p, b, c, "DROP INDEX information_schema.statio_sys_tbl_i")
		statioSysNames(t, p, b, c, "relname='statio_sys_tbl'")
		statioNamesFor(t, p, b, c, "relname='statio_sys_tbl'")
		rows, err = held.QueryContext(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := statioConsumeRows(t, rows, b.PG); len(got) != 0 {
			t.Fatal("held prepared did not reflect DROP INDEX", got)
		}
		statioExec(t, p, b, c, "DROP TABLE information_schema.statio_sys_leaf", "DROP MATERIALIZED VIEW information_schema.statio_sys_mat")
		statioSysNames(t, p, b, c, "relname IN ('statio_sys_leaf','statio_sys_mat')")
		statioNamesFor(t, p, b, c, "relname IN ('statio_sys_leaf','statio_sys_mat')")
	})
}
