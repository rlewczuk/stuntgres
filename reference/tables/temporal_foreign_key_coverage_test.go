package reference_test

import (
	"database/sql"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTemporalForeignKeyCoverage(t *testing.T) {
	t.Run("range_union_gaps_and_endpoints", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT c_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)'),(1,'[3,5)'),(2,'[1,5)')", 3))

			// Adjacent union covers [2,4) and [1,5) across direct and prepared paths.
			for _, prepared := range []bool{false, true} {
				s := fixture.Exec("INSERT INTO c VALUES($1,$2)", 1, 1, "[2,4)")
				s.Prepared = prepared
				run(s)
			}
			run(fixture.Exec("INSERT INTO c VALUES(1,'[1,5)')", 1))

			// Three-way adjacent union [1,3) + [3,5) + [5,8) covers [2,7).
			run(fixture.Exec("INSERT INTO p VALUES(1,'[5,8)')", 1))
			run(fixture.Exec("INSERT INTO c VALUES(1,'[2,7)')", 1))

			// Uncovered endpoints fail 23503 atomically on direct and prepared paths.
			for _, tc := range []struct {
				val, detail string
			}{
				{"[0,4)", `Key (id, valid_at)=(1, [0,4)) is not present in table "p".`},
				{"[2,9)", `Key (id, valid_at)=(1, [2,9)) is not present in table "p".`},
			} {
				for _, prepared := range []bool{false, true} {
					s := fixture.ForeignKeyFail("INSERT INTO c VALUES($1,$2)",
						fixture.ForeignKeyChild("c", "c_fk", tc.detail), prepared)
					s.Args = []any{1, tc.val}
					run(s)
				}
			}

			// Multi-row INSERT with one valid row and one uncovered row fails atomically.
			run(fixture.ForeignKeyFail("INSERT INTO c VALUES(1,'[2,4)'),(1,'[0,4)')",
				fixture.ForeignKeyChild("c", "c_fk", `Key (id, valid_at)=(1, [0,4)) is not present in table "p".`), false))

			// Gap in parent coverage: [10,12) and [13,15) leave [12,13) uncovered.
			run(fixture.Exec("INSERT INTO p VALUES(3,'[10,12)'),(3,'[13,15)')", 2))
			for _, bad := range []string{"[11,14)", "[10,15)"} {
				run(fixture.ForeignKeyFail("INSERT INTO c VALUES(3,'"+bad+"')",
					fixture.ForeignKeyChild("c", "c_fk", `Key (id, valid_at)=(3, `+bad+`) is not present in table "p".`), false))
			}

			// Cannot borrow coverage from a different non-period key (id=2 has [1,5), id=4 has only [1,3)).
			run(fixture.Exec("INSERT INTO p VALUES(4,'[1,3)')", 1))
			run(fixture.ForeignKeyFail("INSERT INTO c VALUES(4,'[2,4)')",
				fixture.ForeignKeyChild("c", "c_fk", `Key (id, valid_at)=(4, [2,4)) is not present in table "p".`), false))

			// Result metadata & values on direct and prepared SELECT.
			for _, prepared := range []bool{false, true} {
				s := fixture.Select("SELECT id, valid_at FROM c ORDER BY id, lower(valid_at), upper(valid_at)",
					[]string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
					[][]any{
						{int64(1), "[1,5)"},
						{int64(1), "[2,4)"},
						{int64(1), "[2,4)"},
						{int64(1), "[2,7)"},
					})
				s.Prepared = prepared
				s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
					cols, err := rows.ColumnTypes()
					if err != nil {
						t.Fatal(err)
					}
					for i, col := range cols {
						nullable, ok := col.Nullable()
						if b.PG {
							if ok {
								t.Fatal("pq nullability unexpectedly known")
							}
						} else if !ok || !nullable {
							t.Fatal("child columns must remain nullable", i, nullable, ok)
						}
					}
					wantID := reflect.TypeOf(int64(0))
					if b.PG {
						wantID = reflect.TypeOf(int32(0))
					}
					if cols[0].ScanType() != wantID {
						t.Fatal(cols[0].ScanType(), wantID)
					}
				}
				run(s)
			}
		})
	})

	t.Run("multirange_and_empty_periods", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE pm(id INT, valid_at int4multirange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE cm(id INT, valid_at int4multirange, CONSTRAINT cm_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES pm(id, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO pm VALUES(1,'{[1,3),[5,7)}'),(1,'{[3,5)}')", 2))
			run(fixture.Prepared(fixture.Exec("INSERT INTO cm VALUES($1,$2)", 1, 1, "{[2,6)}")))
			run(fixture.ForeignKeyFail("INSERT INTO cm VALUES(1,'{[2,8)}')",
				fixture.ForeignKeyChild("cm", "cm_fk", `Key (id, valid_at)=(1, {[2,8)}) is not present in table "pm".`), false))
			run(fixture.ForeignKeyFail("INSERT INTO cm VALUES(1,'{}')",
				fixture.ForeignKeyChild("cm", "cm_fk", `Key (id, valid_at)=(1, {}) is not present in table "pm".`), false))
			run(fixture.Select("SELECT id, valid_at::text AS valid_at, pg_typeof(valid_at)::text AS typ FROM cm",
				[]string{"id", "valid_at", "typ"}, []string{"INT4", "TEXT", "TEXT"},
				[][]any{{int64(1), "{[2,6)}", "int4multirange"}}))

			// Empty range INSERT fails 23503; UPDATE child SET valid_at = 'empty' verified against PG 18.6 oracle.
			run(fixture.Exec("CREATE TABLE pr(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE cr(id INT, valid_at int4range, CONSTRAINT cr_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES pr(id, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO pr VALUES(1,'[1,5)')", 1))
			for _, prepared := range []bool{false, true} {
				run(fixture.ForeignKeyFail("INSERT INTO cr VALUES(1,'empty')",
					fixture.ForeignKeyChild("cr", "cr_fk", `Key (id, valid_at)=(1, empty) is not present in table "pr".`), prepared))
			}
			run(fixture.Exec("INSERT INTO cr VALUES(1,'[2,4)')", 1))
			run(fixture.Exec("UPDATE cr SET valid_at = 'empty' WHERE id = 1", 1))
			run(fixture.Select("SELECT id, valid_at FROM cr", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "empty"}}))
		})
	})

	t.Run("null_and_match_semantics", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c_simple(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at) MATCH SIMPLE)", 0))
			run(fixture.Exec("CREATE TABLE c_full(id INT, valid_at int4range, CONSTRAINT full_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at) MATCH FULL)", 0))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,5)')", 1))

			// MATCH SIMPLE: any NULL skips check.
			run(fixture.Exec("INSERT INTO c_simple VALUES(NULL,'[1,3)'),(1,NULL),(NULL,NULL)", 3))
			s := fixture.Select("SELECT id, valid_at FROM c_simple", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{nil, "[1,3)"}, {int64(1), nil}, {nil, nil}})
			s.Bag = true
			run(s)

			// MATCH FULL: all-NULL succeeds; mixed NULL/non-NULL fails 23503.
			run(fixture.Exec("INSERT INTO c_full VALUES(NULL,NULL),(1,'[2,4)')", 2))
			for _, q := range []string{
				"INSERT INTO c_full VALUES(1,NULL)",
				"INSERT INTO c_full VALUES(NULL,'[1,3)')",
				"INSERT INTO c_full VALUES(1,'[2,4)'),(1,NULL)",
			} {
				for _, prepared := range []bool{false, true} {
					run(fixture.ForeignKeyFail(q,
						fixture.ForeignKeyChild("c_full", "full_fk", "MATCH FULL does not allow mixing of null and nonnull key values."), prepared))
				}
			}
			s = fixture.Select("SELECT id, valid_at FROM c_full", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{nil, nil}, {int64(1), "[2,4)"}})
			s.Bag = true
			run(s)
		})
	})

	t.Run("parent_delete_and_update_no_action", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, note TEXT, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT c_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)','a'),(1,'[3,5)','b'),(1,'[5,7)','c')", 3))
			run(fixture.Exec("INSERT INTO c VALUES(1,'[2,4)')", 1))

			// Deleting needed referent [1,3) fails 23503 atomically (including multi-row DELETE).
			for _, prepared := range []bool{false, true} {
				run(fixture.ForeignKeyFail("DELETE FROM p WHERE id=1 AND valid_at='[1,3)'",
					fixture.ForeignKeyParent("p", "c", "c_fk", `Key (id, valid_at)=(1, [1,3)) is still referenced from table "c".`), prepared))
			}
			run(fixture.ForeignKeyFail("DELETE FROM p WHERE id=1 AND valid_at IN ('[5,7)','[1,3)')",
				fixture.ForeignKeyParent("p", "c", "c_fk", `Key (id, valid_at)=(1, [1,3)) is still referenced from table "c".`), false))

			// Deleting unreferenced adjacent [5,7) succeeds.
			run(fixture.Exec("DELETE FROM p WHERE id=1 AND valid_at='[5,7)'", 1))

			// Updating non-key payload succeeds.
			run(fixture.Exec("UPDATE p SET note='updated' WHERE id=1 AND valid_at='[1,3)'", 1))

			// Multi-row parent UPDATE sliding shared boundary ([1,3),[3,5) -> [1,2),[2,5)) succeeds.
			run(fixture.Exec("UPDATE p SET valid_at = CASE WHEN valid_at='[1,3)' THEN '[1,2)'::int4range ELSE '[2,5)'::int4range END WHERE id=1", 2))

			// Shrinking [2,5) -> [2,4) still covers [2,4); shrinking [2,4) -> [3,4) fails 23503.
			run(fixture.Exec("UPDATE p SET valid_at='[2,4)' WHERE id=1 AND valid_at='[2,5)'", 1))
			for _, prepared := range []bool{false, true} {
				run(fixture.ForeignKeyFail("UPDATE p SET valid_at='[3,4)' WHERE id=1 AND valid_at='[2,4)'",
					fixture.ForeignKeyParent("p", "c", "c_fk", `Key (id, valid_at)=(1, [2,4)) is still referenced from table "c".`), prepared))
			}

			run(fixture.Select("SELECT id, valid_at, note FROM p ORDER BY lower(valid_at), upper(valid_at)",
				[]string{"id", "valid_at", "note"}, []string{"INT4", "INT4RANGE", "TEXT"},
				[][]any{{int64(1), "[1,2)", "updated"}, {int64(1), "[2,4)", "b"}}))
		})
	})
}
