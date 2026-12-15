package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTableLikePartitionIndexes(t *testing.T) {
	fixture.TableLikeScenario(t, func(_ *testing.T, _ *fixture.Pair, _ fixture.Backend, _ *sql.Conn, _ bool, run func(fixture.Step)) {
		run(fixture.Exec("CREATE TABLE parent (id int, s text) PARTITION BY RANGE (id)", 0))
		run(fixture.Exec("CREATE INDEX p_idx ON parent(id)", 0))
		run(fixture.Exec("CREATE TABLE child (LIKE parent INCLUDING INDEXES) PARTITION BY LIST (s)", 0))
		run(fixture.Select("SELECT count(*) FROM pg_index WHERE indrelid='child'::regclass",
			[]string{"count"}, []string{"INT8"}, [][]any{{int64(1)}}))
		run(fixture.Exec("CREATE TABLE ordinary (LIKE parent INCLUDING INDEXES)", 0))

		for _, table := range []string{"child", "ordinary"} {
			run(fixture.Select("SELECT * FROM "+table,
				[]string{"id", "s"}, []string{"INT4", "TEXT"}, nil))
		}
		run(fixture.Select(`
			SELECT partstrat, partattrs::text
			FROM pg_partitioned_table WHERE partrelid='child'::regclass`,
			[]string{"partstrat", "partattrs"}, []string{"CHAR", "TEXT"}, [][]any{{"l", "2"}}))

		indexes := func(rows [][]any) fixture.Step {
			return fixture.Select(`
				SELECT owner.relname AS table_name, idx.relname AS index_name, idx.relkind, i.indkey::text
				FROM pg_index i
				JOIN pg_class owner ON owner.oid=i.indrelid
				JOIN pg_class idx ON idx.oid=i.indexrelid
				WHERE i.indrelid IN ('parent'::regclass, 'child'::regclass, 'ordinary'::regclass)
				ORDER BY owner.relname, idx.relname`,
				[]string{"table_name", "index_name", "relkind", "indkey"}, []string{"NAME", "NAME", "CHAR", "TEXT"}, rows)
		}
		run(indexes([][]any{
			{"child", "child_id_idx", "I", "1"},
			{"ordinary", "ordinary_id_idx", "i", "1"},
			{"parent", "p_idx", "I", "1"},
		}))
		run(fixture.Exec("DROP INDEX p_idx", 0))
		run(indexes([][]any{
			{"child", "child_id_idx", "I", "1"},
			{"ordinary", "ordinary_id_idx", "i", "1"},
		}))

		run(fixture.Exec("CREATE SEQUENCE seq", 0))
		run(fixture.TableLikeError("CREATE TABLE clone (LIKE seq INCLUDING INDEXES)", fixture.Diagnostic{
			Code:     "42809",
			Message:  `relation "seq" is invalid in LIKE clause`,
			Detail:   "This operation is not supported for sequences.",
			Position: "26",
		}))
	})
}
