package reference_test

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePostgresFDWImportScanSmoke(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pf_import_owner_direct", "pf_import_owner_prepared"})
	p, provider := postgresFDWPhysicalScenario(t)
	const source = `"pf source ""quoted"."data table"`
	const originalLabel = "pf_import_before_dump"
	const currentLabel = "pf_import_after_dump"
	setRemoteLabel := func(label string) string {
		return `UPDATE ` + source + ` SET remote_label=` + fileFDWLiteral(label) + ` WHERE "Remote ID"=1`
	}
	fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, fixture.Exec(`ALTER TABLE `+source+` ALTER COLUMN unused SET DEFAULT 17`, 0))
	fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, fixture.Exec(setRemoteLabel(originalLabel), 1))

	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		owner := "pf_import_owner_direct"
		if prepared {
			owner = "pf_import_owner_prepared"
		}
		postgresFDWPhysicalInstall(t, b, run)
		for _, q := range []string{
			// Reuse the stock server and mapping, not the helper's manual relations.
			`DROP FOREIGN TABLE pf_table,pf_identity`,
			`ALTER SERVER pf_server OPTIONS (ADD options '-c search_path=public -c TimeZone=Europe/Paris -c DateStyle=SQL,DMY -c IntervalStyle=iso_8601 -c extra_float_digits=0')`,
			`IMPORT FOREIGN SCHEMA "pf source ""quoted" LIMIT TO ("data table","identity") FROM SERVER pf_server INTO public OPTIONS (import_default 'on',import_not_null 'off')`,
			`ALTER FOREIGN TABLE "data table" RENAME TO pf_table`,
			`ALTER FOREIGN TABLE "identity" RENAME TO pf_identity`,
			`ALTER FOREIGN TABLE pf_table RENAME COLUMN "Remote ID" TO id`,
			`ALTER FOREIGN TABLE pf_table RENAME COLUMN remote_label TO label`,
			`ALTER FOREIGN TABLE pf_table OPTIONS (ADD fetch_size '1')`,
			`CREATE ROLE ` + owner,
			`GRANT USAGE ON FOREIGN SERVER pf_server TO ` + owner,
			`ALTER FOREIGN TABLE pf_table OWNER TO ` + owner,
			`CREATE TABLE pf_local(id integer,note text)`,
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO pf_local VALUES (1,'pf_import_local_sentinel'),(2,'two'),(3,'three'),(4,'local only')", 4))

		checkLocal := func() {
			run(fixture.Select("SELECT id,note FROM pf_local ORDER BY id", []string{"id", "note"}, []string{"INT4", "TEXT"},
				[][]any{{int64(1), "pf_import_local_sentinel"}, {int64(2), "two"}, {int64(3), "three"}, {int64(4), "local only"}}))
		}
		checkDefinitions := func() {
			run(fixture.Select(`SELECT attname,atttypid::regtype::text AS type,attnotnull,attfdwoptions
FROM pg_attribute WHERE attrelid='pf_table'::regclass AND attnum>0 AND NOT attisdropped ORDER BY attnum`,
				[]string{"attname", "type", "attnotnull", "attfdwoptions"}, []string{"NAME", "TEXT", "BOOL", "_TEXT"}, [][]any{
					{"label", "text", false, "{column_name=remote_label}"},
					{"unused", "integer", false, "{column_name=unused}"},
					{"id", "integer", false, `{"column_name=Remote ID"}`},
					{"flag", "boolean", false, "{column_name=flag}"},
					{"bytes", "bytea", false, "{column_name=bytes}"},
				}))
			run(fixture.Select(`SELECT a.attname,pg_get_expr(d.adbin,d.adrelid) AS expression
FROM pg_attrdef d JOIN pg_attribute a ON a.attrelid=d.adrelid AND a.attnum=d.adnum WHERE d.adrelid='pf_table'::regclass`,
				[]string{"attname", "expression"}, []string{"NAME", "TEXT"}, [][]any{{"unused", "17"}}))
			run(fixture.Select(`SELECT c.relname,c.relkind,ft.ftoptions,
       CASE WHEN r.rolname=current_user THEN 'session owner' ELSE r.rolname::text END AS owner
FROM pg_class c JOIN pg_foreign_table ft ON ft.ftrelid=c.oid JOIN pg_foreign_server s ON s.oid=ft.ftserver
JOIN pg_roles r ON r.oid=c.relowner
WHERE c.oid IN ('pf_table'::regclass,'pf_identity'::regclass) AND s.srvname='pf_server' ORDER BY c.relname`,
				[]string{"relname", "relkind", "ftoptions", "owner"}, []string{"NAME", "CHAR", "_TEXT", "TEXT"}, [][]any{
					{"pf_identity", "f", relationOptionsArray([]string{`schema_name=pf source "quoted`, "table_name=identity"}), "session owner"},
					{"pf_table", "f", relationOptionsArray([]string{`schema_name=pf source "quoted`, "table_name=data table", "fetch_size=1"}), owner},
				}))
			run(fixture.Select(`SELECT e.extversion,w.fdwhandler='postgres_fdw_handler()'::regprocedure AS handler,
       w.fdwvalidator='postgres_fdw_validator(text[],oid)'::regprocedure AS validator,
       w.fdwowner=e.extowner AND s.srvowner=w.fdwowner AS owner,
       m.umuser=s.srvowner AND m.umoptions[1]='user=stuntgres' AS owner_mapping
FROM pg_extension e JOIN pg_depend d ON d.refclassid=3079 AND d.refobjid=e.oid AND d.classid=2328 AND d.deptype='e'
JOIN pg_foreign_data_wrapper w ON w.oid=d.objid JOIN pg_foreign_server s ON s.srvfdw=w.oid
JOIN pg_user_mapping m ON m.umserver=s.oid
WHERE e.extname='postgres_fdw' AND w.fdwname='postgres_fdw' AND s.srvname='pf_server'`,
				[]string{"extversion", "handler", "validator", "owner", "owner_mapping"}, []string{"TEXT", "BOOL", "BOOL", "BOOL", "BOOL"},
				[][]any{{"1.2", true, true, true, true}}))
		}
		checkDefinitions()
		checkLocal()

		const readImported = "SELECT id,label,flag,bytes FROM pf_table ORDER BY id"
		columns, types := []string{"id", "label", "flag", "bytes"}, []string{"INT4", "TEXT", "BOOL", "BYTEA"}
		rowsWithLabel := func(label string) [][]any {
			return [][]any{{int64(1), label, true, "\x00\xff"}, {int64(2), nil, false, nil}, {int64(2), nil, false, nil}, {int64(3), "", nil, ""}}
		}
		fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, externalSQLProviderRows(true,
			`SELECT "Remote ID" AS id,remote_label AS label,flag,bytes FROM `+source+` ORDER BY "Remote ID"`, rowsWithLabel(originalLabel)))
		run(fixture.Select(readImported, columns, types, rowsWithLabel(originalLabel)))
		run(fixture.Select("SELECT path,zone,dates,intervals,digits FROM pf_identity",
			[]string{"path", "zone", "dates", "intervals", "digits"}, []string{"TEXT", "TEXT", "TEXT", "TEXT", "TEXT"},
			[][]any{{"pg_catalog", "GMT", "ISO, DMY", "postgres", "3"}}))

		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("SET LOCAL application_name TO 'pf_import_local'", 0))
		// Evaluating this row-dependent qualifier on the remote session would keep
		// id=3 instead of ids 1 and 2. The joined notes exist only locally.
		run(fixture.Select(`SELECT f.id,f.label,f.flag,f.bytes,l.note FROM pf_table f JOIN pf_local l ON l.id=f.id
WHERE current_setting('application_name')=CASE WHEN f.id=3 THEN 'pf_physical' ELSE 'pf_import_local' END ORDER BY f.id`,
			[]string{"id", "label", "flag", "bytes", "note"}, []string{"INT4", "TEXT", "BOOL", "BYTEA", "TEXT"},
			[][]any{{int64(1), originalLabel, true, "\x00\xff", "pf_import_local_sentinel"}, {int64(2), nil, false, nil, "two"}, {int64(2), nil, false, nil, "two"}}))
		run(fixture.Exec("COMMIT", 0))
		oldPID := postgresFDWPID(t, p, c)
		if b.PG {
			return // Dump/Restore has no PostgreSQL equivalent.
		}

		wires := provider.Snapshot()
		if len(wires) == 0 || wires[len(wires)-1].Info().BackendPID != oldPID {
			t.Fatal("imported view did not use the bound stock transport")
		}
		wire := wires[len(wires)-1]
		activity, opens := wire.Activity(), provider.OpenCalls()
		if activity.Closes != 0 {
			t.Fatalf("remote PID %d was not live before Dump: %+v", oldPID, activity)
		}
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if provider.OpenCalls() != opens || wire.Activity() != activity {
			t.Fatal("Dump used physical transport")
		}
		text := dump.String()
		const localInsert = `INSERT INTO "public"."pf_local" `
		for _, expected := range []string{
			"-- stuntgres-external-sql-v1 ", `CREATE FOREIGN TABLE "public"."pf_table"`, `CREATE FOREIGN TABLE "public"."pf_identity"`,
			`"column_name" E'Remote ID'`, `"table_name" E'data table'`, `"fetch_size" E'1'`, localInsert, "'pf_import_local_sentinel'",
		} {
			if !strings.Contains(text, expected) {
				t.Errorf("Dump omitted %q", expected)
			}
		}
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, "INSERT INTO ") && !strings.HasPrefix(line, localInsert) {
				t.Fatal("Dump serialized rows outside the local sentinel table")
			}
		}
		if strings.Contains(text, originalLabel) || strings.Contains(text, "DECLARE ") || strings.Contains(text, "IMPORT FOREIGN SCHEMA ") {
			t.Fatal("Dump serialized remote data or a live remote operation")
		}

		defer postgresFDWRemoteCleanup(t, p, c, setRemoteLabel(originalLabel))
		fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, fixture.Exec(setRemoteLabel(currentLabel), 1))
		run(fixture.Exec("UPDATE pf_local SET note='not in dump' WHERE id=1", 1))
		run(fixture.Exec("INSERT INTO pf_local VALUES (5,'post-dump row')", 1))
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		activity.Closes++
		if provider.OpenCalls() != opens || wire.Activity() != activity {
			t.Fatalf("Restore must only close the incumbent wire: opens=%d activity=%+v", provider.OpenCalls(), wire.Activity())
		}
		postgresFDWObserveGone(t, p, oldPID)
		checkDefinitions()
		checkLocal()
		if provider.OpenCalls() != opens {
			t.Fatal("restored metadata opened a transport before the first foreign SELECT")
		}

		run(fixture.Select(readImported, columns, types, rowsWithLabel(currentLabel)))
		newPID := postgresFDWPID(t, p, c)
		wires = provider.Snapshot()
		if newPID == oldPID || provider.OpenCalls() != opens+1 || wires[len(wires)-1].Info().BackendPID != newPID || wires[len(wires)-1].Info().ProviderVersion != fixture.ExternalSQLFixtureVersion {
			t.Fatalf("first restored scan did not use a fresh bound backend: old PID %d, new PID %d, opens %d", oldPID, newPID, provider.OpenCalls())
		}
		request := provider.LastRequestIdentity()
		if !request.MappingPresent || request.RoleOID == 0 || request.ServerOID == 0 || request.MappingOID == 0 {
			t.Fatal("restored scan lost mapping authority")
		}
		run(fixture.Select(`SELECT s.oid::bigint AS server,m.oid::bigint AS mapping,m.umuser::bigint AS actor
FROM pg_foreign_table ft JOIN pg_foreign_server s ON s.oid=ft.ftserver JOIN pg_user_mapping m ON m.umserver=s.oid
WHERE ft.ftrelid='pf_table'::regclass AND m.umuser=s.srvowner`,
			[]string{"server", "mapping", "actor"}, []string{"INT8", "INT8", "INT8"},
			[][]any{{int64(request.ServerOID), int64(request.MappingOID), int64(request.RoleOID)}}))
	})
}
