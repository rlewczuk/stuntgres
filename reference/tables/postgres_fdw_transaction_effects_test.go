package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

const postgresFDWTxSource = `"pf source ""quoted"`

func TestReferencePostgresFDWTransactionEffects(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	const table = "tx_effects"
	ids := []int{10, 20, 21, 22, 30, 40, 41, 50, 51, 52, 60, 70}
	source := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s) }
	postgresFDWTxCreateEffects(source, table, 10, ids)
	source(fixture.Exec(`CREATE VIEW `+postgresFDWTxSource+`.bad AS SELECT 1/(unused-92) AS bad FROM `+postgresFDWTxSource+`."data table"`, 0))
	source(fixture.Exec(`CREATE VIEW `+postgresFDWTxSource+`.tx_settings AS
		SELECT current_setting('transaction_isolation') AS isolation,
		       current_setting('transaction_read_only') AS read_only,
		       current_setting('transaction_deferrable') AS deferred_mode`, 0))

	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		postgresFDWPhysicalInstall(t, b, run)
		defer postgresFDWRemoteCleanup(t, p, c, "DELETE FROM "+postgresFDWTxSource+"."+table)
		postgresFDWTxMapEffects(run, table, ids)
		run(fixture.Exec(`CREATE FOREIGN TABLE pf_bad(bad integer) SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name 'bad')`, 0))
		run(fixture.Exec(`CREATE FOREIGN TABLE pf_tx_settings(isolation text,read_only text,deferred_mode text) SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name 'tx_settings')`, 0))
		run(fixture.Exec("CREATE TABLE pf_local(v integer PRIMARY KEY)", 0))

		// Reuse one mapped read statement on this owner across transaction blocks.
		q := "SELECT id,label FROM " + table + " ORDER BY id"
		var mapped fixture.Executor = c
		if prepared {
			stmt, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			mapped = fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
		}
		own := func(rows ...[]any) {
			fixture.RunStep(t, p.Ctx, mapped, b.Recorder, postgresFDWTxEffectRows(q, rows...))
		}
		outside := func(rows ...[]any) {
			postgresFDWTxObserveEffects(t, p, table, rows...)
		}
		local := func(values ...int64) {
			postgresFDWTxObserveLocal(t, p, b, values...)
		}
		mark := func(id int, label any) {
			run(postgresFDWTxWriteEffect(table, id, label))
		}
		fail := func() {
			d := fdwDiagnostic("22012", "division by zero")
			d.Context = `remote SQL command: SELECT bad FROM "pf source ""quoted".bad`
			s := fixture.ErrorDiagnostic("INSERT INTO pf_local SELECT bad FROM pf_bad", d)
			s.ErrorStage = "execute"
			run(s)
		}
		r10, r30 := []any{int64(10), nil}, []any{int64(30), ""}
		r50, r52 := []any{int64(50), ""}, []any{int64(52), ""}

		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("INSERT INTO pf_local VALUES(10)", 1))
		mark(10, nil)
		own(r10)
		run(fixture.Exec("SAVEPOINT tx_outer", 0))
		mark(20, "")
		run(fixture.Exec("SAVEPOINT tx_nested", 0))
		mark(21, "")
		own(r10, []any{int64(20), ""}, []any{int64(21), ""})
		run(fixture.Exec("ROLLBACK TO SAVEPOINT tx_outer", 0))
		own(r10)
		mark(22, "")
		own(r10, []any{int64(22), ""})
		run(fixture.Exec("ROLLBACK TO SAVEPOINT tx_outer", 0))
		own(r10)
		run(fixture.Exec("SAVEPOINT tx_child", 0))
		mark(30, "")
		run(fixture.Exec("RELEASE SAVEPOINT tx_child", 0))
		own(r10, r30)
		outside()
		local()
		run(fixture.Exec("COMMIT", 0))
		outside(r10, r30)
		local(10)

		// This mark precedes the first demand on the mapping in this block.
		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("SAVEPOINT tx_before_demand", 0))
		mark(40, "")
		own(r10, r30, []any{int64(40), ""})
		run(fixture.Exec("ROLLBACK TO SAVEPOINT tx_before_demand", 0))
		own(r10, r30)
		mark(41, "")
		own(r10, r30, []any{int64(41), ""})
		outside(r10, r30)
		run(fixture.Exec("ROLLBACK", 0))
		outside(r10, r30)

		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("INSERT INTO pf_local VALUES(50)", 1))
		mark(50, "")
		run(fixture.Exec("SAVEPOINT tx_error", 0))
		run(fixture.Exec("INSERT INTO pf_local VALUES(51)", 1))
		mark(51, "")
		own(r10, r30, r50, []any{int64(51), ""})
		fail()
		aborted := fixture.ErrorDiagnostic("SELECT 1", fdwDiagnostic("25P02", "current transaction is aborted, commands ignored until end of transaction block"))
		aborted.SelectRows, aborted.ErrorStage = true, "execute"
		if prepared {
			aborted.ErrorStage = "prepare"
		}
		run(aborted)
		run(fixture.Exec("ROLLBACK TO SAVEPOINT tx_error", 0))
		own(r10, r30, r50)
		run(fixture.Select("SELECT v FROM pf_local ORDER BY v", []string{"v"}, []string{"INT4"}, [][]any{{int64(10)}, {int64(50)}}))
		mark(52, "")
		own(r10, r30, r50, r52)
		outside(r10, r30)
		local(10)
		run(fixture.Exec("COMMIT", 0))
		outside(r10, r30, r50, r52)
		local(10, 50)

		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("INSERT INTO pf_local VALUES(60)", 1))
		mark(60, "")
		own(r10, r30, r50, r52, []any{int64(60), ""})
		fail()
		run(fixture.Exec("COMMIT", 0)) // A failed block ends by rolling back.
		outside(r10, r30, r50, r52)
		local(10, 50)

		// REL_18_6 postgres_fdw ships isolation, not READ ONLY or DEFERRABLE.
		run(fixture.Exec("BEGIN ISOLATION LEVEL SERIALIZABLE READ ONLY DEFERRABLE", 0))
		run(fixture.Select("SHOW transaction_read_only", []string{"transaction_read_only"}, []string{"TEXT"}, [][]any{{"on"}}))
		run(fixture.Select("SHOW transaction_deferrable", []string{"transaction_deferrable"}, []string{"TEXT"}, [][]any{{"on"}}))
		run(fixture.Select("SELECT isolation,read_only,deferred_mode FROM pf_tx_settings", []string{"isolation", "read_only", "deferred_mode"}, []string{"TEXT", "TEXT", "TEXT"}, [][]any{{"serializable", "off", "off"}}))
		mark(70, "")
		own(r10, r30, r50, r52, []any{int64(70), ""})
		outside(r10, r30, r50, r52)
		run(fixture.Exec("ROLLBACK", 0))
		outside(r10, r30, r50, r52)
	})
}

// Each one-row view runs the writer exactly when its projected id is fetched
// through the real stock scan, on the same remote transaction as the mapped read.
func postgresFDWTxCreateEffects(run func(fixture.Step), table string, nullID int, ids []int) {
	qualified := postgresFDWTxSource + "." + table
	run(fixture.Exec("CREATE TABLE "+qualified+"(id integer PRIMARY KEY,label text)", 0))
	run(fixture.Exec(`CREATE FUNCTION `+qualified+`_write(integer,text) RETURNS integer LANGUAGE plpgsql VOLATILE AS $$
BEGIN
  INSERT INTO `+qualified+` VALUES($1,$2);
  RETURN $1;
END;
$$`, 0))
	for _, id := range ids {
		label := "''::text"
		if id == nullID {
			label = "NULL::text"
		}
		run(fixture.Exec(fmt.Sprintf("CREATE VIEW %s_%d AS SELECT %s_write(%d,%s) AS id,%s AS label", qualified, id, qualified, id, label, label), 0))
	}
}

func postgresFDWTxMapEffects(run func(fixture.Step), table string, ids []int) {
	foreign := func(name string) {
		run(fixture.Exec("CREATE FOREIGN TABLE "+name+`(id integer,label text) SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name '`+name+`')`, 0))
	}
	foreign(table)
	for _, id := range ids {
		foreign(fmt.Sprintf("%s_%d", table, id))
	}
}

func postgresFDWTxEffectRows(q string, rows ...[]any) fixture.Step {
	return fixture.Select(q, []string{"id", "label"}, []string{"INT4", "TEXT"}, rows)
}

func postgresFDWTxWriteEffect(table string, id int, label any) fixture.Step {
	return postgresFDWTxEffectRows(fmt.Sprintf("SELECT id,label FROM %s_%d", table, id), []any{int64(id), label})
}

func postgresFDWTxObserveEffects(t *testing.T, p *fixture.Pair, table string, rows ...[]any) {
	t.Helper()
	q := "SELECT id,label FROM " + postgresFDWTxSource + "." + table + " ORDER BY id"
	fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, postgresFDWTxEffectRows(q, rows...))
}

func postgresFDWTxObserveLocal(t *testing.T, p *fixture.Pair, b fixture.Backend, values ...int64) {
	t.Helper()
	rows := make([][]any, 0, len(values))
	for _, v := range values {
		rows = append(rows, []any{v})
	}
	fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT v FROM pf_local ORDER BY v", []string{"v"}, []string{"INT4"}, rows))
}
