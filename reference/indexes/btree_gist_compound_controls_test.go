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

const compoundSavedLookup = "SELECT id FROM public.cg_saved WHERE m <> $1::money ORDER BY id"
const compoundSavedView = "SELECT id,d FROM public.cg_saved_distance ORDER BY id"

func compoundSavedDistances(b fixture.Backend, values ...[]any) fixture.Step {
	return moneySelect(b, compoundSavedView, []string{"id", "d"}, []string{"INT4", "MONEY"}, values)
}

func compoundSavedPresentation(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) {
	t.Helper()
	classRoutes(t, p, b, conn, fixture.Select(`SELECT n.nspname,c.opcname,f.opfname,p.proname,p.prosrc,r.rolname
 FROM pg_index i
 JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=783 AND c.opcintype=790
 JOIN pg_opfamily f ON f.oid=c.opcfamily
 JOIN pg_amop a ON a.amopfamily=f.oid AND a.amopstrategy=15 AND a.amoppurpose='o'
 JOIN pg_operator o ON o.oid=a.amopopr AND o.oprname='<->'
 JOIN pg_proc p ON p.oid=o.oprcode
 JOIN pg_namespace n ON n.oid=c.opcnamespace
 JOIN pg_roles r ON r.oid=c.opcowner
 WHERE i.indexrelid='public.cg_saved_i'::regclass AND i.indisvalid AND i.indisready`,
		[]string{"nspname", "opcname", "opfname", "proname", "prosrc", "rolname"},
		[]string{"NAME", "NAME", "NAME", "NAME", "TEXT", "NAME"},
		[][]any{{"cg_controls", "saved_cash_ops", "saved_cash_family", "saved_cash_dist", "cash_dist", "cg_controls_owner"}}))
	classRoutes(t, p, b, conn, fixture.Select(`SELECT c.opcname,r.rolname FROM pg_opclass c JOIN pg_roles r ON r.oid=c.opcowner
 WHERE c.opcnamespace='cg_controls'::regnamespace AND c.opcmethod=783 AND c.opcintype=3500`,
		[]string{"opcname", "rolname"}, []string{"NAME", "NAME"}, [][]any{{"saved_enum_ops", "cg_controls_owner"}}))
	// Optional support 11 dropped on gist_vbit_ops must remain absent.
	classRoutes(t, p, b, conn, amCount(`SELECT count(*) FROM pg_amproc a JOIN pg_opclass c ON c.opcfamily=a.amprocfamily
 WHERE c.opcnamespace='cg_controls'::regnamespace AND c.opcmethod=783 AND c.opcname='gist_vbit_ops' AND a.amprocnum=11`, 0))
	classRoutes(t, p, b, conn, moneySelect(b, `SELECT cg_controls.saved_cash_dist('7.25'::money,'2.00'::money) AS d`,
		[]string{"d"}, []string{"MONEY"}, [][]any{{"$5.25"}}))
}

func compoundSavedMutate(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Prepared(fixture.Exec("INSERT INTO public.cg_saved VALUES($1,$2::money,$3::bit(3),$4::varbit,$5::public.cg_ctrl_enum)", 1, 5, "9.00", "111", "10", "a")))
	classRoutes(t, p, b, conn, fixture.ErrorDiagnostic("INSERT INTO public.cg_saved VALUES(6,'9.00','000','0','z')",
		fixture.ExclusionReferenceConflict("cg_saved", "cg_saved_excl", "m, e", "$9.00, z", "$9.00, a")))
	run(fixture.Prepared(fixture.Exec("UPDATE public.cg_saved SET m=$1::money WHERE id=1", 1, "-3.00")))
	classRoutes(t, p, b, conn, ginIDs(compoundSavedLookup, []int64{1, 5}, "2.00"))
	classRoutes(t, p, b, conn, compoundSavedDistances(b,
		[]any{int64(1), "$3.00"}, []any{int64(2), "$2.00"}, []any{int64(3), nil}, []any{int64(4), "$2.00"}, []any{int64(5), "$9.00"}))
}

func TestReferenceBtreeGiSTCompoundControls(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"cg_controls_owner"})
	fixture.SchemaReferenceCleanup(t, "cg_controls")
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("SET lc_monetary='C'", 0))
		for _, q := range []string{
			"CREATE EXTENSION btree_gist VERSION '1.8'",
			"CREATE TYPE public.cg_ctrl_enum AS ENUM('z','a','m')",
			"CREATE TABLE public.cg_saved(id integer NOT NULL,m money,b bit(3),v varbit,e public.cg_ctrl_enum,CONSTRAINT cg_saved_excl EXCLUDE USING gist(m WITH =,e WITH <>))",
			"CREATE INDEX cg_saved_i ON public.cg_saved USING gist(m public.gist_cash_ops,b public.gist_bit_ops,v public.gist_vbit_ops,e public.gist_enum_ops)",
			"CREATE VIEW public.cg_saved_distance AS SELECT id,m OPERATOR(public.<->) CAST(0.00 AS money) AS d FROM public.cg_saved",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Prepared(fixture.Exec("INSERT INTO public.cg_saved VALUES(1,'-2.00','000','','z'),(2,'2.00','100','01','a'),(3,NULL,NULL,NULL,NULL),(4,'2.00','100','01','a')", 4)))
		held := classHeld(t, p, conn, compoundSavedLookup)
		initial := compoundSavedDistances(b, []any{int64(1), "$2.00"}, []any{int64(2), "$2.00"}, []any{int64(3), nil}, []any{int64(4), "$2.00"})
		lookup := ginIDs(compoundSavedLookup, []int64{1}, "2.00")
		classRoutes(t, p, b, conn, initial)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)

		for _, q := range []string{
			"CREATE SCHEMA cg_controls",
			"CREATE ROLE cg_controls_owner",
			"GRANT USAGE,CREATE ON SCHEMA cg_controls TO cg_controls_owner",
			"ALTER EXTENSION btree_gist SET SCHEMA cg_controls",
			"ALTER OPERATOR CLASS cg_controls.gist_cash_ops USING gist RENAME TO saved_cash_ops",
			"ALTER OPERATOR FAMILY cg_controls.gist_cash_ops USING gist RENAME TO saved_cash_family",
			"ALTER FUNCTION cg_controls.cash_dist(money,money) RENAME TO saved_cash_dist",
			"ALTER OPERATOR CLASS cg_controls.gist_enum_ops USING gist RENAME TO saved_enum_ops",
			"ALTER OPERATOR CLASS cg_controls.saved_cash_ops USING gist OWNER TO cg_controls_owner",
			"ALTER OPERATOR FAMILY cg_controls.saved_cash_family USING gist OWNER TO cg_controls_owner",
			"ALTER FUNCTION cg_controls.saved_cash_dist(money,money) OWNER TO cg_controls_owner",
			"ALTER OPERATOR CLASS cg_controls.saved_enum_ops USING gist OWNER TO cg_controls_owner",
			"ALTER OPERATOR FAMILY cg_controls.gist_vbit_ops USING gist DROP FUNCTION 11 (varbit, varbit)",
		} {
			run(fixture.Exec(q, 0))
		}
		compoundSavedPresentation(t, p, b, conn)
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
				t.Fatal("empty native compound btree_gist Dump")
			}
			unchanged := func() {
				t.Helper()
				var after bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &after); err != nil {
					t.Fatalf("native compound image dump failed: %v", err)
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
							t.Fatalf("native compound image changed at line %d:\nwant: %q\ngot:  %q", i+1, w, g)
						}
					}
					t.Fatal("native compound image changed")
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
			targetRun(fixture.Exec("SET lc_monetary='C'", 0))
			targetRun(fixture.Exec("CREATE ROLE cg_controls_owner", 0))
			if err := stuntgres.Restore(foreign.Ctx, foreign.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal("independent native compound replay", err)
			}
			compoundSavedPresentation(t, foreign, target, targetConn)
			classRoutes(t, foreign, target, targetConn, initial)
			classRoutes(t, foreign, target, targetConn, lookup)
			compoundSavedMutate(t, foreign, target, targetConn, targetRun)
			unchanged()

			bad := string(emitted) + "\nCREATE INDEX cg_saved_bad ON public.cg_saved USING gist(m cg_controls.saved_cash_ops,b cg_controls.saved_cash_ops);"
			d := fixture.ControlsReferenceDiagnostic("42804", `operator class "cg_controls.saved_cash_ops" does not accept data type bit`)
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
			run(fixture.Exec("DROP TABLE public.cg_saved CASCADE", 0))
			run(fixture.Exec("DROP TYPE public.cg_ctrl_enum", 0))
			run(fixture.Exec("DROP SCHEMA cg_controls CASCADE", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual compound btree_gist Dump: %v\n%s", err, emitted)
			}
		}
		compoundSavedPresentation(t, p, b, conn)
		classRoutes(t, p, b, conn, initial)
		classRoutes(t, p, b, conn, lookup)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)
		compoundSavedMutate(t, p, b, conn, run)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(compoundSavedLookup, []int64{1, 5}, "2.00"))
		if old != nil {
			fixture.DeleteReferenceConsume(t, false, old, nil, initial)
		}
	})
}
