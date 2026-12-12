package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const temporalSavedLookup = "SELECT id FROM public.tg_saved WHERE iv <> $1::interval ORDER BY id"
const temporalSavedView = "SELECT id,dd,td FROM public.tg_saved_distance ORDER BY id"

func temporalSavedDistances(b fixture.Backend, values ...[]any) fixture.Step {
	return temporalDistSelect(b, temporalSavedView, []string{"id", "dd", "td"}, []string{"INT4", "INT4", "INTERVAL"}, values)
}

func temporalSavedPresentation(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) {
	t.Helper()
	classRoutes(t, p, b, conn, fixture.Select(`SELECT n.nspname,c.opcname,f.opfname,p.proname,p.prosrc,r.rolname
 FROM pg_index i
 JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=783 AND c.opcintype=1082
 JOIN pg_opfamily f ON f.oid=c.opcfamily
 JOIN pg_amop a ON a.amopfamily=f.oid AND a.amopstrategy=15 AND a.amoppurpose='o'
 JOIN pg_operator o ON o.oid=a.amopopr AND o.oprname='<->'
 JOIN pg_proc p ON p.oid=o.oprcode
 JOIN pg_namespace n ON n.oid=c.opcnamespace
 JOIN pg_roles r ON r.oid=c.opcowner
 WHERE i.indexrelid='public.tg_saved_i'::regclass AND i.indisvalid AND i.indisready`,
		[]string{"nspname", "opcname", "opfname", "proname", "prosrc", "rolname"},
		[]string{"NAME", "NAME", "NAME", "NAME", "TEXT", "NAME"},
		[][]any{{"tg_controls", "saved_date_ops", "saved_date_family", "saved_date_dist", "date_dist", "tg_controls_owner"}}))
	classRoutes(t, p, b, conn, fixture.Select(`SELECT c.opcname,p.proname,p.prosrc,r.rolname
 FROM pg_opclass c
 JOIN pg_amop a ON a.amopfamily=c.opcfamily AND a.amopstrategy=15 AND a.amoppurpose='o'
 JOIN pg_operator o ON o.oid=a.amopopr AND o.oprname='<->'
 JOIN pg_proc p ON p.oid=o.oprcode
 JOIN pg_roles r ON r.oid=c.opcowner
 WHERE c.opcnamespace='tg_controls'::regnamespace AND c.opcmethod=783 AND c.opcintype=1114`,
		[]string{"opcname", "proname", "prosrc", "rolname"},
		[]string{"NAME", "NAME", "TEXT", "NAME"},
		[][]any{{"saved_ts_ops", "saved_ts_dist", "ts_dist", "tg_controls_owner"}}))
	classRoutes(t, p, b, conn, fixture.Select(`SELECT k.typname,k.typlen FROM pg_opclass c JOIN pg_type k ON k.oid=c.opckeytype
 WHERE c.opcnamespace='tg_controls'::regnamespace AND c.opcmethod=783 AND c.opcname='gist_interval_ops'`,
		[]string{"typname", "typlen"}, []string{"NAME", "INT2"}, [][]any{{"gbtreekey32", int64(32)}}))
	// Optional support 11 dropped on gist_timetz_ops must remain absent.
	classRoutes(t, p, b, conn, amCount(`SELECT count(*) FROM pg_amproc a JOIN pg_opclass c ON c.opcfamily=a.amprocfamily
 WHERE c.opcnamespace='tg_controls'::regnamespace AND c.opcmethod=783 AND c.opcname='gist_timetz_ops' AND a.amprocnum=11`, 0))
	classRoutes(t, p, b, conn, temporalDistSelect(b,
		`SELECT tg_controls.saved_date_dist('2026-01-10'::date,'2026-01-01'::date) AS dd,tg_controls.saved_ts_dist('2026-01-02 00:00:00'::timestamp,'2026-01-01 00:00:00'::timestamp) AS td`,
		[]string{"dd", "td"}, []string{"INT4", "INTERVAL"}, [][]any{{int64(9), "1 day"}}))
}

func temporalSavedMutate(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Prepared(fixture.Exec(
		"INSERT INTO public.tg_saved VALUES($1,$2::date,$3::time,$4::timetz,$5::timestamp,$6::timestamptz,$7::interval)", 1,
		5, "2026-01-10", "15:00:00", "15:00:00+00", "2026-01-05 00:00:00", "2026-01-05 00:00:00+00", "5 days")))
	classRoutes(t, p, b, conn, fixture.ErrorDiagnostic(
		"INSERT INTO public.tg_saved VALUES(6,'2026-01-10','15:00:00','15:00:00+00','2026-01-06 00:00:00','2026-01-06 00:00:00+00','6 days')",
		fixture.ExclusionReferenceConflict("tg_saved", "tg_saved_excl", "d, ts", "2026-01-10, 2026-01-06 00:00:00", "2026-01-10, 2026-01-05 00:00:00")))
	run(fixture.Prepared(fixture.Exec("UPDATE public.tg_saved SET d=$1::date,iv=$2::interval WHERE id=1", 1, "2026-01-04", "3 days")))
	classRoutes(t, p, b, conn, ginIDs(temporalSavedLookup, []int64{1, 5}, "2 days"))
	classRoutes(t, p, b, conn, temporalSavedDistances(b,
		[]any{int64(1), int64(3), "1 day"},
		[]any{int64(2), int64(2), "2 days"},
		[]any{int64(3), nil, nil},
		[]any{int64(4), int64(2), "2 days"},
		[]any{int64(5), int64(9), "4 days"}))
}

func TestReferenceBtreeGiSTTemporalControls(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"tg_controls_owner"})
	fixture.SchemaReferenceCleanup(t, "tg_controls")
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("SET TimeZone='UTC'", 0))
		for _, q := range []string{
			"CREATE EXTENSION btree_gist VERSION '1.8'",
			`CREATE TABLE public.tg_saved(id integer NOT NULL,d date,tm time,tz timetz,ts timestamp,tstz timestamptz,iv interval,
 CONSTRAINT tg_saved_excl EXCLUDE USING gist(d WITH =,ts WITH <>))`,
			`CREATE INDEX tg_saved_i ON public.tg_saved USING gist
 (d public.gist_date_ops,tm public.gist_time_ops,tz public.gist_timetz_ops,ts public.gist_timestamp_ops,tstz public.gist_timestamptz_ops,iv public.gist_interval_ops)`,
			`CREATE VIEW public.tg_saved_distance AS
 SELECT id,d OPERATOR(public.<->) DATE '2026-01-01' AS dd,ts OPERATOR(public.<->) TIMESTAMP '2026-01-01 00:00:00' AS td FROM public.tg_saved`,
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Prepared(fixture.Exec(`INSERT INTO public.tg_saved VALUES
 (1,'2025-12-30','08:00:00','08:00:00+00','2026-01-02 00:00:00','2026-01-02 00:00:00+00','1 day'),
 (2,'2026-01-03','12:00:00','12:00:00+00','2026-01-03 00:00:00','2026-01-03 00:00:00+00','2 days'),
 (3,NULL,NULL,NULL,NULL,NULL,NULL),
 (4,'2026-01-03','12:00:00','12:00:00+00','2026-01-03 00:00:00','2026-01-03 00:00:00+00','2 days')`, 4)))
		held := classHeld(t, p, conn, temporalSavedLookup)
		initial := temporalSavedDistances(b,
			[]any{int64(1), int64(2), "1 day"},
			[]any{int64(2), int64(2), "2 days"},
			[]any{int64(3), nil, nil},
			[]any{int64(4), int64(2), "2 days"})
		lookup := ginIDs(temporalSavedLookup, []int64{1}, "2 days")
		classRoutes(t, p, b, conn, initial)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)

		for _, q := range []string{
			"CREATE SCHEMA tg_controls",
			"CREATE ROLE tg_controls_owner",
			"GRANT USAGE,CREATE ON SCHEMA tg_controls TO tg_controls_owner",
			"ALTER EXTENSION btree_gist SET SCHEMA tg_controls",
			"ALTER OPERATOR CLASS tg_controls.gist_date_ops USING gist RENAME TO saved_date_ops",
			"ALTER OPERATOR FAMILY tg_controls.gist_date_ops USING gist RENAME TO saved_date_family",
			"ALTER FUNCTION tg_controls.date_dist(date,date) RENAME TO saved_date_dist",
			"ALTER OPERATOR CLASS tg_controls.gist_timestamp_ops USING gist RENAME TO saved_ts_ops",
			"ALTER FUNCTION tg_controls.ts_dist(timestamp,timestamp) RENAME TO saved_ts_dist",
			"ALTER OPERATOR CLASS tg_controls.saved_date_ops USING gist OWNER TO tg_controls_owner",
			"ALTER OPERATOR FAMILY tg_controls.saved_date_family USING gist OWNER TO tg_controls_owner",
			"ALTER FUNCTION tg_controls.saved_date_dist(date,date) OWNER TO tg_controls_owner",
			"ALTER OPERATOR CLASS tg_controls.saved_ts_ops USING gist OWNER TO tg_controls_owner",
			"ALTER FUNCTION tg_controls.saved_ts_dist(timestamp,timestamp) OWNER TO tg_controls_owner",
			"ALTER OPERATOR FAMILY tg_controls.gist_timetz_ops USING gist DROP FUNCTION 11 (timetz, timetz)",
		} {
			run(fixture.Exec(q, 0))
		}
		temporalSavedPresentation(t, p, b, conn)
		classRoutes(t, p, b, conn, initial)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)

		var old *sql.Rows
		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			emitted = dump.Bytes()
			if len(emitted) == 0 {
				t.Fatal("empty native temporal btree_gist Dump")
			}
			unchanged := func() {
				t.Helper()
				var after bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &after); err != nil {
					t.Fatalf("native temporal image dump failed: %v", err)
				}
				if !bytes.Equal(emitted, after.Bytes()) {
					wantLines := strings.Split(string(emitted), "\n")
					gotLines := strings.Split(after.String(), "\n")
					for i := 0; i < len(wantLines) || i < len(gotLines); i++ {
						var w, g string
						if i < len(wantLines) {
							w = wantLines[i]
						}
						if i < len(gotLines) {
							g = gotLines[i]
						}
						if w != g {
							t.Fatalf("native temporal image changed at line %d:\nwant: %q\ngot:  %q", i+1, w, g)
						}
					}
					t.Fatal("native temporal image changed")
				}
			}

			var err error
			old, err = b.DB.QueryContext(p.Ctx, initial.Query)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()

			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			run(amCount("SELECT count(*) FROM pg_extension WHERE extname='btree_gist'", 0))
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}

			foreign := fixture.NewFixture(t, false, true)
			target := foreign.Backends()[0]
			targetConn, targetRun := classConn(t, foreign, target)
			targetRun(fixture.Exec("SET TimeZone='UTC'", 0))
			targetRun(fixture.Exec("CREATE ROLE tg_controls_owner", 0))
			if err := stuntgres.Restore(foreign.Ctx, foreign.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal("independent native temporal replay", err)
			}
			temporalSavedPresentation(t, foreign, target, targetConn)
			classRoutes(t, foreign, target, targetConn, initial)
			classRoutes(t, foreign, target, targetConn, lookup)
			temporalSavedMutate(t, foreign, target, targetConn, targetRun)
			unchanged()

			bad := string(emitted) + "\nCREATE INDEX tg_saved_bad ON public.tg_saved USING gist(d tg_controls.saved_date_ops,iv tg_controls.saved_date_ops);"
			d := fixture.ControlsReferenceDiagnostic("42804", `operator class "tg_controls.saved_date_ops" does not accept data type interval`)
			fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad)), &d)
			unchanged()

			wantHostError := func(err, target error) {
				t.Helper()
				var sqlState interface{ SQLState() string }
				if !errors.Is(err, target) || errors.As(err, &sqlState) {
					t.Fatalf("Restore error %v, want ordinary %v", err, target)
				}
				unchanged()
			}
			ctx, cancel := context.WithCancel(p.Ctx)
			err = stuntgres.Restore(ctx, p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel})
			cancel()
			wantHostError(err, context.Canceled)
			wantHostError(stuntgres.Restore(p.Ctx, p.Native, fixture.CatalogControlFailingReader{Err: io.ErrUnexpectedEOF}), io.ErrUnexpectedEOF)
		} else if len(emitted) != 0 {
			run(fixture.Exec("DROP TABLE public.tg_saved CASCADE", 0))
			run(fixture.Exec("DROP SCHEMA tg_controls CASCADE", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual temporal btree_gist Dump: %v\n%s", err, emitted)
			}
		}
		temporalSavedPresentation(t, p, b, conn)
		classRoutes(t, p, b, conn, initial)
		classRoutes(t, p, b, conn, lookup)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)
		temporalSavedMutate(t, p, b, conn, run)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(temporalSavedLookup, []int64{1, 5}, "2 days"))
		if old != nil {
			fixture.DeleteReferenceConsume(t, false, old, nil, initial)
		}
	})
}
