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

const networkSavedLookup = "SELECT id FROM public.ng_saved WHERE o <> $1::oid ORDER BY id"
const networkSavedView = "SELECT id,d FROM public.ng_saved_distance ORDER BY id"

func networkSavedDistances(b fixture.Backend, values ...[]any) fixture.Step {
	return oidSelect(b, networkSavedView, []string{"id", "d"}, []string{"INT4", "OID"}, values)
}

func networkSavedPresentation(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) {
	t.Helper()
	classRoutes(t, p, b, conn, fixture.Select(`SELECT n.nspname,c.opcname,f.opfname,p.proname,p.prosrc,r.rolname
 FROM pg_index i
 JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=783 AND c.opcintype=26
 JOIN pg_opfamily f ON f.oid=c.opcfamily
 JOIN pg_amop a ON a.amopfamily=f.oid AND a.amopstrategy=15 AND a.amoppurpose='o'
 JOIN pg_operator o ON o.oid=a.amopopr AND o.oprname='<->'
 JOIN pg_proc p ON p.oid=o.oprcode
 JOIN pg_namespace n ON n.oid=c.opcnamespace
 JOIN pg_roles r ON r.oid=c.opcowner
 WHERE i.indexrelid='public.ng_saved_i'::regclass AND i.indisvalid AND i.indisready`,
		[]string{"nspname", "opcname", "opfname", "proname", "prosrc", "rolname"},
		[]string{"NAME", "NAME", "NAME", "NAME", "TEXT", "NAME"},
		[][]any{{"ng_controls", "saved_oid_ops", "saved_oid_family", "saved_oid_dist", "oid_dist", "ng_controls_owner"}}))
	classRoutes(t, p, b, conn, fixture.Select(`SELECT c.opcname,r.rolname,k.typname,k.typlen
 FROM pg_opclass c JOIN pg_roles r ON r.oid=c.opcowner JOIN pg_type k ON k.oid=c.opckeytype
 WHERE c.opcnamespace='ng_controls'::regnamespace AND c.opcmethod=783 AND c.opcintype=2950`,
		[]string{"opcname", "rolname", "typname", "typlen"}, []string{"NAME", "NAME", "NAME", "INT2"},
		[][]any{{"saved_uuid_ops", "ng_controls_owner", "gbtreekey32", int64(32)}}))
	// Optional support 11 dropped on gist_macaddr_ops and gist_cidr_ops must remain absent.
	classRoutes(t, p, b, conn, amCount(`SELECT count(*) FROM pg_amproc a JOIN pg_opclass c ON c.opcfamily=a.amprocfamily
 WHERE c.opcnamespace='ng_controls'::regnamespace AND c.opcmethod=783 AND c.opcname IN ('gist_macaddr_ops','gist_cidr_ops') AND a.amprocnum=11`, 0))
	classRoutes(t, p, b, conn, oidSelect(b, `SELECT ng_controls.saved_oid_dist(10::oid,3::oid) AS d`,
		[]string{"d"}, []string{"OID"}, [][]any{{int64(7)}}))
}

func networkSavedMutate(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	const u1 = "11111111-2222-3333-4444-555555555555"
	const u2 = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	run(fixture.Prepared(fixture.Exec("INSERT INTO public.ng_saved VALUES($1,$2::oid,$3::inet,$4::cidr,$5::macaddr,$6::macaddr8,$7::uuid)", 1,
		5, "500", "192.168.1.1/24", "192.168.1.0/24", "ff:ff:ff:ff:ff:ff", "ff:ff:ff:ff:ff:ff:ff:ff", u1)))
	classRoutes(t, p, b, conn, fixture.ErrorDiagnostic("INSERT INTO public.ng_saved VALUES(6,500,'10.0.0.1/24','10.0.0.0/24','00:00:00:00:00:00','00:00:00:00:00:00:00:00','"+u2+"')",
		fixture.ExclusionReferenceConflict("ng_saved", "ng_saved_excl", "o, u", "500, "+u2, "500, "+u1)))
	run(fixture.Prepared(fixture.Exec("UPDATE public.ng_saved SET o=$1::oid WHERE id=1", 1, "250")))
	classRoutes(t, p, b, conn, ginIDs(networkSavedLookup, []int64{1, 5}, "200"))
	classRoutes(t, p, b, conn, networkSavedDistances(b,
		[]any{int64(1), int64(150)}, []any{int64(2), int64(100)}, []any{int64(3), nil}, []any{int64(4), int64(100)}, []any{int64(5), int64(400)}))
}

func TestReferenceBtreeGiSTNetworkControls(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"ng_controls_owner"})
	fixture.SchemaReferenceCleanup(t, "ng_controls")
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		const u1 = "11111111-2222-3333-4444-555555555555"
		const u2 = "ffffffff-ffff-ffff-ffff-ffffffffffff"
		for _, q := range []string{
			"CREATE EXTENSION btree_gist VERSION '1.8'",
			"CREATE TABLE public.ng_saved(id integer NOT NULL,o oid,n inet,c cidr,m macaddr,m8 macaddr8,u uuid,CONSTRAINT ng_saved_excl EXCLUDE USING gist(o WITH =,u WITH <>))",
			"CREATE INDEX ng_saved_i ON public.ng_saved USING gist(o public.gist_oid_ops,n public.gist_inet_ops,c public.gist_cidr_ops,m public.gist_macaddr_ops,m8 public.gist_macaddr8_ops,u public.gist_uuid_ops)",
			"CREATE INDEX ng_saved_cidr_inet ON public.ng_saved USING gist(c public.gist_inet_ops)",
			"CREATE VIEW public.ng_saved_distance AS SELECT id,o OPERATOR(public.<->) CAST(100 AS oid) AS d FROM public.ng_saved",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Prepared(fixture.Exec(`INSERT INTO public.ng_saved VALUES
 (1,0,'0.0.0.0/0','0.0.0.0/0','00:00:00:00:00:00','00:00:00:00:00:00:00:00','`+u2+`'),
 (2,200,'10.0.0.1/24','10.0.0.0/24','08:00:2b:01:02:03','08:00:2b:ff:fe:01:02:03','`+u1+`'),
 (3,NULL,NULL,NULL,NULL,NULL,NULL),
 (4,200,'10.0.0.1/24','10.0.0.0/24','08:00:2b:01:02:03','08:00:2b:ff:fe:01:02:03','`+u1+`')`, 4)))
		held := classHeld(t, p, conn, networkSavedLookup)
		initial := networkSavedDistances(b, []any{int64(1), int64(100)}, []any{int64(2), int64(100)}, []any{int64(3), nil}, []any{int64(4), int64(100)})
		lookup := ginIDs(networkSavedLookup, []int64{1}, "200")
		classRoutes(t, p, b, conn, initial)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)

		for _, q := range []string{
			"CREATE SCHEMA ng_controls",
			"CREATE ROLE ng_controls_owner",
			"GRANT USAGE,CREATE ON SCHEMA ng_controls TO ng_controls_owner",
			"ALTER EXTENSION btree_gist SET SCHEMA ng_controls",
			"ALTER OPERATOR CLASS ng_controls.gist_oid_ops USING gist RENAME TO saved_oid_ops",
			"ALTER OPERATOR FAMILY ng_controls.gist_oid_ops USING gist RENAME TO saved_oid_family",
			"ALTER FUNCTION ng_controls.oid_dist(oid,oid) RENAME TO saved_oid_dist",
			"ALTER OPERATOR CLASS ng_controls.gist_uuid_ops USING gist RENAME TO saved_uuid_ops",
			"ALTER OPERATOR CLASS ng_controls.saved_oid_ops USING gist OWNER TO ng_controls_owner",
			"ALTER OPERATOR FAMILY ng_controls.saved_oid_family USING gist OWNER TO ng_controls_owner",
			"ALTER FUNCTION ng_controls.saved_oid_dist(oid,oid) OWNER TO ng_controls_owner",
			"ALTER OPERATOR CLASS ng_controls.saved_uuid_ops USING gist OWNER TO ng_controls_owner",
			"ALTER OPERATOR FAMILY ng_controls.gist_macaddr_ops USING gist DROP FUNCTION 11 (macaddr, macaddr)",
			"ALTER OPERATOR FAMILY ng_controls.gist_cidr_ops USING gist DROP FUNCTION 11 (cidr, cidr)",
		} {
			run(fixture.Exec(q, 0))
		}
		networkSavedPresentation(t, p, b, conn)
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
				t.Fatal("empty native network btree_gist Dump")
			}
			unchanged := func() {
				t.Helper()
				var after bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &after); err != nil {
					t.Fatalf("native network image dump failed: %v", err)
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
							t.Fatalf("native network image changed at line %d:\nwant: %q\ngot:  %q", i+1, w, g)
						}
					}
					t.Fatal("native network image changed")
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
			targetRun(fixture.Exec("CREATE ROLE ng_controls_owner", 0))
			if err := stuntgres.Restore(foreign.Ctx, foreign.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal("independent native network replay", err)
			}
			networkSavedPresentation(t, foreign, target, targetConn)
			classRoutes(t, foreign, target, targetConn, initial)
			classRoutes(t, foreign, target, targetConn, lookup)
			networkSavedMutate(t, foreign, target, targetConn, targetRun)
			unchanged()

			bad := string(emitted) + "\nCREATE INDEX ng_saved_bad ON public.ng_saved USING gist(o ng_controls.saved_oid_ops,n ng_controls.gist_cidr_ops);"
			d := fixture.ControlsReferenceDiagnostic("42804", `operator class "ng_controls.gist_cidr_ops" does not accept data type inet`)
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
			run(fixture.Exec("DROP TABLE public.ng_saved CASCADE", 0))
			run(fixture.Exec("DROP SCHEMA ng_controls CASCADE", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual network btree_gist Dump: %v\n%s", err, emitted)
			}
		}
		networkSavedPresentation(t, p, b, conn)
		classRoutes(t, p, b, conn, initial)
		classRoutes(t, p, b, conn, lookup)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)
		networkSavedMutate(t, p, b, conn, run)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(networkSavedLookup, []int64{1, 5}, "200"))
		if old != nil {
			fixture.DeleteReferenceConsume(t, false, old, nil, initial)
		}
	})
}
