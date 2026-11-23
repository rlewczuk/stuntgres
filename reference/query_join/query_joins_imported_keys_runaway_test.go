package reference_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func importedKeysScenario(t *testing.T, setup []fixture.Step, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := c.Close(); err != nil {
					t.Error(err)
				}
			}()
			for _, s := range setup {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			}
			body(t, p, b, c)
		})
	}
}

func importedKeysBoth(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor, s fixture.Step) {
	t.Helper()
	for _, prepared := range []bool{false, true} {
		s.Prepared = prepared
		fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
	}
}

var importedKeysSetup = []fixture.Step{
	fixture.Exec("CREATE TABLE runaway_a(tag TEXT, k INT)", 0),
	fixture.Exec("INSERT INTO runaway_a VALUES ('a',1),('a',1),('null',NULL),('two',2)", 4),
	fixture.Exec("CREATE TABLE runaway_b(pad TEXT, k INT, tag TEXT)", 0),
	fixture.Exec("INSERT INTO runaway_b VALUES ('p',1,'x'),('p',1,'x'),('q',2,'y'),('n',NULL,'n')", 4),
	fixture.Exec("CREATE TABLE runaway_c(k INT)", 0),
	fixture.Exec("INSERT INTO runaway_c VALUES (1),(2)", 2),
}

const importedKeysQuery = `SELECT a.tag AS a_tag,b.tag AS b_tag,c.k FROM runaway_a a, runaway_b b, runaway_c c WHERE a.k=b.k AND b.k=c.k AND b.tag=$1`

func importedKeysSelection(q string, arg any, count int) fixture.Step {
	rows := make([][]any, 0, count)
	for range count {
		row := []any{"a", "x", int64(1)}
		if arg == "y" {
			row = []any{"two", "y", int64(2)}
		}
		rows = append(rows, row)
	}
	s := fixture.Select(q, []string{"a_tag", "b_tag", "k"}, []string{"TEXT", "TEXT", "INT4"}, rows, arg)
	s.Bag = true
	return s
}

func TestReferenceQueryJoinsImportedKeysReduction(t *testing.T) {
	importedKeysScenario(t, importedKeysSetup, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		t.Run("small", func(t *testing.T) {
			// A is width 2, B width 3: B.tag is parent slot 4, child slot 2.
			for _, q := range []string{importedKeysQuery, strings.ReplaceAll(importedKeysQuery, ", runaway_", " CROSS JOIN runaway_"), strings.Replace(importedKeysQuery, "a.k=b.k AND b.k=c.k", "b.k=a.k AND c.k=b.k", 1)} {
				for _, tc := range []struct {
					arg   any
					count int
				}{{"x", 4}, {"y", 1}, {nil, 0}, {"missing", 0}} {
					importedKeysBoth(t, p, b, c, importedKeysSelection(q, tc.arg, tc.count))
				}
			}
			importedKeysBoth(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM runaway_a CROSS JOIN runaway_b", []string{"n"}, []string{"INT8"}, [][]any{{int64(16)}}))
		})
		t.Run("growth", func(t *testing.T) {
			// This is the new bounded regression, not a replay of the original OOM.
			for _, join := range []string{",", " CROSS JOIN"} {
				q := "SELECT count(*) AS n FROM generate_series(1,20000) a(k)" + join + " generate_series(1,20000) b(k) WHERE a.k=b.k AND b.k=$1"
				for _, tc := range []struct {
					arg   any
					count int64
				}{{int64(1), 1}, {int64(20000), 1}, {nil, 0}, {int64(20001), 0}} {
					importedKeysBoth(t, p, b, c, fixture.Select(q, []string{"n"}, []string{"INT8"}, [][]any{{tc.count}}, tc.arg))
				}
			}
		})
	})
}

func TestReferenceQueryJoinsImportedKeysPrepared(t *testing.T) {
	importedKeysScenario(t, importedKeysSetup, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
		stmt, err := c.PrepareContext(ctx, importedKeysQuery)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := stmt.Close(); err != nil {
				t.Error(err)
			}
		}()
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: importedKeysQuery}
		for _, tc := range []struct {
			arg   any
			count int
		}{{"x", 4}, {"y", 1}, {nil, 0}, {"missing", 0}, {"x", 4}} {
			fixture.RunStep(t, p.Ctx, held, b.Recorder, importedKeysSelection(importedKeysQuery, tc.arg, tc.count))
		}
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("INSERT INTO runaway_b VALUES ('p',1,'x')", 1))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, importedKeysSelection(importedKeysQuery, "x", 6))
	})
}

// The captured current-server query has nine sources. The separately retained
// pre-9.0 compatibility branch adds pg_depend as its tenth, last source.
const importedKeysMetadataQuery = `SELECT
 current_database() AS "PKTABLE_CAT",pkn.nspname AS "PKTABLE_SCHEM",pkc.relname AS "PKTABLE_NAME",pka.attname AS "PKCOLUMN_NAME",
 current_database() AS "FKTABLE_CAT",fkn.nspname AS "FKTABLE_SCHEM",fkc.relname AS "FKTABLE_NAME",fka.attname AS "FKCOLUMN_NAME",
 pos.n AS "KEY_SEQ",
 CASE con.confupdtype WHEN 'c' THEN 0 WHEN 'n' THEN 2 WHEN 'd' THEN 4 WHEN 'r' THEN 1 WHEN 'p' THEN 1 WHEN 'a' THEN 3 ELSE NULL END AS "UPDATE_RULE",
 CASE con.confdeltype WHEN 'c' THEN 0 WHEN 'n' THEN 2 WHEN 'd' THEN 4 WHEN 'r' THEN 1 WHEN 'p' THEN 1 WHEN 'a' THEN 3 ELSE NULL END AS "DELETE_RULE",
 con.conname AS "FK_NAME",pkic.relname AS "PK_NAME",
 CASE WHEN con.condeferrable AND con.condeferred THEN 5 WHEN con.condeferrable THEN 6 ELSE 7 END AS "DEFERRABILITY"
 FROM pg_catalog.pg_namespace pkn,pg_catalog.pg_class pkc,pg_catalog.pg_attribute pka,
 pg_catalog.pg_namespace fkn,pg_catalog.pg_class fkc,pg_catalog.pg_attribute fka,
 pg_catalog.pg_constraint con,pg_catalog.generate_series(1,32) pos(n),pg_catalog.pg_class pkic
 WHERE pkn.oid=pkc.relnamespace AND pkc.oid=pka.attrelid AND pka.attnum=con.confkey[pos.n] AND con.confrelid=pkc.oid
 AND fkn.oid=fkc.relnamespace AND fkc.oid=fka.attrelid AND fka.attnum=con.conkey[pos.n] AND con.conrelid=fkc.oid
 AND con.contype='f' AND (pkic.relkind='i' OR pkic.relkind='I') AND pkic.oid=con.conindid`

func TestReferenceQueryJoinsImportedKeysMetadata(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "md1", "Md2")
	setup := []fixture.Step{
		fixture.Exec("CREATE SCHEMA md1", 0), fixture.Exec(`CREATE SCHEMA "Md2"`, 0),
		fixture.Exec(`CREATE TABLE md1.parent(id INT PRIMARY KEY,code VARCHAR(10) NOT NULL,region CHAR(2) NOT NULL,CONSTRAINT parent_code_region_key UNIQUE(code,region))`, 0),
		fixture.Exec(`CREATE TABLE md1.child(parent_id INT NOT NULL REFERENCES md1.parent(id) ON UPDATE CASCADE ON DELETE SET NULL,seq INT NOT NULL,code VARCHAR(10),region CHAR(2),self_parent INT,self_seq INT,
 CONSTRAINT child_pkey PRIMARY KEY(parent_id,seq),
 CONSTRAINT child_code_fk FOREIGN KEY(code,region) REFERENCES md1.parent(code,region) ON UPDATE RESTRICT ON DELETE SET DEFAULT DEFERRABLE INITIALLY DEFERRED,
 CONSTRAINT child_self_fk FOREIGN KEY(self_parent,self_seq) REFERENCES md1.child(parent_id,seq) ON DELETE CASCADE DEFERRABLE INITIALLY IMMEDIATE)`, 0),
		fixture.Exec(`CREATE TABLE "Md2"."T2"("K" INT PRIMARY KEY,parent_id INT REFERENCES md1.parent(id) ON DELETE NO ACTION)`, 0),
	}
	importedKeysScenario(t, setup, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		var db string
		if err := c.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&db); err != nil {
			t.Fatal(err)
		}
		rows := map[string][]any{
			"S1": {db, "md1", "child", "parent_id", db, "md1", "child", "self_parent", int64(1), int64(3), int64(0), "child_self_fk", "child_pkey", int64(6)},
			"S2": {db, "md1", "child", "seq", db, "md1", "child", "self_seq", int64(2), int64(3), int64(0), "child_self_fk", "child_pkey", int64(6)},
			"C1": {db, "md1", "parent", "code", db, "md1", "child", "code", int64(1), int64(1), int64(4), "child_code_fk", "parent_code_region_key", int64(5)},
			"C2": {db, "md1", "parent", "region", db, "md1", "child", "region", int64(2), int64(1), int64(4), "child_code_fk", "parent_code_region_key", int64(5)},
			"P":  {db, "md1", "parent", "id", db, "md1", "child", "parent_id", int64(1), int64(0), int64(2), "child_parent_id_fkey", "parent_pkey", int64(7)},
			"M":  {db, "md1", "parent", "id", db, "Md2", "T2", "parent_id", int64(1), int64(3), int64(3), "T2_parent_id_fkey", "parent_pkey", int64(7)},
		}
		columns := strings.Fields("PKTABLE_CAT PKTABLE_SCHEM PKTABLE_NAME PKCOLUMN_NAME FKTABLE_CAT FKTABLE_SCHEM FKTABLE_NAME FKCOLUMN_NAME KEY_SEQ UPDATE_RULE DELETE_RULE FK_NAME PK_NAME DEFERRABILITY")
		types := strings.Fields("NAME NAME NAME NAME NAME NAME NAME NAME INT4 INT4 INT4 NAME NAME INT4")
		legacy := strings.Replace(importedKeysMetadataQuery, "pg_catalog.pg_class pkic\n", "pg_catalog.pg_class pkic,pg_catalog.pg_depend dep\n", 1)
		legacy = strings.Replace(legacy, "(pkic.relkind='i' OR pkic.relkind='I') AND pkic.oid=con.conindid", "pkic.relkind='i' AND con.oid=dep.objid AND pkic.oid=dep.refobjid AND dep.classid='pg_constraint'::regclass::oid AND dep.refclassid='pg_class'::regclass::oid", 1)
		for _, shape := range []struct{ name, query string }{{"modern9", importedKeysMetadataQuery}, {"legacy10", legacy}} {
			t.Run(shape.name, func(t *testing.T) {
				for _, tc := range []struct {
					name, filter, order, keys string
					args                      []any
				}{
					{"imported", "fkn.nspname=$1 AND fkc.relname=$2", "pkn.nspname,pkc.relname,con.conname,pos.n", "S1 S2 C1 C2 P", []any{"md1", "child"}},
					{"mixed", "fkn.nspname=$1 AND fkc.relname=$2", "pkn.nspname,pkc.relname,con.conname,pos.n", "M", []any{"Md2", "T2"}},
					{"exported", "pkn.nspname=$1 AND pkc.relname=$2", "fkn.nspname,fkc.relname,con.conname,pos.n", "M C1 C2 P", []any{"md1", "parent"}},
					{"cross", "pkn.nspname=$1 AND fkn.nspname=$2 AND pkc.relname=$3 AND fkc.relname=$4", "fkn.nspname,fkc.relname,con.conname,pos.n", "C1 C2 P", []any{"md1", "md1", "parent", "child"}},
				} {
					t.Run(tc.name, func(t *testing.T) {
						want := make([][]any, 0)
						for _, key := range strings.Fields(tc.keys) {
							want = append(want, rows[key])
						}
						query := shape.query + " AND " + tc.filter + " ORDER BY " + tc.order
						selection := fixture.Select(query, columns, types, want, tc.args...)
						importedKeysBoth(t, p, b, c, selection)
						ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
						stmt, err := c.PrepareContext(ctx, query)
						if err != nil {
							t.Fatal(err)
						}
						defer func() {
							if err := stmt.Close(); err != nil {
								t.Error(err)
							}
						}()
						held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
						steps := []fixture.Step{selection}
						if tc.name == "imported" {
							steps = append(steps,
								fixture.Select(query, columns, types, [][]any{rows["M"]}, "Md2", "T2"),
								fixture.Select(query, columns, types, nil, "md1", "missing"))
						}
						steps = append(steps, fixture.Select(query, columns, types, nil, make([]any, len(tc.args))...), selection)
						for _, step := range steps {
							fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
						}
					})
				}
			})
		}
	})
}

func TestReferenceQueryJoinsImportedKeysSafety(t *testing.T) {
	setup := []fixture.Step{
		fixture.Exec("CREATE TABLE runaway_l(id INT,d INT)", 0), fixture.Exec("INSERT INTO runaway_l VALUES (1,0),(2,2),(3,5),(4,2)", 4),
		fixture.Exec("CREATE TABLE runaway_r(id INT,tag TEXT)", 0), fixture.Exec("INSERT INTO runaway_r VALUES (1,'x'),(2,'y'),(3,'z')", 3),
	}
	importedKeysScenario(t, setup, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		// The zero divisor of l(1,0) has no r.id=l.d partner; PostgreSQL still
		// reaches it at the right input's scan, alone or below a further source.
		for _, q := range []string{"SELECT r.id FROM runaway_r r,runaway_l l WHERE 10/l.d>0 AND r.id=l.d", "SELECT r.id FROM runaway_r r,runaway_l l,(VALUES(1)) c(k) WHERE 10/l.d>0 AND r.id=l.d"} {
			s := fixture.ErrorDiagnostic(q, fixture.ControlsReferenceDiagnostic("22012", "division by zero"))
			s.SelectRows, s.ErrorStage = true, "execute"
			importedKeysBoth(t, p, b, c, s)
		}
		// The zero divisor has an unavoidable equality match. Existing placement
		// tests own lateral, volatile, left-input and outer-join witnesses.
		s := fixture.ErrorDiagnostic("SELECT r.id FROM runaway_r r,runaway_l l WHERE r.id=l.id AND 10/l.d>0", fixture.ControlsReferenceDiagnostic("22012", "division by zero"))
		s.SelectRows, s.ErrorStage = true, "execute"
		importedKeysBoth(t, p, b, c, s)
		ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
		stmt, err := c.PrepareContext(ctx, s.Query)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := stmt.Close(); err != nil {
				t.Error(err)
			}
		}()
		fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: c, Statement: stmt, SQL: s.Query}, b.Recorder, s)
		importedKeysBoth(t, p, b, c, fixture.Select("SELECT r.id FROM runaway_r r CROSS JOIN runaway_l l WHERE r.id=l.id AND CASE WHEN l.d=0 THEN false ELSE 10/l.d>0 END ORDER BY r.id", []string{"id"}, []string{"INT4"}, [][]any{{int64(2)}, {int64(3)}}))
		importedKeysBoth(t, p, b, c, fixture.Select("SELECT l.id FROM runaway_l l,runaway_r r WHERE l.id=r.id AND (r.tag='x' OR r.tag='z') ORDER BY l.id", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(3)}}))
		importedKeysBoth(t, p, b, c, fixture.Select("SELECT l.id FROM runaway_l l LEFT JOIN runaway_r r ON l.id=r.id,(VALUES(1)) c(k) WHERE r.id IS NULL AND c.k=1", []string{"id"}, []string{"INT4"}, [][]any{{int64(4)}}))
		importedKeysBoth(t, p, b, c, fixture.Select("SELECT p.n,v.a[p.n] AS v FROM (VALUES(1),(2),(3),(NULL::int)) p(n),(VALUES(ARRAY[7,NULL::int])) v(a) WHERE p.n IS NULL OR p.n>=2 ORDER BY p.n NULLS LAST", []string{"n", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(2), nil}, {int64(3), nil}, {nil, nil}}))
	})
}
