package reference_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

func TestReferenceInsertConflictPartitionReducedSQL(t *testing.T) {
	cfg := pgserver.Config{Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			config, err := pgconn.ParseConfig(b.DSN)
			if err != nil {
				t.Fatal(err)
			}
			if b.DialFunc != nil {
				config.DialFunc = b.DialFunc
			}
			conn, err := pgconn.ConnectConfig(f.Ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := conn.Close(ctx); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			read := func(q string) *pgconn.Result {
				t.Helper()
				results, err := conn.Exec(f.Ctx, q).ReadAll()
				if err != nil || len(results) != 1 || results[0].Err != nil {
					t.Fatalf("%q: want one successful result, got %+v, %v", q, results, err)
				}
				return results[0]
			}
			read("CREATE TABLE p (id bigint, inserted_at timestamptz, PRIMARY KEY (inserted_at, id)) PARTITION BY RANGE (inserted_at)")
			read("CREATE TABLE p_1 PARTITION OF p FOR VALUES FROM ('2026-01-01') TO ('2026-02-01')")
			for _, c := range []struct {
				query string
				tag   string
			}{
				{"INSERT INTO p VALUES (1, '2026-01-02') ON CONFLICT DO NOTHING", "INSERT 0 1"},
				{"INSERT INTO p VALUES (1, '2026-01-02') ON CONFLICT (inserted_at, id) DO UPDATE SET id = EXCLUDED.id", "INSERT 0 1"},
				{"INSERT INTO p VALUES (1, '2026-01-02') ON CONFLICT (inserted_at, id) DO NOTHING", "INSERT 0 0"},
				{"INSERT INTO p VALUES (1, '2026-01-02') ON CONFLICT (inserted_at, id) DO UPDATE SET id = p.id + 10", "INSERT 0 1"},
			} {
				result := read(c.query)
				if tag := result.CommandTag.String(); tag != c.tag || len(result.FieldDescriptions) != 0 || len(result.Rows) != 0 {
					t.Fatalf("%q: want %s and no columns or rows, got tag %q, columns %+v, rows %q", c.query, c.tag, tag, result.FieldDescriptions, result.Rows)
				}
			}
			if rows := read("SELECT id, inserted_at = '2026-01-02'::timestamptz FROM p").Rows; !reflect.DeepEqual(rows, [][][]byte{{[]byte("11"), []byte("t")}}) {
				t.Fatalf("rows got %q", rows)
			}
		})
	}
}

func TestReferenceInsertConflictPartitionDoNothing(t *testing.T) {
	t.Run("range", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT, v INT, CONSTRAINT p_pk PRIMARY KEY(k)) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE TABLE p_b PARTITION OF p FOR VALUES FROM(10) TO(20)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(1,99),(2,20),(11,30) ON CONFLICT DO NOTHING", 2),
			fixture.Exec("INSERT INTO p VALUES(1,0),(2,0) ON CONFLICT(k) DO NOTHING", 0),
			fixture.Exec("INSERT INTO p VALUES(1,5) ON CONFLICT ON CONSTRAINT p_pk DO NOTHING", 0),
			fixture.Exec("INSERT INTO p VALUES(3,5) ON CONFLICT ON CONSTRAINT p_pk DO NOTHING", 1),
			fixture.Exec("INSERT INTO p_a VALUES(1,7) ON CONFLICT(k) DO NOTHING", 0),
			fixture.Exec("INSERT INTO p_a VALUES(4,7) ON CONFLICT(k) DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(5,1),(5,2) ON CONFLICT DO NOTHING", 1),
			func() fixture.Step {
				s := fixture.Select("INSERT INTO p VALUES(6,1),(6,2),(12,3),(12,4) ON CONFLICT(k) DO NOTHING RETURNING k,v", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
					{int64(6), int64(1)}, {int64(12), int64(3)},
				})
				s.Bag = true
				return s
			}(),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(2), int64(20)}, {int64(3), int64(5)}, {int64(4), int64(7)}, {int64(5), int64(1)},
				{int64(6), int64(1)}, {int64(11), int64(30)}, {int64(12), int64(3)},
			}),
			fixture.Select("SELECT count(*) AS n FROM p", []string{"n"}, []string{"INT8"}, [][]any{{int64(8)}}))
	})
	t.Run("list", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY LIST(k)", 0),
			fixture.Exec("CREATE TABLE p_one PARTITION OF p FOR VALUES IN(1)", 0),
			fixture.Exec("CREATE TABLE p_two PARTITION OF p FOR VALUES IN(2,3)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(1,99),(2,20),(3,30) ON CONFLICT DO NOTHING", 2),
			fixture.Exec("INSERT INTO p VALUES(2,0) ON CONFLICT(k) DO NOTHING", 0),
			fixture.Exec("INSERT INTO p_one VALUES(1,5) ON CONFLICT DO NOTHING", 0),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(2), int64(20)}, {int64(3), int64(30)},
			}))
	})
	t.Run("hash", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY HASH(k)", 0),
			fixture.Exec("CREATE TABLE p_even PARTITION OF p FOR VALUES WITH(MODULUS 2, REMAINDER 0)", 0),
			fixture.Exec("CREATE TABLE p_odd PARTITION OF p FOR VALUES WITH(MODULUS 2, REMAINDER 1)", 0),
			fixture.Exec("INSERT INTO p VALUES(2,20) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(2,99),(4,40) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(1,10) ON CONFLICT(k) DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(1,0) ON CONFLICT(k) DO NOTHING", 0),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(2), int64(20)}, {int64(4), int64(40)},
			}))
	})
	t.Run("nested_descendant", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_mid PARTITION OF p FOR VALUES FROM(0) TO(10) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_low PARTITION OF p_mid FOR VALUES FROM(0) TO(5)", 0),
			fixture.Exec("CREATE TABLE p_high PARTITION OF p_mid FOR VALUES FROM(5) TO(10)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(1,99) ON CONFLICT(k) DO NOTHING", 0),
			fixture.Exec("INSERT INTO p VALUES(6,60) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p_low VALUES(1,7) ON CONFLICT(k) DO NOTHING", 0),
			fixture.Exec("INSERT INTO p_low VALUES(2,7) ON CONFLICT(k) DO NOTHING", 1),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(2), int64(7)}, {int64(6), int64(60)},
			}))
	})
	t.Run("targetless_leaf_local_indexes", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE TABLE p_b PARTITION OF p FOR VALUES FROM(10) TO(20)", 0),
			fixture.Exec("CREATE UNIQUE INDEX p_a_v ON p_a(v)", 0),
			fixture.Exec("CREATE UNIQUE INDEX p_b_v ON p_b(v)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(2,10) ON CONFLICT DO NOTHING", 0),
			fixture.Exec("INSERT INTO p VALUES(11,10) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p VALUES(12,10) ON CONFLICT DO NOTHING", 0),
			fixture.Exec("INSERT INTO p VALUES(3,20),(4,20),(13,20) ON CONFLICT DO NOTHING", 2),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(3), int64(20)}, {int64(11), int64(10)}, {int64(13), int64(20)},
			}))
	})
	t.Run("returning", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE TABLE p_b PARTITION OF p FOR VALUES FROM(10) TO(20)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10)", 1),
			func() fixture.Step {
				s := fixture.Select("INSERT INTO p VALUES(1,99),(2,20),(11,110) ON CONFLICT DO NOTHING RETURNING k,v", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
					{int64(2), int64(20)}, {int64(11), int64(110)},
				})
				s.Bag = true
				return s
			}(),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(2), int64(20)}, {int64(11), int64(110)},
			}))
	})
	t.Run("defaults_and_before_trigger_consumption", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE SEQUENCE seq_default", 0),
			fixture.Exec("CREATE SEQUENCE seq_trigger", 0),
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT DEFAULT nextval('seq_default')) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE FUNCTION p_before() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM nextval('seq_trigger'); RETURN NEW; END$$", 0),
			fixture.Exec("CREATE TRIGGER p_before BEFORE INSERT ON p_a FOR EACH ROW EXECUTE FUNCTION p_before()", 0),
			fixture.Exec("INSERT INTO p(k) VALUES(1) ON CONFLICT DO NOTHING", 1),
			fixture.Exec("INSERT INTO p(k) VALUES(1) ON CONFLICT DO NOTHING", 0),
			fixture.Exec("INSERT INTO p(k) VALUES(2) ON CONFLICT DO NOTHING", 1),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(1)}, {int64(2), int64(3)},
			}),
			fixture.Select("SELECT nextval('seq_default') AS n", []string{"n"}, []string{"INT8"}, [][]any{{int64(4)}}),
			fixture.Select("SELECT nextval('seq_trigger') AS n", []string{"n"}, []string{"INT8"}, [][]any{{int64(4)}}))
	})
}

func TestReferenceInsertConflictPartitionDoUpdate(t *testing.T) {
	t.Run("range", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT, note TEXT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE TABLE p_b PARTITION OF p FOR VALUES FROM(10) TO(20)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10,'old'),(2,20,'keep')", 2),
			fixture.Exec("INSERT INTO p AS dst VALUES(1,100,'new'),(3,30,'fresh') ON CONFLICT(k) DO UPDATE SET v=dst.v+excluded.v, note=excluded.note", 2),
			fixture.Exec("INSERT INTO p VALUES(1,0,'no'),(4,40,'yes') ON CONFLICT(k) DO UPDATE SET v=excluded.v WHERE FALSE", 1),
			fixture.Select("SELECT k,v,note FROM p ORDER BY k", []string{"k", "v", "note"}, []string{"INT4", "INT4", "TEXT"}, [][]any{
				{int64(1), int64(110), "new"}, {int64(2), int64(20), "keep"}, {int64(3), int64(30), "fresh"}, {int64(4), int64(40), "yes"},
			}))
	})
	t.Run("list", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY LIST(k)", 0),
			fixture.Exec("CREATE TABLE p_one PARTITION OF p FOR VALUES IN(1)", 0),
			fixture.Exec("CREATE TABLE p_two PARTITION OF p FOR VALUES IN(2,3)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10),(2,20)", 2),
			fixture.Exec("INSERT INTO p VALUES(1,5),(2,7),(3,30) ON CONFLICT(k) DO UPDATE SET v=p.v+excluded.v", 3),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(15)}, {int64(2), int64(27)}, {int64(3), int64(30)},
			}))
	})
	t.Run("list_where_returning", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY LIST(k)", 0),
			fixture.Exec("CREATE TABLE p_low PARTITION OF p FOR VALUES IN(1,2)", 0),
			fixture.Exec("CREATE TABLE p_high PARTITION OF p FOR VALUES IN(3,4)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10),(3,30)", 2),
			func() fixture.Step {
				s := fixture.Select("INSERT INTO p VALUES(1,5),(3,7),(4,40) ON CONFLICT(k) DO UPDATE SET v=p.v+excluded.v WHERE p.k<>3 RETURNING k,v", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
					{int64(1), int64(15)}, {int64(4), int64(40)},
				})
				s.Bag = true
				return s
			}(),
			fixture.Exec("INSERT INTO p VALUES(1,1),(3,3),(2,20) ON CONFLICT(k) DO UPDATE SET v=excluded.v WHERE p.v>20", 2),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(15)}, {int64(2), int64(20)}, {int64(3), int64(3)}, {int64(4), int64(40)},
			}))
	})
	t.Run("hash", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY HASH(k)", 0),
			fixture.Exec("CREATE TABLE p_even PARTITION OF p FOR VALUES WITH(MODULUS 2, REMAINDER 0)", 0),
			fixture.Exec("CREATE TABLE p_odd PARTITION OF p FOR VALUES WITH(MODULUS 2, REMAINDER 1)", 0),
			fixture.Exec("INSERT INTO p VALUES(2,20),(1,10)", 2),
			fixture.Exec("INSERT INTO p VALUES(2,5),(3,30) ON CONFLICT(k) DO UPDATE SET v=excluded.v", 2),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(2), int64(5)}, {int64(3), int64(30)},
			}))
	})
	t.Run("direct_leaf", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("INSERT INTO p_a VALUES(1,10)", 1),
			fixture.Exec("INSERT INTO p_a VALUES(1,5),(2,20) ON CONFLICT(k) DO UPDATE SET v=p_a.v+excluded.v", 2),
			func() fixture.Step {
				s := fixture.Select("INSERT INTO p_a VALUES(1,1),(2,2),(3,30) ON CONFLICT(k) DO UPDATE SET v=p_a.v+excluded.v WHERE p_a.k=1 RETURNING k,v", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
					{int64(1), int64(16)}, {int64(3), int64(30)},
				})
				s.Bag = true
				return s
			}(),
			fixture.Select("SELECT k,v FROM p_a ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(16)}, {int64(2), int64(20)}, {int64(3), int64(30)},
			}))
	})
	t.Run("descendant", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_mid PARTITION OF p FOR VALUES FROM(0) TO(10) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_low PARTITION OF p_mid FOR VALUES FROM(0) TO(5)", 0),
			fixture.Exec("CREATE TABLE p_high PARTITION OF p_mid FOR VALUES FROM(5) TO(10)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10),(6,60)", 2),
			fixture.Exec("INSERT INTO p VALUES(1,5),(6,6),(2,20) ON CONFLICT(k) DO UPDATE SET v=p.v+excluded.v", 3),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(15)}, {int64(2), int64(20)}, {int64(6), int64(66)},
			}))
	})
	t.Run("reordered_attached_leaf", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT, payload TEXT, note TEXT, UNIQUE(k)) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_leaf(payload TEXT, note TEXT, k INT)", 0),
			fixture.Exec("ALTER TABLE p ATTACH PARTITION p_leaf FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,'one','old')", 1),
			fixture.Exec("INSERT INTO p VALUES(1,'uno','new'),(2,'two','fresh') ON CONFLICT(k) DO UPDATE SET payload=excluded.payload, note=excluded.note", 2),
			fixture.Select("SELECT payload,note,k FROM p_leaf ORDER BY k", []string{"payload", "note", "k"}, []string{"TEXT", "TEXT", "INT4"}, [][]any{
				{"uno", "new", int64(1)}, {"two", "fresh", int64(2)},
			}),
			fixture.Select("SELECT k,payload,note FROM p ORDER BY k", []string{"k", "payload", "note"}, []string{"INT4", "TEXT", "TEXT"}, [][]any{
				{int64(1), "uno", "new"}, {int64(2), "two", "fresh"},
			}))
	})
	t.Run("select_source", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE TABLE p_b PARTITION OF p FOR VALUES FROM(10) TO(20)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10)", 1),
			fixture.Exec("CREATE TABLE src(k INT, v INT)", 0),
			fixture.Exec("INSERT INTO src VALUES(1,5),(2,7),(11,11)", 3),
			fixture.Exec("INSERT INTO p SELECT k,v FROM src ON CONFLICT(k) DO UPDATE SET v=p.v+excluded.v", 3),
			fixture.Exec("INSERT INTO p SELECT k,v FROM src ON CONFLICT(k) DO UPDATE SET v=p.v+excluded.v", 3),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(20)}, {int64(2), int64(14)}, {int64(11), int64(22)},
			}))
	})
	t.Run("returning_old_new", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE TABLE p_b PARTITION OF p FOR VALUES FROM(10) TO(20)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10)", 1),
			func() fixture.Step {
				s := fixture.Select("INSERT INTO p VALUES(1,20),(2,30) ON CONFLICT(k) DO UPDATE SET v=p.v+excluded.v RETURNING k,old.v,new.v", []string{"k", "v", "v"}, []string{"INT4", "INT4", "INT4"}, [][]any{
					{int64(1), int64(10), int64(30)}, {int64(2), nil, int64(30)},
				})
				s.Bag = true
				return s
			}(),
			func() fixture.Step {
				s := fixture.Select("INSERT INTO p VALUES(5,50),(1,60) ON CONFLICT(k) DO UPDATE SET v=excluded.v RETURNING k, tableoid='p_a'::regclass", []string{"k", "?column?"}, []string{"INT4", "BOOL"}, [][]any{
					{int64(5), true}, {int64(1), true},
				})
				s.Bag = true
				return s
			}(),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(60)}, {int64(2), int64(30)}, {int64(5), int64(50)},
			}))
	})
	t.Run("cardinality", func(t *testing.T) {
		d := fixture.ControlsReferenceDiagnostic("21000", "ON CONFLICT DO UPDATE command cannot affect row a second time")
		d.Hint = "Ensure that no rows proposed for insertion within the same command have duplicate constrained values."
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10)", 1),
			fixture.ErrorDiagnostic("INSERT INTO p VALUES(1,20),(1,30) ON CONFLICT(k) DO UPDATE SET v=excluded.v", d),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)},
			}))
	})
	t.Run("movement_diagnostics", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_a PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE TABLE p_b PARTITION OF p FOR VALUES FROM(10) TO(20)", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10)", 1),
			fixture.ErrorDiagnostic("INSERT INTO p VALUES(1,20) ON CONFLICT(k) DO UPDATE SET k=15, v=excluded.v", fixture.Diagnostic{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000",
				Message: "invalid ON UPDATE specification",
				Detail:  "The result tuple would appear in a different partition than the original tuple.",
			}),
			fixture.ErrorDiagnostic("INSERT INTO p_a VALUES(1,20) ON CONFLICT(k) DO UPDATE SET k=15, v=excluded.v", fixture.Diagnostic{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000",
				Message: "invalid ON UPDATE specification",
				Detail:  "The result tuple would appear in a different partition than the original tuple.",
			}))
	})
	t.Run("triggers_and_transitions", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE p(k INT PRIMARY KEY, v INT) PARTITION BY RANGE(k)", 0),
			fixture.Exec("CREATE TABLE p_low PARTITION OF p FOR VALUES FROM(0) TO(10)", 0),
			fixture.Exec("CREATE TABLE p_high PARTITION OF p FOR VALUES FROM(10) TO(20)", 0),
			fixture.Exec("CREATE TABLE leaf_events(op TEXT, old_v INT, new_v INT)", 0),
			fixture.Exec("CREATE TABLE root_events(ev TEXT, o BIGINT, n BIGINT)", 0),
			fixture.Exec("CREATE FUNCTION p_low_before() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF NEW.v=999 THEN RETURN NULL; END IF; RETURN NEW; END$$", 0),
			fixture.Exec("CREATE FUNCTION p_low_row() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO leaf_events VALUES(TG_OP,CASE WHEN TG_OP='UPDATE' THEN OLD.v END,NEW.v); RETURN NULL; END$$", 0),
			fixture.Exec("CREATE TRIGGER p_low_before BEFORE UPDATE ON p_low FOR EACH ROW EXECUTE FUNCTION p_low_before()", 0),
			fixture.Exec("CREATE TRIGGER p_low_row AFTER INSERT OR UPDATE ON p_low FOR EACH ROW EXECUTE FUNCTION p_low_row()", 0),
			fixture.Exec("CREATE FUNCTION root_i() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO root_events VALUES('INSERT',NULL,(SELECT count(*) FROM x)); RETURN NULL; END$$", 0),
			fixture.Exec("CREATE FUNCTION root_u() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO root_events VALUES('UPDATE',(SELECT count(*) FROM y),(SELECT count(*) FROM x)); RETURN NULL; END$$", 0),
			fixture.Exec("CREATE TRIGGER root_i AFTER INSERT ON p REFERENCING NEW TABLE x FOR EACH STATEMENT EXECUTE FUNCTION root_i()", 0),
			fixture.Exec("CREATE TRIGGER root_u AFTER UPDATE ON p REFERENCING OLD TABLE y NEW TABLE x FOR EACH STATEMENT EXECUTE FUNCTION root_u()", 0),
			fixture.Exec("INSERT INTO p VALUES(1,10)", 1),
			fixture.Exec("INSERT INTO p VALUES(1,20),(2,30),(11,40) ON CONFLICT(k) DO UPDATE SET v=excluded.v", 3),
			fixture.Exec("INSERT INTO p VALUES(1,999) ON CONFLICT(k) DO UPDATE SET v=excluded.v", 0),
			func() fixture.Step {
				return fixture.Select("SELECT ev,o,n FROM root_events ORDER BY ev,o NULLS FIRST,n", []string{"ev", "o", "n"}, []string{"TEXT", "INT8", "INT8"}, [][]any{
					{"INSERT", nil, int64(0)}, {"INSERT", nil, int64(1)}, {"INSERT", nil, int64(2)},
					{"UPDATE", int64(0), int64(0)}, {"UPDATE", int64(1), int64(1)},
				})
			}(),
			func() fixture.Step {
				s := fixture.Select("SELECT op,old_v,new_v FROM leaf_events ORDER BY op,new_v", []string{"op", "old_v", "new_v"}, []string{"TEXT", "INT4", "INT4"}, [][]any{
					{"INSERT", nil, int64(10)}, {"INSERT", nil, int64(30)},
					{"UPDATE", int64(10), int64(20)},
				})
				s.Bag = true
				return s
			}(),
			fixture.Select("SELECT k,v FROM p ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(20)}, {int64(2), int64(30)}, {int64(11), int64(40)},
			}))
	})
}
