package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDropIndexConcurrentlyEventTriggers(t *testing.T) {
	names := []string{"et_cdi_start", "et_cdi_drop", "et_cdi_end", "et_cdi_end_fail"}
	eventTriggerScenario(t, names, func(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn) {
		var notices []fixture.Diagnostic
		_, c, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
		exec := func(q string, n int64) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, c, rec, fixture.Exec(q, n))
		}
		observe := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, observer, b.Recorder, s)
		}
		command := func(s fixture.Step, want ...fixture.Diagnostic) {
			t.Helper()
			notices = nil
			fixture.RunStep(t, p.Ctx, c, rec, s)
			fixture.RegtypeAssertNotices(t, notices, want)
		}
		callback := func(name, body string) {
			t.Helper()
			exec("CREATE OR REPLACE FUNCTION "+name+"() RETURNS event_trigger LANGUAGE plpgsql AS $$"+body+"$$", 0)
		}
		install := func(name, event string) {
			t.Helper()
			eventTriggerCreate(t, p, b, c, name, event, "'DROP INDEX'", name)
		}

		exec("CREATE TABLE public.et_cdi_heap(n integer)", 0)
		exec("INSERT INTO public.et_cdi_heap VALUES (7)", 1)
		exec("CREATE INDEX et_cdi_idx ON public.et_cdi_heap(n)", 0)
		exec("CREATE TABLE public.et_cdi_audit(phase text,tag text)", 0)
		exec(`CREATE TABLE public.et_cdi_dropped(
			classid oid,objid oid,objsubid integer,original boolean,normal boolean,is_temporary boolean,
			object_type text,schema_name text,object_name text,object_identity text,address_names text[],address_args text[])`, 0)

		var heapOID, indexOID int64
		if err := observer.QueryRowContext(p.Ctx, `SELECT 'public.et_cdi_heap'::regclass::bigint,'public.et_cdi_idx'::regclass::bigint`).Scan(&heapOID, &indexOID); err != nil {
			t.Fatal(err)
		}
		if heapOID <= 0 || indexOID <= 0 || heapOID == indexOID {
			t.Fatalf("invalid heap and index OIDs: %d, %d", heapOID, indexOID)
		}
		indexState := func(healthy bool) {
			t.Helper()
			observe(fixture.Select(`SELECT i.indexrelid::bigint AS index_oid,i.indrelid::bigint AS heap_oid,i.indisvalid,i.indisready,i.indislive
				FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
				WHERE c.relnamespace='public'::regnamespace AND c.relname='et_cdi_idx'`,
				[]string{"index_oid", "heap_oid", "indisvalid", "indisready", "indislive"}, []string{"INT8", "INT8", "BOOL", "BOOL", "BOOL"},
				[][]any{{indexOID, heapOID, healthy, healthy, healthy}}))
			observe(fixture.Select(`SELECT objsubid,refobjsubid,deptype FROM pg_depend
				WHERE classid='pg_class'::regclass AND objid=$1::oid AND refclassid='pg_class'::regclass AND refobjid=$2::oid`,
				[]string{"objsubid", "refobjsubid", "deptype"}, []string{"INT4", "INT4", "CHAR"}, [][]any{{int64(0), int64(1), "a"}}, indexOID, heapOID))
		}
		audit := func(rows ...[]any) {
			t.Helper()
			observe(fixture.Select("SELECT phase,tag FROM public.et_cdi_audit ORDER BY phase,tag", []string{"phase", "tag"}, []string{"TEXT", "TEXT"}, rows))
		}
		dropped := func(rows ...[]any) {
			t.Helper()
			observe(fixture.Select("SELECT * FROM public.et_cdi_dropped", droppedColumns, droppedTypes, rows))
		}
		indexState(true)

		const drop = "DROP INDEX CONCURRENTLY public.et_cdi_idx"
		callback("et_cdi_start", "BEGIN RAISE EXCEPTION 'concurrent drop rejected at start'; END")
		install("et_cdi_start", "ddl_command_start")
		// The start callback runs before DROP's CASCADE refusal.
		command(fixture.ErrorDiagnostic(drop+" CASCADE", eventTriggerFailure("et_cdi_start", "concurrent drop rejected at start")))

		callback("et_cdi_start", `BEGIN INSERT INTO public.et_cdi_audit VALUES(TG_EVENT,TG_TAG); RAISE NOTICE '%:%:wrote audit',TG_EVENT,TG_TAG; END`)
		command(fixture.ErrorDiagnostic(drop, eventTriggerDiagnostic("0A000", "DROP INDEX CONCURRENTLY must be first action in transaction")),
			eventTriggerNotice("et_cdi_start", "ddl_command_start:DROP INDEX:wrote audit"))
		audit()
		indexState(true)

		callback("et_cdi_start", `DECLARE n integer; BEGIN SELECT count(*) INTO n FROM public.et_cdi_heap; RAISE NOTICE '%:%:% heap rows',TG_EVENT,TG_TAG,n; END`)
		start := eventTriggerNotice("et_cdi_start", "ddl_command_start:DROP INDEX:1 heap rows")
		exec("CREATE INDEX et_cdi_readonly_idx ON public.et_cdi_heap(n)", 0)
		command(fixture.Exec("DROP INDEX CONCURRENTLY public.et_cdi_readonly_idx", 0), start)
		observe(eventTriggerCount(`SELECT count(*) AS n FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='et_cdi_readonly_idx'`, 0))

		callback("et_cdi_drop", `DECLARE n integer; remaining integer; BEGIN `+
			`INSERT INTO public.et_cdi_dropped SELECT d.* FROM pg_event_trigger_dropped_objects() d; `+
			`SELECT count(*) INTO n FROM public.et_cdi_dropped WHERE original AND object_identity='public.et_cdi_idx'; `+
			`SELECT count(*) INTO remaining FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='et_cdi_idx'; `+
			`RAISE NOTICE '%:%:% original, % remaining',TG_EVENT,TG_TAG,n,remaining; END`)
		callback("et_cdi_end", `BEGIN INSERT INTO public.et_cdi_audit VALUES(TG_EVENT,TG_TAG); RAISE NOTICE '%:%',TG_EVENT,TG_TAG; END`)
		callback("et_cdi_end_fail", `BEGIN INSERT INTO public.et_cdi_audit VALUES('failing end',TG_TAG); RAISE EXCEPTION 'concurrent drop rejected at end'; END`)
		install("et_cdi_drop", "sql_drop")
		install("et_cdi_end", "ddl_command_end")
		install("et_cdi_end_fail", "ddl_command_end")
		sqlDrop := eventTriggerNotice("et_cdi_drop", "sql_drop:DROP INDEX:1 original, 0 remaining")
		end := eventTriggerNotice("et_cdi_end", "ddl_command_end:DROP INDEX")

		// Notices are not rolled back: the exact order and multiplicity rule out
		// callbacks at either flag commit. The final catalog and audit writes abort.
		command(fixture.ErrorDiagnostic(drop, eventTriggerFailure("et_cdi_end_fail", "concurrent drop rejected at end")), start, sqlDrop, end)
		audit()
		dropped()
		indexState(false)

		exec("ALTER EVENT TRIGGER et_cdi_end_fail DISABLE", 0)
		command(fixture.Exec(drop, 0), start, sqlDrop, end)
		record := droppedRecord{class: 1259, oid: indexOID, original: true, kind: "index", schema: "public", name: "et_cdi_idx",
			identity: "public.et_cdi_idx", names: []string{"public", "et_cdi_idx"}}
		dropped(record.row(b.PG))
		audit([]any{"ddl_command_end", "DROP INDEX"})
		for _, q := range []string{
			"SELECT count(*) AS n FROM pg_class WHERE oid=$1::oid",
			"SELECT count(*) AS n FROM pg_index WHERE indexrelid=$1::oid",
			"SELECT count(*) AS n FROM pg_depend WHERE classid='pg_class'::regclass AND objid=$1::oid",
		} {
			s := eventTriggerCount(q, 0)
			s.Args = []any{indexOID}
			observe(s)
		}
		observe(fixture.Select("SELECT n FROM public.et_cdi_heap", []string{"n"}, []string{"INT4"}, [][]any{{int64(7)}}))
	})
}
