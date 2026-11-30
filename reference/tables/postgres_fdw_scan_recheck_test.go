package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	postgresFDWScanSchema = `"pf source ""quoted".`
	postgresFDWScanData   = postgresFDWScanSchema + `"data table"`
)

func postgresFDWScanBag(query string, names, types []string, rows [][]any, args ...any) fixture.Step {
	s := fixture.Select(query, names, types, rows, args...)
	s.Bag = true
	return s
}

func TestReferencePostgresFDWLocalRecheck(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	source := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s) }
	for _, q := range []string{
		`CREATE TABLE ` + postgresFDWScanSchema + `scan_collation(label text COLLATE pg_catalog."C")`,
		`CREATE TABLE ` + postgresFDWScanSchema + `scan_text(payload text)`,
		`CREATE VIEW ` + postgresFDWScanSchema + `scan_bad AS SELECT 'bad'::text AS payload`,
	} {
		source(fixture.Exec(q, 0))
	}
	source(fixture.Exec(`INSERT INTO `+postgresFDWScanSchema+`scan_collation VALUES ('ß'),('ss'),('no'),(NULL)`, 4))
	source(fixture.Exec(`INSERT INTO `+postgresFDWScanSchema+`scan_text VALUES ('01'),('+1'),(NULL)`, 3))

	columns := []string{"id", "label", "flag", "bytes"}
	types := []string{"INT4", "TEXT", "BOOL", "BYTEA"}
	duplicates := [][]any{{int64(2), nil, false, nil}, {int64(2), nil, false, nil}}
	allRows := [][]any{{int64(1), "x", true, "\x00\xff"}, duplicates[0], duplicates[1], {int64(3), "", nil, ""}}
	const sourceProjection = `SELECT "Remote ID" AS id,remote_label AS label,flag,bytes FROM ` + postgresFDWScanData
	source(postgresFDWScanBag(sourceProjection, columns, types, allRows))
	// Evaluate the same row-dependent qual on source data with the known local
	// setting. If it ran in the FDW session, the opposite set would survive.
	source(postgresFDWScanBag(sourceProjection+` WHERE '1'=CASE WHEN "Remote ID"=2 THEN '1' ELSE 'pf_physical' END`, columns, types, duplicates))

	const unicodeFold = `upper(label COLLATE pg_catalog.pg_unicode_fast)`
	const collationWhere = ` WHERE ` + unicodeFold + `='SS'`
	foldRows := [][]any{{"ß", "SS"}, {"ss", "SS"}}
	foldNames, foldTypes := []string{"label", "folded"}, []string{"TEXT", "TEXT"}
	source(postgresFDWScanBag(`SELECT label FROM `+postgresFDWScanSchema+`scan_collation WHERE upper(label)='SS'`, []string{"label"}, []string{"TEXT"}, [][]any{{"ss"}}))
	source(postgresFDWScanBag(`SELECT label,`+unicodeFold+` AS folded FROM `+postgresFDWScanSchema+`scan_collation`+collationWhere, foldNames, foldTypes, foldRows))

	values := [][]any{{int64(1)}, {int64(1)}, {nil}}
	valueNames, valueTypes := []string{"value"}, []string{"INT4"}
	source(postgresFDWScanBag(`SELECT payload::integer AS value FROM `+postgresFDWScanSchema+`scan_text WHERE payload IS NULL OR (payload::integer)::text='1'`, valueNames, valueTypes, values))
	source(fixture.Select(`SELECT payload FROM `+postgresFDWScanSchema+`scan_bad`, []string{"payload"}, []string{"TEXT"}, [][]any{{"bad"}}))

	joinNames := []string{"k", "id", "label", "flag"}
	joinTypes := []string{"INT4", "INT4", "TEXT", "BOOL"}
	match := []any{int64(2), int64(2), nil, false}
	matches := [][]any{match, match, match, match}
	extended := [][]any{{int64(4), nil, nil, nil}}
	leftRows := append(matches, extended...)
	const sourceJoin = `SELECT k.k,f."Remote ID" AS id,f.remote_label AS label,f.flag FROM (VALUES (2),(2),(4)) AS k(k) LEFT JOIN ` + postgresFDWScanData + ` AS f ON k.k=f."Remote ID"`
	source(postgresFDWScanBag(sourceJoin+` AND f.flag IS FALSE`, joinNames, joinTypes, leftRows))
	source(postgresFDWScanBag(sourceJoin+` WHERE f.flag IS FALSE`, joinNames, joinTypes, matches))

	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		postgresFDWPhysicalInstall(t, b, run)
		for _, q := range []string{
			`CREATE FOREIGN TABLE pf_scan_collation(label text COLLATE pg_catalog."C") SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name 'scan_collation')`,
			`CREATE FOREIGN TABLE pf_scan_text(value integer OPTIONS(column_name 'payload')) SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name 'scan_text')`,
			`CREATE FOREIGN TABLE pf_scan_bad(raw integer OPTIONS(column_name 'payload')) SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name 'scan_bad')`,
			`CREATE TABLE pf_local(k integer)`,
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec(`INSERT INTO pf_local VALUES (2),(2),(4)`, 3))
		const foreignProjection = `SELECT id,label,flag,bytes FROM pf_table`
		run(postgresFDWScanBag(foreignProjection, columns, types, allRows))
		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec(`SET LOCAL application_name='1'`, 0))
		run(postgresFDWScanBag(foreignProjection+` WHERE current_setting('application_name')=CASE WHEN id=2 THEN '1' ELSE 'pf_physical' END`, columns, types, duplicates))
		postgresFDWPID(t, p, c) // Observe the real remote application_name independently.
		run(postgresFDWScanBag(`SELECT label,`+unicodeFold+` AS folded FROM pf_scan_collation`+collationWhere, foldNames, foldTypes, foldRows))
		// Neither '01' nor '+1' equals the setting until converted using
		// the local integer descriptor. SQL NULL still survives its own arm.
		run(postgresFDWScanBag(`SELECT value FROM pf_scan_text WHERE value IS NULL OR value::text=current_setting('application_name')`, valueNames, valueTypes, values))
		run(fixture.Exec("COMMIT", 0))

		bad := fdwDiagnostic("22P02", `invalid input syntax for type integer: "bad"`)
		bad.Context = `column "picked" of foreign table "f"`
		postgresFDWQueryFailure(t, p, b, c, `SELECT picked FROM pf_scan_bad AS f(picked) WHERE picked::text=current_setting('application_name')`, prepared, bad)

		const leftJoin = `SELECT k.k,f.id,f.label,f.flag FROM pf_local AS k LEFT JOIN pf_table AS f ON k.k=f.id`
		const on = leftJoin + ` AND f.flag IS FALSE`
		run(postgresFDWScanBag(on, joinNames, joinTypes, leftRows))
		run(postgresFDWScanBag(leftJoin+` WHERE f.flag IS FALSE`, joinNames, joinTypes, matches))
		const query = on + ` WHERE k.k=$1`
		stmt, err := c.PrepareContext(p.Ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
		for _, trial := range []struct {
			key  int64
			rows [][]any
		}{{2, matches}, {4, extended}, {5, nil}, {2, matches}} {
			s := postgresFDWScanBag(query, joinNames, joinTypes, trial.rows, trial.key)
			run(s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
	})
}

func TestReferencePostgresFDWFetchBoundaries(t *testing.T) {
	p, provider := postgresFDWPhysicalScenario(t)
	for _, s := range []fixture.Step{
		fixture.Exec(`CREATE TABLE `+postgresFDWScanSchema+`scan_batch(payload text)`, 0),
		fixture.Exec(`INSERT INTO `+postgresFDWScanSchema+`scan_batch VALUES ('7'),('7')`, 2),
		fixture.Exec(`CREATE VIEW `+postgresFDWScanSchema+`scan_locked AS SELECT "Remote ID" AS id,remote_label AS label FROM `+postgresFDWScanData+` FOR UPDATE`, 0),
	} {
		fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s)
	}
	fetches := func() uint64 {
		var n uint64
		for _, w := range provider.Snapshot() {
			n += w.Activity().Fetches
		}
		return n
	}
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		postgresFDWPhysicalInstall(t, b, run)
		const all = `SELECT id,label,flag,bytes FROM pf_table`
		full := postgresFDWScanBag(all, []string{"id", "label", "flag", "bytes"}, []string{"INT4", "TEXT", "BOOL", "BYTEA"}, [][]any{
			{int64(1), "x", true, "\x00\xff"}, {int64(2), nil, false, nil}, {int64(2), nil, false, nil}, {int64(3), "", nil, ""},
		})
		for _, trial := range []struct {
			alter       string
			size, count uint64
		}{
			{"", 1, 5},
			{"ALTER FOREIGN TABLE pf_table OPTIONS(DROP fetch_size)", 2, 3},
			{"ALTER SERVER pf_server OPTIONS(DROP fetch_size)", 100, 1},
		} {
			if trial.alter != "" {
				run(fixture.Exec(trial.alter, 0))
			}
			before := fetches()
			run(full)
			if !b.PG {
				if got := fetches() - before; got != trial.count {
					t.Fatalf("fetch_size=%d: got %d real FETCH results, want %d", trial.size, got, trial.count)
				}
			}
		}
		t.Run("batch_input", func(t *testing.T) {
			run := func(s fixture.Step) {
				s.Prepared = prepared
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			}
			for _, q := range []string{
				`CREATE SCHEMA pf_helpers`,
				`CREATE SEQUENCE pf_helpers.batch_calls START 1`,
				`CREATE DOMAIN pf_helpers.batch_integer AS integer CHECK(nextval('pf_helpers.batch_calls')>0)`,
				`CREATE FOREIGN TABLE pf_scan_batch(n pf_helpers.batch_integer OPTIONS(column_name 'payload')) SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name 'scan_batch',fetch_size '2')`,
			} {
				run(fixture.Exec(q, 0))
			}
			calls := func(n int64, called bool) {
				t.Helper()
				run(fixture.Select(`SELECT last_value,is_called FROM pf_helpers.batch_calls`, []string{"last_value", "is_called"}, []string{"INT8", "BOOL"}, [][]any{{n, called}}))
			}
			calls(1, false)
			// The qualifier keeps LIMIT local. Identical source rows avoid
			// assuming which tuple the physical scan sees first.
			limited := fixture.Select(`SELECT n::integer AS n FROM pf_scan_batch WHERE current_setting('application_name')<>n::text LIMIT 1`, []string{"n"}, []string{"INT4"}, [][]any{{int64(7)}})
			run(limited)
			calls(2, true) // Both fetched values were checked before one was returned.
			run(fixture.Exec(`ALTER FOREIGN TABLE pf_scan_batch OPTIONS(SET fetch_size '1')`, 0))
			run(limited)
			calls(3, true) // The second value never crossed the wire in this scan.
		})
		t.Run("locking_view", func(t *testing.T) {
			create := fixture.Exec(`CREATE FOREIGN TABLE pf_scan_locked(id integer,label text) SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name 'scan_locked')`, 0)
			locked := postgresFDWScanBag(`SELECT id,label FROM pf_scan_locked`, []string{"id", "label"}, []string{"INT4", "TEXT"}, [][]any{{int64(1), "x"}, {int64(2), nil}, {int64(2), nil}, {int64(3), ""}})
			for _, s := range []fixture.Step{create, locked} {
				s.Prepared = prepared
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			}
		})
	})
}
