package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// verify_heapam checks the relation as the running statement has left it,
// before the statement or its transaction completes.
func TestReferenceAmcheckHeapPending(t *testing.T) {
	checked := func(relation string) string {
		return "SELECT count(*) INTO n FROM verify_heapam('" + relation + "'); IF n<>0 THEN RAISE EXCEPTION 'findings in " + relation + "'; END IF; "
	}
	caught := func(body string) string {
		return "BEGIN " + body + "RAISE division_by_zero; EXCEPTION WHEN division_by_zero THEN NULL; END; "
	}
	const create = "CREATE TABLE heap_new(i INT); INSERT INTO heap_new VALUES(1),(2); "
	const alter = "ALTER TABLE heap_t ADD COLUMN j INT DEFAULT 7; "
	routes := []struct {
		name string
		run  func(body string) []string
	}{
		{"do", func(body string) []string {
			return []string{"DO $$DECLARE n BIGINT; BEGIN " + body + "END$$"}
		}},
		{"function", func(body string) []string {
			return []string{
				"CREATE OR REPLACE FUNCTION heap_f() RETURNS void LANGUAGE plpgsql AS $$DECLARE n BIGINT; BEGIN " + body + "END$$",
				"SELECT heap_f()",
			}
		}},
		{"transaction", func(body string) []string {
			return []string{"BEGIN", "CREATE TABLE heap_before(i INT)", "DO $$DECLARE n BIGINT; BEGIN " + body + checked("heap_before") + "END$$", "COMMIT", "DROP TABLE heap_before"}
		}},
	}
	heapScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		heapInstall(t, p, b, c)
		for _, route := range routes {
			for _, tc := range []struct {
				name, body string
				columns    int64 // of heap_t afterwards
				created    bool  // heap_new exists afterwards
			}{
				{"created", create + checked("heap_new"), 2, true},
				{"altered", alter + checked("heap_t"), 3, false},
				{"written_then_altered", "INSERT INTO heap_t VALUES(5,'five'); " + alter + "UPDATE heap_t SET j=8; " + checked("heap_t"), 3, false},
				{"altered_twice", alter + checked("heap_t") + "ALTER TABLE heap_t ALTER COLUMN j TYPE BIGINT; " + checked("heap_t"), 3, false},
				{"sequence", "CREATE SEQUENCE heap_new; PERFORM nextval('heap_new'); " + checked("heap_new"), 2, true},
				{"in_rolled_back_block", caught(create+alter+checked("heap_new")+checked("heap_t")) + checked("heap_t"), 2, false},
				{"around_rolled_back_block", create + caught(alter+"DROP TABLE heap_new; "+checked("heap_t")) + checked("heap_new") + checked("heap_t"), 2, true},
			} {
				t.Run(route.name+"/"+tc.name, func(t *testing.T) {
					exec := func(q string) {
						t.Helper()
						if _, err := c.ExecContext(p.Ctx, q); err != nil {
							t.Fatalf("%s: %v", q, err)
						}
					}
					defer func() {
						exec("ROLLBACK")
						exec("DROP TABLE IF EXISTS heap_t, heap_before")
						exec("DO $$BEGIN DROP TABLE IF EXISTS heap_new; EXCEPTION WHEN wrong_object_type THEN DROP SEQUENCE heap_new; END$$")
						exec("CREATE TABLE heap_t(a INT,b TEXT)")
					}()
					exec("INSERT INTO heap_t VALUES(1,'one')")
					for _, q := range route.run(tc.body) {
						exec(q)
					}
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
						"SELECT (SELECT count(*) FROM pg_attribute WHERE attrelid='heap_t'::regclass AND attnum>0) AS columns, to_regclass('heap_new') IS NOT NULL AS created",
						[]string{"columns", "created"}, []string{"INT8", "BOOL"}, [][]any{{tc.columns, tc.created}}))
					heapBoth(t, p, b, c, heapEmpty("SELECT * FROM verify_heapam('heap_t')"))
				})
			}
		}
	})
}
