package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// The arbiter, the action and the kind of target vary; the row to update was
// always written by an earlier command of the same routine.
func TestReferenceInsertConflictRoutineTargets(t *testing.T) {
	table := fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, i int)", 0)
	add, row, rows, do := routineUpsertAdd, routineUpsertRow, routineUpsertRows, routineUpsertDo
	routineUpsertCases(t, []routineUpsertCase{
		{"do_nothing", []fixture.Step{table,
			fixture.Exec("CREATE TABLE l(a int, b int)", 0),
			do("c int;", "INSERT INTO b VALUES(1,1); INSERT INTO b VALUES(1,5),(1,6),(2,7),(2,8) ON CONFLICT DO NOTHING; "+
				"GET DIAGNOSTICS c=ROW_COUNT; INSERT INTO l VALUES(1,c); INSERT INTO b VALUES(2,5) ON CONFLICT(k) DO NOTHING; "+
				"GET DIAGNOSTICS c=ROW_COUNT; INSERT INTO l VALUES(2,c);"),
			rows("k,i", "b", row(1, 1), row(2, 7)),
			rows("a,b", "l", row(1, 1), row(2, 0))}},
		{"update_with_where", []fixture.Step{table,
			do("c int;", "FOR n IN 1..6 LOOP INSERT INTO b VALUES(1,n) ON CONFLICT(k) DO UPDATE SET i=EXCLUDED.i WHERE EXCLUDED.i%2=0; "+
				"GET DIAGNOSTICS c=ROW_COUNT; INSERT INTO b VALUES(10+n,c); END LOOP;"),
			rows("k,i", "b", row(1, 6), row(11, 1), row(12, 1), row(13, 0), row(14, 1), row(15, 0), row(16, 1))}},
		{"on_constraint", []fixture.Step{
			fixture.Exec("CREATE TABLE b(k int CONSTRAINT u UNIQUE, i int)", 0),
			do("", "FOR n IN 1..3 LOOP INSERT INTO b VALUES(1,n) ON CONFLICT ON CONSTRAINT u DO UPDATE SET i=b.i+EXCLUDED.i; END LOOP;"),
			rows("k,i", "b", row(1, 6))}},
		{"partial_and_expression_index", []fixture.Step{
			fixture.Exec("CREATE TABLE b(k text, i int, a bool)", 0),
			fixture.Exec("CREATE UNIQUE INDEX ON b(k) WHERE a", 0),
			fixture.Exec("CREATE UNIQUE INDEX ON b(lower(k),i)", 0),
			do("", "INSERT INTO b VALUES('x',50,false); FOR n IN 1..3 LOOP "+
				"INSERT INTO b VALUES('x',n,true) ON CONFLICT(k) WHERE a DO UPDATE SET i=b.i+EXCLUDED.i; "+
				"INSERT INTO b VALUES('Y',5,false) ON CONFLICT(lower(k),i) DO UPDATE SET k=b.k||'z'; END LOOP;"),
			fixture.Select("SELECT k,i,a FROM b ORDER BY k,i", []string{"k", "i", "a"}, []string{"TEXT", "INT4", "BOOL"}, [][]any{
				{"Y", int64(5), false}, {"Yz", int64(5), false}, {"x", int64(6), true}, {"x", int64(50), false}})}},
		// The row leaves the partial arbiter and a second one takes its key.
		{"row_leaves_partial_index", []fixture.Step{
			fixture.Exec("CREATE TABLE b(k int, i int)", 0),
			fixture.Exec("CREATE UNIQUE INDEX ON b(k) WHERE i<10", 0),
			do("", "FOR n IN 1..5 LOOP INSERT INTO b VALUES(1,n) ON CONFLICT(k) WHERE i<10 DO UPDATE SET i=b.i+EXCLUDED.i+n; END LOOP;"),
			rows("k,i", "b", row(1, 11), row(1, 14))}},
		{"second_unique_key", []fixture.Step{
			fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, u int UNIQUE, i int)", 0),
			do("", "INSERT INTO b VALUES(1,1,1),(2,2,2); INSERT INTO b VALUES(1,9,5) ON CONFLICT(k) DO UPDATE SET u=EXCLUDED.u; "+
				"INSERT INTO b VALUES(3,1,5) ON CONFLICT(k) DO UPDATE SET u=EXCLUDED.u; "+
				"BEGIN INSERT INTO b VALUES(1,0,0) ON CONFLICT(k) DO UPDATE SET u=2; EXCEPTION WHEN unique_violation THEN INSERT INTO b VALUES(4,4,4); END; "+
				"BEGIN INSERT INTO b VALUES(8,9,0) ON CONFLICT(k) DO UPDATE SET u=2; EXCEPTION WHEN unique_violation THEN INSERT INTO b VALUES(5,5,5); END;"),
			rows("k,u,i", "b", row(1, 9, 1), row(2, 2, 2), row(3, 1, 5), row(4, 4, 4), row(5, 5, 5)),
			fixture.Error("INSERT INTO b VALUES(6,9,6)", "23505"),
			fixture.Exec("INSERT INTO b VALUES(1,7,7) ON CONFLICT(k) DO UPDATE SET u=EXCLUDED.u", 1),
			fixture.Exec("INSERT INTO b VALUES(6,9,6)", 1)}},
		{"key_changes", []fixture.Step{table,
			do("", "INSERT INTO b VALUES(1,1); INSERT INTO b VALUES(1,9) ON CONFLICT(k) DO UPDATE SET k=2; "+
				"INSERT INTO b VALUES(1,9) ON CONFLICT(k) DO UPDATE SET k=5; INSERT INTO b VALUES(2,9) ON CONFLICT(k) DO UPDATE SET i=77;"),
			rows("k,i", "b", row(1, 9), row(2, 77))}},
		{"partitioned", []fixture.Step{
			fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, i int) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE b1 PARTITION OF b FOR VALUES FROM (0) TO (10)", 0),
			fixture.Exec("CREATE TABLE b2(i int, k int NOT NULL)", 0),
			fixture.Exec("ALTER TABLE b ATTACH PARTITION b2 FOR VALUES FROM (10) TO (20)", 0),
			do("", "INSERT INTO b VALUES(1,1),(11,1); FOR n IN 1..3 LOOP "+
				"INSERT INTO b VALUES(1,n),(11,n) ON CONFLICT(k) DO UPDATE SET i=b.i+EXCLUDED.i; END LOOP; "+
				"INSERT INTO b2 VALUES(5,11) ON CONFLICT(k) DO UPDATE SET i=b2.i*10;"),
			rows("k,i", "b1", row(1, 7)),
			rows("k,i", "b2", row(11, 70))}},
		{"view_with_check_option", []fixture.Step{table,
			fixture.Exec("CREATE VIEW v AS SELECT * FROM b WHERE i<100 WITH CHECK OPTION", 0),
			do("", "FOR n IN 1..3 LOOP INSERT INTO v VALUES(1,n) ON CONFLICT(k) DO UPDATE SET i=v.i+EXCLUDED.i; END LOOP;"),
			rows("k,i", "b", row(1, 6))}},
		{"temporary_table_truncated", []fixture.Step{
			do("", "CREATE TEMP TABLE b(k int PRIMARY KEY, i int); INSERT INTO b VALUES(1,1); "+add("1", "5")+"; TRUNCATE b; "+
				"INSERT INTO b VALUES(1,2); "+add("1", "5")+";"),
			rows("k,i", "b", row(1, 7)),
			fixture.Exec("DROP TABLE b", 0)}},
		{"table_altered_between", []fixture.Step{table,
			fixture.Exec("BEGIN", 0),
			fixture.Exec("INSERT INTO b VALUES(1,0)", 1),
			do("", "INSERT INTO b VALUES(2,2); ALTER TABLE b ADD COLUMN z int DEFAULT 3; "+
				"INSERT INTO b VALUES(1,5),(2,5) ON CONFLICT(k) DO UPDATE SET i=b.i+EXCLUDED.i; ALTER TABLE b ALTER i TYPE bigint; "+
				"INSERT INTO b VALUES(1,5),(2,5) ON CONFLICT(k) DO UPDATE SET i=b.i+EXCLUDED.i;"),
			fixture.Exec("COMMIT", 0),
			fixture.Select("SELECT k,i,z FROM b ORDER BY k", []string{"k", "i", "z"}, []string{"INT4", "INT8", "INT4"}, [][]any{row(1, 10, 3), row(2, 12, 3)})}},
		{"deferrable_second_key", []fixture.Step{
			fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, u int UNIQUE DEFERRABLE INITIALLY DEFERRED, i int)", 0),
			do("", "INSERT INTO b VALUES(1,1,1); FOR n IN 1..3 LOOP "+
				"INSERT INTO b VALUES(1,n,n) ON CONFLICT(k) DO UPDATE SET u=EXCLUDED.u,i=b.i+EXCLUDED.i; END LOOP;"),
			rows("k,u,i", "b", row(1, 3, 7))}},
		{"exclusion_constraint", []fixture.Step{
			fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, r int4range, i int, EXCLUDE USING gist (r WITH &&))", 0),
			do("", "INSERT INTO b VALUES(1,'[1,3)',1); FOR n IN 1..3 LOOP "+
				"INSERT INTO b VALUES(1,'[1,5)',n) ON CONFLICT(k) DO UPDATE SET r=int4range(n,n+4),i=b.i+EXCLUDED.i; END LOOP;"),
			rows("k,lower,upper,i", "(SELECT k,lower(r),upper(r),i FROM b) s", row(1, 3, 7, 7))}},
		{"foreign_key_cascade_and_after_trigger", []fixture.Step{table,
			fixture.Exec("CREATE TABLE c(k int REFERENCES b ON UPDATE CASCADE)", 0),
			fixture.Exec("CREATE TABLE l(n int, o int)", 0),
			fixture.Exec("CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN "+
				"INSERT INTO l VALUES(NEW.i,CASE WHEN TG_OP='UPDATE' THEN OLD.i END); RETURN NULL; END$$", 0),
			fixture.Exec("CREATE TRIGGER t AFTER INSERT OR UPDATE ON b FOR EACH ROW EXECUTE FUNCTION f()", 0),
			do("", "INSERT INTO b VALUES(1,1); INSERT INTO c VALUES(1); INSERT INTO b VALUES(1,2) ON CONFLICT(k) DO UPDATE SET k=2,i=EXCLUDED.i; "+
				"INSERT INTO b VALUES(2,3) ON CONFLICT(k) DO UPDATE SET k=3,i=EXCLUDED.i;"),
			rows("k", "c", row(3)),
			rows("k,i", "b", row(3, 3)),
			rows("n,o", "l", []any{int64(1), nil}, row(2, 1), row(3, 2))}},
	})
}
