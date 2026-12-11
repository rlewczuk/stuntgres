package reference_test

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const postgresFDWWriteEffectsSource = `"pf source ""quoted"`

func TestReferencePostgresFDWWriteEffects(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		postgresFDWPhysicalInstall(t, b, run)
		outside := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s) }
		const mapped = postgresFDWWriteEffectsSource + `."write defaults"`
		const duplicates = postgresFDWWriteEffectsSource + `."write duplicates"`
		const triggered = postgresFDWWriteEffectsSource + `."write triggers"`
		const trigger = postgresFDWWriteEffectsSource + `.write_effect_trigger`
		defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+mapped, "DROP TABLE IF EXISTS "+duplicates,
			"DROP TABLE IF EXISTS "+triggered, "DROP FUNCTION IF EXISTS "+trigger+"()")

		outside(fixture.Exec(`CREATE TABLE `+mapped+` (
			"Remote ID" integer PRIMARY KEY, remote_opt text DEFAULT 'remote-opt',
			hidden integer DEFAULT 41, wire_bytes bytea, "Remote Value" text DEFAULT 'remote-v',
			remote_gen integer GENERATED ALWAYS AS ("Remote ID" * 10) STORED)`, 0))
		run(fixture.Exec(`CREATE FOREIGN TABLE pf_write_mapped (
			local_value text OPTIONS(column_name 'Remote Value') DEFAULT 'local-v',
			"Local Key" integer OPTIONS(column_name 'Remote ID'), opt text OPTIONS(column_name 'remote_opt'),
			gen integer OPTIONS(column_name 'remote_gen') GENERATED ALWAYS AS ("Local Key" + 100) STORED,
			payload bytea OPTIONS(column_name 'wire_bytes'))
			SERVER pf_server OPTIONS(schema_name 'pf source "quoted', table_name 'write defaults')`, 0))
		inserted := func(q string, rows [][]any, args ...any) fixture.Step {
			return fixture.Select(q, []string{"prior", "key", "local_value", "opt", "gen", "payload"},
				[]string{"INT4", "INT4", "TEXT", "TEXT", "INT4", "BYTEA"}, rows, args...)
		}
		const returning = ` RETURNING old."Local Key" AS prior,new."Local Key" AS key,new.local_value,new.opt,new.gen,new.payload`
		run(inserted(`INSERT INTO pf_write_mapped ("Local Key") VALUES ($1::integer)`+returning,
			[][]any{{nil, int64(1), "local-v", nil, int64(10), nil}}, 1))

		const insert = `INSERT INTO pf_write_mapped ("Local Key",local_value,payload) VALUES ($1::integer,$2::text,$3::bytea)` + returning
		executeInsert, closeInsert := postgresFDWWriteHeld(t, p, b, c, prepared, insert, run)
		defer closeInsert()
		executeInsert(inserted(insert, [][]any{{nil, int64(2), nil, nil, int64(20), nil}}, 2, nil, nil))
		executeInsert(inserted(insert, [][]any{{nil, int64(3), "", nil, int64(30), ""}}, 3, "", []byte{}))

		mappedRows := func(rows ...[]any) {
			outside(fixture.Select(`SELECT "Remote ID","Remote Value",remote_opt,hidden,remote_gen,wire_bytes FROM `+mapped+` ORDER BY "Remote ID"`,
				[]string{"Remote ID", "Remote Value", "remote_opt", "hidden", "remote_gen", "wire_bytes"},
				[]string{"INT4", "TEXT", "TEXT", "INT4", "INT4", "BYTEA"}, rows))
		}
		nullRow := []any{int64(2), nil, nil, int64(41), int64(20), nil}
		emptyRow := []any{int64(3), "", nil, int64(41), int64(30), ""}
		mappedRows([]any{int64(1), "local-v", nil, int64(41), int64(10), nil}, nullRow, emptyRow)
		const quoted = `quo'ted \ path`
		run(fixture.Select(`UPDATE pf_write_mapped SET "Local Key"=$1::integer,local_value=$2::text,payload=$3::bytea WHERE "Local Key"=$4::integer
			RETURNING WITH (OLD AS o, NEW AS n) o."Local Key" AS before_key,n."Local Key" AS after_key,
			o.gen AS before_gen,n.gen AS after_gen,n.local_value,n.payload`,
			[]string{"before_key", "after_key", "before_gen", "after_gen", "local_value", "payload"},
			[]string{"INT4", "INT4", "INT4", "INT4", "TEXT", "BYTEA"},
			[][]any{{int64(1), int64(11), int64(10), int64(110), quoted, "\x00\xff"}}, 11, quoted, []byte{0, 255}, 1))
		mappedRows(nullRow, emptyRow, []any{int64(11), quoted, nil, int64(41), int64(110), "\x00\xff"})

		const remove = `DELETE FROM pf_write_mapped WHERE "Local Key"=$1::integer
			RETURNING WITH (OLD AS o, NEW AS n) o.*,n."Local Key" AS missing_key`
		deleteStep := func(rows [][]any, key int) fixture.Step {
			return fixture.Select(remove, []string{"local_value", "Local Key", "opt", "gen", "payload", "missing_key"},
				[]string{"TEXT", "INT4", "TEXT", "INT4", "BYTEA", "INT4"}, rows, key)
		}
		executeDelete, closeDelete := postgresFDWWriteHeld(t, p, b, c, prepared, remove, run)
		defer closeDelete()
		executeDelete(deleteStep([][]any{{quoted, int64(11), nil, int64(110), "\x00\xff", nil}}, 11))
		executeDelete(deleteStep(nil, 99)) // Same metadata even when no row matches.
		mappedRows(nullRow, emptyRow)

		outside(fixture.Exec(`CREATE TABLE `+duplicates+` (rid integer PRIMARY KEY, id integer, label text)`, 0))
		outside(fixture.Exec(`INSERT INTO `+duplicates+` VALUES (101,7,'duplicate'),(102,7,'duplicate'),(103,9,'unrelated')`, 3))
		run(fixture.Exec(`CREATE FOREIGN TABLE pf_write_duplicates (id integer,label text) SERVER pf_server
			OPTIONS(schema_name 'pf source "quoted', table_name 'write duplicates')`, 0))
		postgresFDWWriteDuplicateMatches(run, outside, duplicates)

		outside(fixture.Exec(`CREATE TABLE `+triggered+` (id integer PRIMARY KEY, label text)`, 0))
		outside(fixture.Exec(`CREATE FUNCTION `+trigger+`() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF TG_OP = 'DELETE' THEN
					IF OLD.id = 4 THEN RETURN NULL; END IF;
					RETURN OLD;
				END IF;
				IF NEW.label = 'suppress' THEN RETURN NULL; END IF;
				IF NEW.label <> '' THEN NEW.label := TG_OP || ':' || NEW.label; END IF;
				RETURN NEW;
			END $$`, 0))
		outside(fixture.Exec(`CREATE TRIGGER write_effect BEFORE INSERT OR UPDATE OR DELETE ON `+triggered+`
			FOR EACH ROW EXECUTE FUNCTION `+trigger+`()`, 0))
		run(fixture.Exec(`CREATE FOREIGN TABLE pf_write_trigger (id integer,label text) SERVER pf_server
			OPTIONS(schema_name 'pf source "quoted', table_name 'write triggers')`, 0))
		postgresFDWWriteTriggerEffects(t, p, b, c, prepared, run, outside, triggered)
	})
}

func postgresFDWWriteHeld(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepared bool, query string, direct func(fixture.Step)) (func(fixture.Step), func()) {
	t.Helper()
	if !prepared {
		return direct, func() {}
	}
	stmt, err := c.PrepareContext(p.Ctx, query)
	if err != nil {
		t.Fatalf("prepare held write %q: %v", query, err)
	}
	held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
	return func(s fixture.Step) {
		fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
	}, func() {
		if err := stmt.Close(); err != nil {
			t.Errorf("close held write %q: %v", query, err)
		}
	}
}

func postgresFDWWriteDuplicateMatches(run, outside func(fixture.Step), source string) {
	step := fixture.Select(`UPDATE pf_write_duplicates AS d SET id=$1::integer
		FROM (VALUES (7),(7)) AS m(k) WHERE d.id=m.k RETURNING old.id AS before_key,new.id AS after_key,m.k AS matched`,
		[]string{"before_key", "after_key", "matched"}, []string{"INT4", "INT4", "INT4"},
		[][]any{{int64(7), int64(12), int64(7)}, {int64(7), int64(12), int64(7)}}, 12)
	step.Bag = true
	run(step)
	run(fixture.Exec(`UPDATE pf_write_duplicates AS d SET label='once' FROM (VALUES (12),(12)) AS m(k) WHERE d.id=m.k`, 2))
	remote := func(rows ...[]any) {
		outside(fixture.Select(`SELECT rid,id,label FROM `+source+` ORDER BY rid`,
			[]string{"rid", "id", "label"}, []string{"INT4", "INT4", "TEXT"}, rows))
	}
	unrelated := []any{int64(103), int64(9), "unrelated"}
	remote([]any{int64(101), int64(12), "once"}, []any{int64(102), int64(12), "once"}, unrelated)
	step = fixture.Select(`DELETE FROM pf_write_duplicates AS d USING (VALUES (12),(12)) AS m(k) WHERE d.id=m.k
		RETURNING old.id AS removed,new.id AS missing,m.k AS matched`,
		[]string{"removed", "missing", "matched"}, []string{"INT4", "INT4", "INT4"},
		[][]any{{int64(12), nil, int64(12)}, {int64(12), nil, int64(12)}})
	step.Bag = true
	run(step)
	step.Rows = nil
	run(step)
	run(fixture.Exec(`UPDATE pf_write_duplicates SET label='absent' WHERE id=$1::integer`, 0, 12))
	run(fixture.Exec(`DELETE FROM pf_write_duplicates WHERE id=$1::integer`, 0, 12))
	remote(unrelated)
}

func postgresFDWWriteTriggerEffects(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepared bool, run, outside func(fixture.Step), source string) {
	cols, types := []string{"id", "label"}, []string{"INT4", "TEXT"}
	remote := func(rows ...[]any) {
		outside(fixture.Select(`SELECT id,label FROM `+source+` ORDER BY id`, cols, types, rows))
	}
	const insert = `INSERT INTO pf_write_trigger (id,label) VALUES ($1::integer,$2::text) RETURNING id,label`
	run(fixture.Select(insert, cols, types, [][]any{{int64(1), "INSERT:value"}}, 1, "value"))
	run(fixture.Select(insert, cols, types, nil, 2, "suppress"))
	run(fixture.Exec(`INSERT INTO pf_write_trigger (id,label) VALUES (2,'suppress')`, 0))
	step := fixture.Select(`INSERT INTO pf_write_trigger (id,label)
		SELECT v.id,v.label FROM (VALUES (2,'suppress'::text),(3,''),(4,NULL)) AS v(id,label) RETURNING 1 AS effect`,
		[]string{"effect"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(1)}})
	step.Bag = true
	run(step)
	run(fixture.Exec(`INSERT INTO pf_write_trigger (id,label) VALUES (5,'plain')`, 1))
	remote([]any{int64(1), "INSERT:value"}, []any{int64(3), ""}, []any{int64(4), nil}, []any{int64(5), "INSERT:plain"})

	const update = `UPDATE pf_write_trigger SET label=$1::text WHERE id=$2::integer RETURNING old.label AS before_label,new.label AS after_label`
	executeUpdate, closeUpdate := postgresFDWWriteHeld(t, p, b, c, prepared, update, run)
	defer closeUpdate()
	updateStep := func(rows [][]any, label string, id int) fixture.Step {
		return fixture.Select(update, []string{"before_label", "after_label"}, []string{"TEXT", "TEXT"}, rows, label, id)
	}
	executeUpdate(updateStep([][]any{{"INSERT:value", "UPDATE:changed"}}, "changed", 1))
	executeUpdate(updateStep(nil, "suppress", 1))
	executeUpdate(updateStep(nil, "missing", 99))
	run(fixture.Exec(`UPDATE pf_write_trigger SET label='suppress' WHERE id=1`, 0))
	remote([]any{int64(1), "UPDATE:changed"}, []any{int64(3), ""}, []any{int64(4), nil}, []any{int64(5), "INSERT:plain"})

	const remove = `DELETE FROM pf_write_trigger WHERE id=$1::integer RETURNING old.id AS id,old.label AS label,new.id AS missing`
	run(fixture.Select(remove, []string{"id", "label", "missing"}, []string{"INT4", "TEXT", "INT4"}, nil, 4))
	run(fixture.Select(remove, []string{"id", "label", "missing"}, []string{"INT4", "TEXT", "INT4"},
		[][]any{{int64(1), "UPDATE:changed", nil}}, 1))
	run(fixture.Exec(`DELETE FROM pf_write_trigger WHERE id IN (3,4)`, 1))
	// The local RETURNING expression fails after real remote effects; those effects must roll back together.
	bad := fixture.ImplicitError(`INSERT INTO pf_write_trigger (id,label) VALUES (6,'one'),(7,'two') RETURNING 1/(id-7)`,
		fixture.Diagnostic{Code: "22012", Message: "division by zero"})
	bad.ErrorStage = "execute"
	run(bad)
	remote([]any{int64(4), nil}, []any{int64(5), "INSERT:plain"})
}

func TestReferencePostgresFDWWriteControls(t *testing.T) {
	p, provider := postgresFDWPhysicalScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		postgresFDWPhysicalInstall(t, b, run)
		const source = postgresFDWWriteEffectsSource + `."write controls"`
		defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+source)
		outside := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s) }
		outside(fixture.Exec(`CREATE TABLE `+source+` (id integer PRIMARY KEY,label text,writer_pid integer DEFAULT pg_backend_pid())`, 0))
		for _, s := range []fixture.Step{
			fixture.Exec(`CREATE FOREIGN TABLE pf_write_control (k integer OPTIONS(column_name 'id'),label text) SERVER pf_server
				OPTIONS(schema_name 'pf source "quoted',table_name 'write controls',fetch_size '1',batch_size '2')`, 0),
			fixture.Exec(`ALTER FOREIGN TABLE pf_write_control RENAME COLUMN k TO "Mapped Key"`, 0),
			fixture.Exec(`ALTER SERVER pf_server RENAME TO pf_write_server`, 0),
			fixture.Exec(`ALTER FUNCTION postgres_fdw_handler() RENAME TO pf_write_handler`, 0),
			fixture.Exec(`ALTER FOREIGN DATA WRAPPER postgres_fdw RENAME TO pf_alias`, 0),
			fixture.Exec(`CREATE TABLE pf_local (v integer)`, 0),
			fixture.Exec(`INSERT INTO pf_local VALUES (73)`, 1),
		} {
			run(s)
		}
		check := func(executor fixture.Executor, recorder *fixture.Recorder) {
			postgresFDWWriteControlIdentity(t, p, executor, recorder, prepared)
		}
		check(c, b.Recorder)
		const insert = `INSERT INTO pf_write_control ("Mapped Key",label) VALUES ($1::integer,$2::text) RETURNING "Mapped Key",label`
		const first = "foreign-only value before dump"
		keyLabel := []string{"Mapped Key", "label"}
		keyLabelTypes := []string{"INT4", "TEXT"}
		executeInsert, closeInsert := postgresFDWWriteHeld(t, p, b, c, prepared, insert, run)
		defer closeInsert()
		executeInsert(fixture.Select(insert, keyLabel, keyLabelTypes, [][]any{{int64(1), first}}, 1, first))
		const contents = `SELECT id,label,writer_pid FROM ` + source + ` ORDER BY id`
		endpoint := func(rows ...[]any) {
			outside(fixture.Select(contents, []string{"id", "label", "writer_pid"}, []string{"INT4", "TEXT", "INT4"}, rows))
		}
		pid := postgresFDWPID(t, p, c)
		endpoint([]any{int64(1), first, int64(pid)})
		if b.PG {
			return // Dump, Reset and Restore are native controls.
		}

		var wire *fixture.ExternalSQLWire
		for _, w := range provider.Snapshot() {
			if w.Info().BackendPID == pid {
				wire = w
				break
			}
		}
		if wire == nil {
			t.Fatalf("could not find the real writer connection PID %d", pid)
		}
		opens, activity := provider.OpenCalls(), wire.Activity()
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if provider.OpenCalls() != opens || wire.Activity() != activity {
			t.Fatal("Dump performed physical endpoint work")
		}
		if strings.Contains(dump.String(), first) {
			t.Fatal("Dump serialized foreign row data")
		}
		outside(fixture.Exec(`UPDATE `+source+` SET label='changed outside after dump' WHERE id=1`, 1))
		outside(fixture.Exec(`INSERT INTO `+source+` VALUES (2,'inserted outside after dump',0)`, 1))
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		postgresFDWObserveGone(t, p, pid)
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		check(c, b.Recorder)
		if provider.OpenCalls() != opens {
			t.Fatal("Reset/Restore opened endpoint transport")
		}
		changed := []any{int64(1), "changed outside after dump", int64(pid)}
		inserted := []any{int64(2), "inserted outside after dump", int64(0)}
		endpoint(changed, inserted)
		run(fixture.Select(`SELECT "Mapped Key",label FROM pf_write_control ORDER BY "Mapped Key"`, keyLabel, keyLabelTypes,
			[][]any{{int64(1), changed[1]}, {int64(2), inserted[1]}}))
		executeInsert(fixture.Select(insert, keyLabel, keyLabelTypes, [][]any{{int64(3), "on restored owner"}}, 3, "on restored owner"))
		newPID := postgresFDWPID(t, p, c)
		if newPID == pid {
			t.Fatal("restored write resurrected the old physical connection")
		}
		restored := []any{int64(3), "on restored owner", int64(newPID)}
		endpoint(changed, inserted, restored)

		// A fresh matching Driver restores only definitions, then independently writes current data.
		d := stuntgres.NewDriver()
		destination := &fixture.ExternalSQLProvider{}
		if err := postgresFDWConfigure(d, destination, fixture.ExternalSQLFixtureVersion, true); err != nil {
			t.Fatal(err)
		}
		connector, err := d.OpenConnector("postgres-fdw-write-controls/" + t.Name())
		if err != nil {
			t.Fatal(err)
		}
		raw := sql.OpenDB(connector)
		defer raw.Close()
		db, recorder := fixture.RecordedNativePool(t, connector)
		defer db.Close()
		if err := stuntgres.Restore(p.Ctx, raw, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		check(db, recorder)
		if destination.OpenCalls() != 0 {
			t.Fatal("fresh Restore opened endpoint transport")
		}
		update := fixture.Select(`UPDATE pf_write_control SET label=label||' / fresh write' WHERE "Mapped Key"=$1::integer
			RETURNING old.label AS before_label,new.label AS after_label`,
			[]string{"before_label", "after_label"}, []string{"TEXT", "TEXT"},
			[][]any{{"changed outside after dump", "changed outside after dump / fresh write"}}, 1)
		update.Prepared = prepared
		fixture.RunStep(t, p.Ctx, db, recorder, update)
		wires := destination.Snapshot()
		if len(wires) != 1 || wires[0].Info().BackendPID == pid || wires[0].Info().BackendPID == newPID {
			t.Fatal("fresh Driver did not use its own physical connection")
		}
		changed[1] = "changed outside after dump / fresh write"
		endpoint(changed, inserted, restored)
		if err := stuntgres.Reset(p.Ctx, raw); err != nil {
			t.Fatal(err)
		}
		postgresFDWObserveGone(t, p, wires[0].Info().BackendPID)
	})
}

func postgresFDWWriteControlIdentity(t *testing.T, p *fixture.Pair, executor fixture.Executor, recorder *fixture.Recorder, prepared bool) {
	t.Helper()
	for _, s := range []fixture.Step{
		fixture.Select(`SELECT v FROM pf_local`, []string{"v"}, []string{"INT4"}, [][]any{{int64(73)}}),
		fixture.Select(`SELECT w.fdwhandler='pf_write_handler()'::regprocedure AS handler,
			w.fdwvalidator='postgres_fdw_validator(text[],oid)'::regprocedure AS validator,
			w.fdwowner=e.extowner AS owner, s.srvowner=fclass.relowner AS table_owner,
			m.umuser=fclass.relowner AS mapped_owner
			FROM pg_foreign_data_wrapper w JOIN pg_foreign_server s ON s.srvfdw=w.oid
			JOIN pg_foreign_table f ON f.ftserver=s.oid JOIN pg_class fclass ON fclass.oid=f.ftrelid
			JOIN pg_user_mapping m ON m.umserver=s.oid JOIN pg_extension e ON e.extname='postgres_fdw'
			JOIN pg_depend dep ON dep.classid=2328::oid AND dep.objid=w.oid AND dep.refclassid=3079::oid AND dep.refobjid=e.oid AND dep.deptype='e'
			WHERE w.fdwname='pf_alias' AND s.srvname='pf_write_server' AND f.ftrelid='pf_write_control'::regclass`,
			[]string{"handler", "validator", "owner", "table_owner", "mapped_owner"}, []string{"BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
			[][]any{{true, true, true, true, true}}),
		fixture.Select(`SELECT ftoptions FROM pg_foreign_table WHERE ftrelid='pf_write_control'::regclass`,
			[]string{"ftoptions"}, []string{"_TEXT"}, [][]any{{relationOptionsArray([]string{`schema_name=pf source "quoted`, "table_name=write controls", "fetch_size=1", "batch_size=2"})}}),
		fixture.Select(`SELECT attfdwoptions FROM pg_attribute WHERE attrelid='pf_write_control'::regclass AND attname='Mapped Key'`,
			[]string{"attfdwoptions"}, []string{"_TEXT"}, [][]any{{"{column_name=id}"}}),
		fixture.Select(`SELECT o.option_name,o.option_value FROM pg_foreign_server s
			CROSS JOIN LATERAL pg_options_to_table(s.srvoptions) o
			WHERE s.srvname='pf_write_server' AND o.option_name IN ('application_name','dbname','fetch_size') ORDER BY o.option_name`,
			[]string{"option_name", "option_value"}, []string{"TEXT", "TEXT"}, [][]any{{"application_name", "pf_physical"}, {"dbname", "stuntgres_reference"}, {"fetch_size", "2"}}),
		fixture.Select(`SELECT o.option_value FROM pg_user_mapping m JOIN pg_foreign_server s ON s.oid=m.umserver
			CROSS JOIN LATERAL pg_options_to_table(m.umoptions) o WHERE s.srvname='pf_write_server' AND o.option_name='user'`,
			[]string{"option_value"}, []string{"TEXT"}, [][]any{{"stuntgres"}}),
	} {
		s.Prepared = prepared
		fixture.RunStep(t, p.Ctx, executor, recorder, s)
	}
}

func TestReferencePostgresFDWWriteReturningCTID(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		const remote = postgresFDWBatchSchema + ".pfw_ctid"
		source := postgresFDWBatchSource(t, p)
		defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+remote)
		source(fixture.Exec("CREATE TABLE "+remote+"(id integer PRIMARY KEY, v text)", 0))
		postgresFDWPhysicalInstall(t, b, run)
		run(fixture.Exec(`CREATE FOREIGN TABLE pfw_ctid(id integer, v text) SERVER pf_server OPTIONS(schema_name 'pf source "quoted', table_name 'pfw_ctid')`, 0))

		queryRow := func(q string) (string, string, sql.NullString, bool) {
			t.Helper()
			var rows *sql.Rows
			var err error
			if prepared {
				stmt, prepErr := c.PrepareContext(p.Ctx, q)
				if prepErr != nil {
					t.Fatalf("%s prepare: %v", q, prepErr)
				}
				defer stmt.Close()
				rows, err = stmt.QueryContext(p.Ctx)
			} else {
				rows, err = c.QueryContext(p.Ctx, q)
			}
			if err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			defer rows.Close()
			if !rows.Next() {
				t.Fatalf("%s: expected 1 row, err=%v", q, rows.Err())
			}
			var a, bVal string
			var opt sql.NullString
			var ok bool
			if err := rows.Scan(&a, &bVal, &opt, &ok); err != nil {
				t.Fatalf("%s scan: %v", q, err)
			}
			if rows.Next() {
				t.Fatalf("%s: unexpected second row", q)
			}
			return a, bVal, opt, ok
		}

		insCTID, insNewCTID, insOldCTID, insOID := queryRow(
			"INSERT INTO pfw_ctid VALUES (1, 'a') RETURNING ctid::text, new.ctid::text, old.ctid::text, tableoid='pfw_ctid'::regclass::oid",
		)
		if !strings.HasPrefix(insCTID, "(") || insCTID != insNewCTID || insOldCTID.Valid || !insOID {
			t.Fatalf("INSERT RETURNING ctid got ctid=%q new=%q old=%v same_oid=%t", insCTID, insNewCTID, insOldCTID, insOID)
		}

		updOldCTID, updNewCTID, updCTID, updOID := queryRow(
			"UPDATE pfw_ctid SET v='b' WHERE id=1 RETURNING old.ctid::text, new.ctid::text, ctid::text, old.tableoid='pfw_ctid'::regclass::oid AND new.tableoid='pfw_ctid'::regclass::oid",
		)
		if updOldCTID != "(4294967295,0)" || !strings.HasPrefix(updNewCTID, "(") || !updCTID.Valid || updCTID.String != updNewCTID || updNewCTID == insCTID || !updOID {
			t.Fatalf("UPDATE RETURNING ctid got old=%q new=%q ctid=%v same_oid=%t (inserted=%q)", updOldCTID, updNewCTID, updCTID, updOID, insCTID)
		}

		delCTID, delOldCTID, delNewCTID, delOID := queryRow(
			"DELETE FROM pfw_ctid WHERE id=1 RETURNING ctid::text, old.ctid::text, new.ctid::text, old.tableoid='pfw_ctid'::regclass::oid",
		)
		if delCTID != updNewCTID || delOldCTID != updNewCTID || delNewCTID.Valid || !delOID {
			t.Fatalf("DELETE RETURNING ctid got ctid=%q old=%q new=%v same_oid=%t (updated=%q)", delCTID, delOldCTID, delNewCTID, delOID, updNewCTID)
		}
	})
}

func TestReferencePostgresFDWWriteInheritance(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		const remoteParent = postgresFDWBatchSchema + ".pfw_inh_parent_src"
		const remoteChild = postgresFDWBatchSchema + ".pfw_inh_child_src"
		source := postgresFDWBatchSource(t, p)
		defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+remoteChild+", "+remoteParent)
		source(fixture.Exec("CREATE TABLE "+remoteParent+"(id integer PRIMARY KEY, v text)", 0))
		source(fixture.Exec("CREATE TABLE "+remoteChild+"(id integer PRIMARY KEY, v text)", 0))
		source(fixture.Exec("INSERT INTO "+remoteParent+" VALUES (1,'p1'),(2,'p2')", 2))
		source(fixture.Exec("INSERT INTO "+remoteChild+" VALUES (7,'c7'),(8,'c8')", 2))
		postgresFDWPhysicalInstall(t, b, run)
		run(fixture.Exec(`CREATE FOREIGN TABLE pfw_inh_parent(id integer, v text) SERVER pf_server OPTIONS(schema_name 'pf source "quoted', table_name 'pfw_inh_parent_src')`, 0))
		run(fixture.Exec(`CREATE FOREIGN TABLE pfw_inh_child() INHERITS(pfw_inh_parent) SERVER pf_server OPTIONS(schema_name 'pf source "quoted', table_name 'pfw_inh_child_src')`, 0))
		run(fixture.Exec("CREATE TABLE pfw_inh_local(extra text) INHERITS(pfw_inh_parent)", 0))
		run(fixture.Exec("INSERT INTO pfw_inh_local(id, v, extra) VALUES (10,'l10','e10'),(11,'l11','e11')", 2))

		run(fixture.Exec("UPDATE ONLY pfw_inh_parent SET v='only' WHERE id IN (1,7,10)", 1))
		source(fixture.Select("SELECT id, v FROM "+remoteParent+" ORDER BY id", []string{"id", "v"}, []string{"INT4", "TEXT"},
			[][]any{{int64(1), "only"}, {int64(2), "p2"}}))
		source(fixture.Select("SELECT id, v FROM "+remoteChild+" ORDER BY id", []string{"id", "v"}, []string{"INT4", "TEXT"},
			[][]any{{int64(7), "c7"}, {int64(8), "c8"}}))

		upd := fixture.Select("UPDATE pfw_inh_parent SET id=id+100 WHERE id IN (2,7,10) RETURNING id, v",
			[]string{"id", "v"}, []string{"INT4", "TEXT"},
			[][]any{{int64(102), "p2"}, {int64(107), "c7"}, {int64(110), "l10"}})
		upd.Bag = true
		run(upd)

		run(fixture.Exec("DELETE FROM ONLY pfw_inh_parent WHERE id IN (1,8,11)", 1))
		del := fixture.Select("DELETE FROM pfw_inh_parent WHERE id IN (102,8,11) RETURNING id",
			[]string{"id"}, []string{"INT4"}, [][]any{{int64(102)}, {int64(8)}, {int64(11)}})
		del.Bag = true
		run(del)

		// Rollback atomicity across foreign and local descendants.
		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("UPDATE pfw_inh_parent SET v='rolled' WHERE id IN (107,110)", 2))
		run(fixture.Exec("ROLLBACK", 0))
		source(fixture.Select("SELECT id, v FROM "+remoteParent+" ORDER BY id", []string{"id", "v"}, []string{"INT4", "TEXT"}, nil))
		source(fixture.Select("SELECT id, v FROM "+remoteChild+" ORDER BY id", []string{"id", "v"}, []string{"INT4", "TEXT"},
			[][]any{{int64(107), "c7"}}))
		run(fixture.Select("SELECT id, v, extra FROM pfw_inh_local ORDER BY id", []string{"id", "v", "extra"}, []string{"INT4", "TEXT", "TEXT"},
			[][]any{{int64(110), "l10", "e10"}}))
	})
}

func TestReferencePostgresFDWWriteExplain(t *testing.T) {
	p, provider := postgresFDWPhysicalScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		const remote = postgresFDWBatchSchema + ".pfw_explain"
		source := postgresFDWBatchSource(t, p)
		defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+remote)
		source(fixture.Exec("CREATE TABLE "+remote+"(id integer PRIMARY KEY, v text)", 0))
		source(fixture.Exec("INSERT INTO "+remote+" VALUES (1,'init'),(2,'keep')", 2))
		postgresFDWPhysicalInstall(t, b, run)
		run(fixture.Exec(`CREATE FOREIGN TABLE pfw_explain(id integer, v text) SERVER pf_server OPTIONS(schema_name 'pf source "quoted', table_name 'pfw_explain')`, 0))

		explainLines := func(q string) string {
			t.Helper()
			rows, err := c.QueryContext(p.Ctx, q)
			if err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			defer rows.Close()
			var lines []string
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatalf("%s scan: %v", q, err)
				}
				lines = append(lines, line)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("%s rows: %v", q, err)
			}
			return strings.Join(lines, "\n")
		}

		opens := provider.OpenCalls()
		updPlan := explainLines("EXPLAIN UPDATE pfw_explain SET v='x' WHERE id=1")
		delPlan := explainLines("EXPLAIN DELETE FROM pfw_explain WHERE id=1")
		if !b.PG && provider.OpenCalls() != opens {
			t.Fatal("plain EXPLAIN opened endpoint transport")
		}
		if !strings.Contains(updPlan, "Foreign Update on pfw_explain") || strings.Contains(updPlan, "Foreign Scan") {
			t.Fatalf("direct UPDATE EXPLAIN unexpected:\n%s", updPlan)
		}
		if !strings.Contains(delPlan, "Foreign Delete on pfw_explain") || strings.Contains(delPlan, "Foreign Scan") {
			t.Fatalf("direct DELETE EXPLAIN unexpected:\n%s", delPlan)
		}

		rowwisePlan := explainLines("EXPLAIN UPDATE pfw_explain SET v='x' WHERE id=1 RETURNING id")
		if !b.PG && (!strings.Contains(rowwisePlan, "Update on pfw_explain") || !strings.Contains(rowwisePlan, "Foreign Scan on pfw_explain")) {
			t.Fatalf("row-wise UPDATE EXPLAIN unexpected:\n%s", rowwisePlan)
		}

		updAnalyze := explainLines("EXPLAIN ANALYZE UPDATE pfw_explain SET v='changed' WHERE id=1")
		if !strings.Contains(updAnalyze, "Foreign Update on pfw_explain") || strings.Contains(updAnalyze, "Foreign Scan") {
			t.Fatalf("direct UPDATE EXPLAIN ANALYZE unexpected:\n%s", updAnalyze)
		}
		delAnalyze := explainLines("EXPLAIN ANALYZE DELETE FROM pfw_explain WHERE id=1")
		if !strings.Contains(delAnalyze, "Foreign Delete on pfw_explain") || strings.Contains(delAnalyze, "Foreign Scan") {
			t.Fatalf("direct DELETE EXPLAIN ANALYZE unexpected:\n%s", delAnalyze)
		}
		source(fixture.Select("SELECT id, v FROM "+remote+" ORDER BY id", []string{"id", "v"}, []string{"INT4", "TEXT"},
			[][]any{{int64(2), "keep"}}))
	})
}
