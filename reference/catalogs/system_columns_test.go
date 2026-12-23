package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"testing"

	"stuntgres/reference/fixture"
)

// System columns of catalog rows are computed, so their values are not compared
// with PostgreSQL's: only that they exist, differ between rows and name the same
// row.

// systemColumnsRead runs q directly and prepared, rejects NULL values and
// returns the row count.
func systemColumnsRead(t *testing.T, ctx context.Context, x fixture.Executor, q string) int {
	t.Helper()
	statement, err := x.PrepareContext(ctx, q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer statement.Close()
	count := 0
	for _, prepared := range []bool{false, true} {
		var rows *sql.Rows
		if prepared {
			rows, err = statement.QueryContext(ctx)
		} else {
			rows, err = x.QueryContext(ctx, q)
		}
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		values, targets := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		for count = 0; rows.Next(); count++ {
			if err := rows.Scan(targets...); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			for i, value := range values {
				if value == nil {
					t.Fatalf("%s: NULL %s", q, columns[i])
				}
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return count
}

func systemColumnsTrue(q string, names ...string) fixture.Step {
	types, row := make([]string, len(names)), make([]any, len(names))
	for i := range names {
		types[i], row[i] = "BOOL", true
	}
	return fixture.Select(q, names, types, [][]any{row})
}

func TestReferenceSystemColumnsCatalogQueries(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"sc_login"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { t.Helper(); fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			both := func(s fixture.Step) { t.Helper(); run(s); run(fixture.Prepared(s)) }
			run(fixture.Exec("CREATE ROLE sc_login LOGIN", 0))

			for _, login := range []bool{false, true} {
				if login {
					run(fixture.Exec("SET SESSION AUTHORIZATION sc_login", 0))
				}
				for _, q := range []string{
					"select ctid from pg_class limit 1",
					"select ctid from pg_type limit 1",
					"select ctid from pg_description limit 1",
					"select xmin from pg_proc limit 1",
					"select xmax from pg_attribute limit 1",
					"select count(*) from pg_class c join pg_namespace n on c.relnamespace = n.oid where c.xmin is not null",
					"select ctid from information_schema.sql_features limit 1",
					"select ctid, xmin, xmax, tableoid from pg_namespace limit 1",
				} {
					if n := systemColumnsRead(t, p.Ctx, c, q); n != 1 {
						t.Fatalf("%s: %d rows", q, n)
					}
				}
				// Which row is (0,1) depends on the history of the catalog.
				systemColumnsRead(t, p.Ctx, c, "select oid from pg_class where ctid = '(0,1)'")
				if login {
					both(fixture.Error("select ctid from pg_authid limit 1", "42501"))
				} else {
					systemColumnsRead(t, p.Ctx, c, "select ctid from pg_authid limit 1")
				}

				both(systemColumnsTrue("SELECT count(c.xmin)=count(*) AS v FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid WHERE c.xmax IS NOT NULL", "v"))
				both(systemColumnsTrue("SELECT count(*)=count(c.ctid) AS v FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace AND n.ctid IS NOT NULL", "v"))
				both(systemColumnsTrue("SELECT count(*)=0 AS v FROM pg_namespace n LEFT JOIN pg_class c ON c.relnamespace=n.oid AND c.ctid IS NOT NULL WHERE n.ctid IS NULL", "v"))
				both(systemColumnsTrue("SELECT c.ctid IS NULL AS v, c.xmin IS NULL AS x FROM pg_namespace n LEFT JOIN pg_class c ON false WHERE n.nspname='public'", "v", "x"))
				both(systemColumnsTrue("SELECT (SELECT ctid FROM pg_type WHERE typname='int4') IS NOT NULL AS v", "v"))
				both(systemColumnsTrue("SELECT (SELECT n.ctid FROM pg_namespace n WHERE n.oid=c.relnamespace) IS NOT NULL AS v FROM pg_class c WHERE c.relname='pg_type'", "v"))
				both(systemColumnsTrue("SELECT count(*)=1 AS v FROM pg_namespace GROUP BY ctid ORDER BY 1 LIMIT 1", "v"))
				both(systemColumnsTrue("WITH x AS (SELECT ctid AS t, xmin AS n FROM pg_proc) SELECT count(*)=count(t) AS v FROM x", "v"))
				both(systemColumnsTrue("SELECT n.ctid IS NOT NULL AS v, n::text<>'' AS w FROM pg_namespace n WHERE n.nspname='public'", "v", "w"))
				both(fixture.Select("SELECT tableoid::regclass::text AS v FROM pg_namespace WHERE nspname='public'", []string{"v"}, []string{"TEXT"}, [][]any{{"pg_namespace"}}))
				for _, q := range []string{
					"SELECT ctid FROM pg_tables", "SELECT xmin FROM pg_locks", "SELECT ctid FROM pg_stat_activity",
					"SELECT ctid FROM generate_series(1,2)", "SELECT xmax FROM information_schema.tables",
				} {
					both(fixture.Error(q, "42703"))
				}
				run(fixture.Exec("BEGIN", 0))
				run(fixture.Exec("DECLARE sc_cursor CURSOR FOR SELECT ctid IS NOT NULL AS v FROM pg_class", 0))
				run(systemColumnsTrue("FETCH 1 FROM sc_cursor", "v"))
				run(fixture.Exec("COMMIT", 0))
				run(fixture.Exec("PREPARE sc_statement(oid) AS SELECT ctid IS NOT NULL AS v FROM pg_class WHERE oid=$1", 0))
				run(systemColumnsTrue("EXECUTE sc_statement(1259)", "v"))
				run(fixture.Exec("DEALLOCATE sc_statement", 0))
				run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
			}

			source := p.Native
			if b.PG {
				source = p.CopyPostgres
			}
			copier, err := source.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer copier.Close()
			result, err := fixture.CopyTo(p.Ctx, copier, b.PG, "COPY (SELECT ctid, xmin FROM pg_namespace WHERE nspname='public') TO STDOUT", io.Discard)
			if err != nil || result.Count != 1 {
				t.Fatal("COPY", result, err)
			}

			// PostgreSQL freezes the one row of a sequence.
			run(fixture.Exec("CREATE SEQUENCE sc_sequence", 0))
			sequence := fixture.Select("SELECT ctid::text AS c, xmin::text AS n, xmax::text AS x, tableoid::regclass::text AS t FROM sc_sequence",
				[]string{"c", "n", "x", "t"}, []string{"TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{{"(0,1)", "2", "0", "sc_sequence"}})
			run(sequence)
			run(fixture.Prepared(sequence))

			// A catalog as the other input of statements that lock or write.
			run(fixture.Exec("CREATE TABLE sc_names(name name, hit boolean)", 0))
			run(fixture.Exec("INSERT INTO sc_names VALUES('public',false)", 1))
			run(systemColumnsTrue("UPDATE sc_names t SET hit=(n.xmin IS NOT NULL) FROM pg_namespace n WHERE t.name=n.nspname AND n.ctid IS NOT NULL RETURNING n.ctid IS NOT NULL AS v, n.xmax IS NOT NULL AS w", "v", "w"))
			merge := "MERGE INTO sc_names t USING pg_namespace n ON t.name=n.nspname AND n.ctid IS NOT NULL WHEN MATCHED THEN UPDATE SET hit=(n.xmax IS NOT NULL)"
			if b.PG {
				// lib/pq reports no MERGE row count.
				run(fixture.Exec(merge, 0))
			} else {
				run(fixture.Exec(merge, 1))
			}
			run(systemColumnsTrue("SELECT t.hit AS v, n.ctid IS NOT NULL AS w FROM sc_names t JOIN pg_namespace n ON t.name=n.nspname WHERE n.xmin IS NOT NULL FOR UPDATE OF t", "v", "w"))
			run(systemColumnsTrue("DELETE FROM sc_names t USING pg_namespace n WHERE t.name=n.nspname AND n.ctid IS NOT NULL RETURNING n.ctid IS NOT NULL AS v, n.xmin IS NOT NULL AS w", "v", "w"))
			run(fixture.Exec("CREATE VIEW sc_view AS SELECT ctid AS t, xmin AS n, oid FROM pg_class", 0))
			run(systemColumnsTrue("SELECT t IS NOT NULL AS v, n IS NOT NULL AS w FROM sc_view WHERE oid=1259", "v", "w"))
		})
	}
}

// A ctid read together with a key that restricts the catalog's rows names the
// same row as a ctid read without it, in the same and in a later statement.
func TestReferenceSystemColumnsKeyedRows(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { t.Helper(); fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			name := func(q, column, want string, args ...any) {
				t.Helper()
				s := fixture.Select(q, []string{column}, []string{"NAME"}, [][]any{{want}}, args...)
				run(s)
				run(fixture.Prepared(s))
			}
			run(fixture.Exec("CREATE VIEW sc_keyed AS SELECT ctid AS t, oid, relname FROM pg_class", 0))
			for _, relation := range []struct{ from, column, key, value, want string }{
				{"pg_class", "relname", "relname", "'pg_type'", "pg_type"},
				{"pg_class", "relname", "oid", "1247", "pg_type"},
				{"pg_type", "typname", "oid", "23", "int4"},
				{"pg_type", "typname", "typname", "'int4'", "int4"},
				{"pg_attribute", "attname", "attrelid=1259 AND attname", "'relname'", "relname"},
				{"pg_proc", "proname", "oid", "1242", "boolin"},
				{"pg_proc", "proname", "proname", "'boolin'", "boolin"},
			} {
				where := relation.key + "=" + relation.value
				row := "SELECT ctid FROM " + relation.from + " WHERE " + where
				// The row alone, found by ctid and by ctid under the same key.
				name("SELECT "+relation.column+" FROM "+relation.from+" WHERE ctid=("+row+")", relation.column, relation.want)
				name("SELECT "+relation.column+" FROM "+relation.from+" WHERE "+where+" AND ctid=("+row+")", relation.column, relation.want)
				// PostgreSQL's ctid of an unchanged row outlives the statement.
				var tid string
				if err := c.QueryRowContext(p.Ctx, "SELECT ctid::text FROM "+relation.from+" WHERE "+where).Scan(&tid); err != nil {
					t.Fatal(err)
				}
				name("SELECT "+relation.column+" FROM "+relation.from+" WHERE ctid=$1::tid", relation.column, relation.want, tid)
			}
			byParameter := "SELECT relname FROM pg_class WHERE relname=$1 AND ctid=(SELECT ctid FROM pg_class WHERE oid=$2)"
			name(byParameter, "relname", "pg_type", "pg_type", int64(1247))
			name("SELECT relname FROM sc_keyed WHERE t=(SELECT t FROM sc_keyed WHERE relname='pg_type')", "relname", "pg_type")
			name("SELECT relname FROM sc_keyed WHERE oid=1247 AND t=(SELECT t FROM sc_keyed WHERE oid=1247)", "relname", "pg_type")
			run(fixture.Select("SELECT oid::int8 AS v FROM pg_class WHERE ctid=(SELECT ctid FROM pg_class WHERE relname='pg_type')",
				[]string{"v"}, []string{"INT8"}, [][]any{{int64(1247)}}))
			run(systemColumnsTrue("SELECT xmin IS NOT NULL AS v, xmax IS NOT NULL AS w FROM pg_class WHERE relname='pg_type'", "v", "w"))
		})
	}
}

// Every system table gives each of its rows one ctid, the same in every
// occurrence of the table in a statement.
func TestReferenceSystemColumnsEveryCatalog(t *testing.T) {
	roles := []string{"sc_r1", "sc_r2", "sc_r3", "sc_r4"}
	fixture.RoleReferenceCleanup(t, roles)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			// Rows enough in the catalogs whose producers collect them from maps.
			statements := []string{"CREATE TABLE sc_t(a int, b int)", "CREATE TABLE sc_u(a int, b int)"}
			for i, role := range roles {
				statements = append(statements, "CREATE ROLE "+role, "COMMENT ON ROLE "+role+" IS 'sc'",
					"GRANT SELECT ON sc_t, sc_u TO "+role, fmt.Sprintf("SELECT lo_from_bytea(%d, 'sc')", 91001+i))
			}
			statements = append(statements,
				"GRANT sc_r1, sc_r2, sc_r3 TO sc_r4",
				"INSERT INTO sc_t SELECT g, g%3 FROM generate_series(1,20) g",
				"INSERT INTO sc_u SELECT g, g%5 FROM generate_series(1,20) g",
				"CREATE STATISTICS sc_s ON a, b FROM sc_t",
				"CREATE STATISTICS sc_v ON a, b FROM sc_u",
				"ANALYZE sc_t", "ANALYZE sc_u",
				// Defaults, dropped columns and default privileges, several of each.
				"ALTER TABLE sc_u ADD c int DEFAULT 1, ADD d int DEFAULT 2, ADD e int DEFAULT 3, ADD f int, ADD g int",
				"ALTER TABLE sc_u DROP f, DROP g",
				// Commented constraints and triggers.
				"CREATE FUNCTION sc_f() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'",
				"ALTER TABLE sc_t ADD CONSTRAINT sc_c1 CHECK (a>0), ADD CONSTRAINT sc_c2 CHECK (a>1-1), ADD CONSTRAINT sc_c3 CHECK (b<9), ADD CONSTRAINT sc_c4 CHECK (b<8)",
				"ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT ALL ON TABLES TO sc_r1",
				"ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT ALL ON SEQUENCES TO sc_r1",
				"ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT ALL ON TYPES TO sc_r1",
			)
			for i := 1; i <= 4; i++ {
				statements = append(statements,
					fmt.Sprintf("COMMENT ON CONSTRAINT sc_c%d ON sc_t IS 'sc'", i),
					fmt.Sprintf("CREATE TRIGGER sc_g%d BEFORE INSERT ON sc_t FOR EACH ROW EXECUTE FUNCTION sc_f()", i),
					fmt.Sprintf("COMMENT ON TRIGGER sc_g%d ON sc_t IS 'sc'", i))
			}
			defer func() {
				for i := range roles {
					c.ExecContext(p.Ctx, fmt.Sprintf("SELECT lo_unlink(%d)", 91001+i))
				}
			}()
			for _, q := range statements {
				if _, err := c.ExecContext(p.Ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			rows, err := c.QueryContext(p.Ctx, `SELECT n.nspname||'.'||c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
				WHERE c.relkind='r' AND n.nspname IN ('pg_catalog','information_schema') ORDER BY 1`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var relations []string
			for rows.Next() {
				var relation string
				if err := rows.Scan(&relation); err != nil {
					t.Fatal(err)
				}
				relations = append(relations, relation)
			}
			if err := rows.Err(); err != nil || len(relations) != 68 {
				t.Fatal("system tables", len(relations), err)
			}
			for _, relation := range relations {
				row := "r::text"
				// stuntgres cannot print pg_statistic_ext_data rows as text.
				if relation == "pg_catalog.pg_statistic_ext_data" {
					row = "r.stxoid::text||r.stxdinherit::text"
				}
				// Two occurrences add no pair of ctid and row to each other's.
				q := fmt.Sprintf(`SELECT count(*)=count(ctid) AND count(*)=count(xmin) AND count(*)=count(xmax) AS a,
					count(*)=count(DISTINCT ctid) AS d,
					(SELECT count(*) FROM (SELECT ctid, %[2]s FROM %[1]s r UNION SELECT ctid, %[2]s FROM %[1]s r) u)=count(*) AS s
					FROM %[1]s`, relation, row)
				t.Run(relation, func(t *testing.T) {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, systemColumnsTrue(q, "a", "d", "s"))
				})
			}
			// A change elsewhere leaves the ctid of a row.
			rowsOf := func(relation string) (all string) {
				t.Helper()
				q := "SELECT string_agg(ctid::text||r::text, ';' ORDER BY ctid) FROM " + relation + " r"
				if err := c.QueryRowContext(p.Ctx, q).Scan(&all); err != nil {
					t.Fatal(err)
				}
				return all
			}
			unchanged := map[string]string{}
			for i := range 8 {
				if _, err := c.ExecContext(p.Ctx, fmt.Sprintf("ALTER TABLE sc_t SET (fillfactor=%d)", 50+i)); err != nil {
					t.Fatal(err)
				}
				for _, relation := range []string{"pg_attrdef", "pg_attribute", "pg_authid", "pg_default_acl", "pg_depend", "pg_description", "pg_init_privs"} {
					if got := rowsOf(relation); i == 0 {
						unchanged[relation] = got
					} else if got != unchanged[relation] {
						t.Fatal("rows moved in", relation)
					}
				}
			}
			// Uncommitted objects are numbered alike.
			for _, q := range []string{"BEGIN", "CREATE SEQUENCE sc_s1", "CREATE SEQUENCE sc_s2", "CREATE SEQUENCE sc_s3", "CREATE SEQUENCE sc_s4"} {
				if _, err := c.ExecContext(p.Ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			before := rowsOf("pg_sequence")
			for range 8 {
				if rowsOf("pg_sequence") != before {
					t.Fatal("rows moved in pg_sequence")
				}
			}
			if _, err := c.ExecContext(p.Ctx, "ROLLBACK"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
