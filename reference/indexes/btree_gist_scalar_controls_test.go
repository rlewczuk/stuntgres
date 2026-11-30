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

const btreeGiSTSavedLookup = "SELECT id FROM public.sg_saved WHERE v <> $1::integer ORDER BY id"
const btreeGiSTSavedView = "SELECT id,d FROM public.sg_saved_distance ORDER BY id"

func btreeGiSTSavedDistances(values ...[]any) fixture.Step {
	return fixture.Select(btreeGiSTSavedView, []string{"id", "d"}, []string{"INT4", "INT4"}, values)
}

const btreeGiSTSavedGraph = `
 FROM pg_index i
 JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=783 AND c.opcintype=23
 JOIN pg_opfamily f ON f.oid=c.opcfamily AND f.opfmethod=c.opcmethod
 JOIN pg_amop a ON a.amopfamily=f.oid AND a.amopstrategy=15 AND a.amoppurpose='o' AND a.amoplefttype=23 AND a.amoprighttype=23
 JOIN pg_operator o ON o.oid=a.amopopr AND o.oprname='<->'
 JOIN pg_proc p ON p.oid=o.oprcode
 JOIN pg_extension e ON e.extname='btree_gist'
 JOIN pg_namespace n ON n.oid=e.extnamespace AND n.oid=c.opcnamespace AND n.oid=f.opfnamespace AND n.oid=p.pronamespace AND n.oid=o.oprnamespace`

const btreeGiSTSavedIndex = ` WHERE i.indexrelid='public.sg_saved_i'::regclass AND i.indrelid='public.sg_saved'::regclass AND i.indisvalid AND i.indisready`

func btreeGiSTSavedIDs(t *testing.T, p *fixture.Pair, conn *sql.Conn) (ids [5]int64) {
	t.Helper()
	err := conn.QueryRowContext(p.Ctx, `SELECT e.oid::bigint,c.oid::bigint,f.oid::bigint,o.oid::bigint,p.oid::bigint`+btreeGiSTSavedGraph+btreeGiSTSavedIndex).
		Scan(&ids[0], &ids[1], &ids[2], &ids[3], &ids[4])
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if id <= 0 {
			t.Fatalf("invalid installed identity: %v", ids)
		}
	}
	return ids
}

func btreeGiSTSavedPresentation(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) {
	t.Helper()
	classRoutes(t, p, b, conn, fixture.Select(`SELECT n.nspname,e.extversion,e.extrelocatable,c.opcname,f.opfname,p.proname,p.prosrc,p.probin,c.opcdefault,
 e.extowner=eo.oid AS extension_owner,c.opcowner=r.oid AS class_owner,f.opfowner=r.oid AS family_owner,p.proowner=r.oid AS routine_owner
 `+btreeGiSTSavedGraph+`
 JOIN pg_roles eo ON eo.rolname=current_user
 JOIN pg_roles r ON r.rolname='sg_controls_owner'
 `+btreeGiSTSavedIndex,
		[]string{"nspname", "extversion", "extrelocatable", "opcname", "opfname", "proname", "prosrc", "probin", "opcdefault", "extension_owner", "class_owner", "family_owner", "routine_owner"},
		[]string{"NAME", "TEXT", "BOOL", "NAME", "NAME", "NAME", "TEXT", "TEXT", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{"sg_controls", "1.8", true, "saved_int4_ops", "saved_int4_family", "saved_int4_dist", "int4_dist", "$libdir/btree_gist", true, true, true, true, true}}))
	for _, member := range []struct{ catalog, alias string }{
		{"pg_opclass", "c"}, {"pg_opfamily", "f"}, {"pg_operator", "o"}, {"pg_proc", "p"},
	} {
		q := `SELECT count(*)` + btreeGiSTSavedGraph + ` JOIN pg_depend d ON d.objid=` + member.alias + `.oid
 AND d.classid='` + member.catalog + `'::regclass AND d.refclassid='pg_extension'::regclass AND d.refobjid=e.oid AND d.deptype='e'` + btreeGiSTSavedIndex
		classRoutes(t, p, b, conn, amCount(q, 1))
	}
	classRoutes(t, p, b, conn, fixture.Select(`SELECT x.indisexclusion,x.indisvalid,x.indclass[0]=i.indclass[0] AS same_class
 FROM pg_index x JOIN pg_index i ON i.indrelid=x.indrelid
 WHERE x.indexrelid='public.sg_saved_excl'::regclass AND i.indexrelid='public.sg_saved_i'::regclass`,
		[]string{"indisexclusion", "indisvalid", "same_class"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true}}))
	classRoutes(t, p, b, conn, fixture.Select(`SELECT sg_controls.saved_int4_dist(7,2) AS d`, []string{"d"}, []string{"INT4"}, [][]any{{int64(5)}}))
}

func btreeGiSTSavedMutate(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Prepared(fixture.Exec("INSERT INTO public.sg_saved VALUES($1,$2::integer,$3::boolean)", 1, 5, 9, false)))
	classRoutes(t, p, b, conn, fixture.ErrorDiagnostic("INSERT INTO public.sg_saved VALUES(6,9,true)",
		fixture.ExclusionReferenceConflict("sg_saved", "sg_saved_excl", "v, kind", "9, t", "9, f")))
	run(fixture.Prepared(fixture.Exec("UPDATE public.sg_saved SET v=$1 WHERE id=1", 1, -3)))
	classRoutes(t, p, b, conn, ginIDs(btreeGiSTSavedLookup, []int64{1, 5}, 2))
	classRoutes(t, p, b, conn, btreeGiSTSavedDistances([]any{int64(1), int64(3)}, []any{int64(2), int64(2)}, []any{int64(3), nil}, []any{int64(4), int64(2)}, []any{int64(5), int64(9)}))
}

func TestReferenceBtreeGiSTScalarControls(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"sg_controls_owner"})
	fixture.SchemaReferenceCleanup(t, "sg_controls")
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		for _, q := range []string{
			"CREATE EXTENSION btree_gist VERSION '1.8'",
			"CREATE TABLE public.sg_saved(id integer NOT NULL,v integer,kind boolean,CONSTRAINT sg_saved_excl EXCLUDE USING gist(v WITH =,kind WITH <>))",
			"CREATE INDEX sg_saved_i ON public.sg_saved USING gist(v public.gist_int4_ops)",
			"CREATE VIEW public.sg_saved_distance AS SELECT id,v OPERATOR(public.<->) 0 AS d FROM public.sg_saved",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Prepared(fixture.Exec("INSERT INTO public.sg_saved VALUES(1,-2,false),(2,2,true),(3,NULL,true),(4,2,true)", 4)))
		held := classHeld(t, p, conn, btreeGiSTSavedLookup)
		initial := btreeGiSTSavedDistances([]any{int64(1), int64(2)}, []any{int64(2), int64(2)}, []any{int64(3), nil}, []any{int64(4), int64(2)})
		lookup := ginIDs(btreeGiSTSavedLookup, []int64{1}, 2)
		classRoutes(t, p, b, conn, initial)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)
		ids := btreeGiSTSavedIDs(t, p, conn)
		for _, q := range []string{
			"CREATE SCHEMA sg_controls",
			"CREATE ROLE sg_controls_owner",
			"GRANT USAGE,CREATE ON SCHEMA sg_controls TO sg_controls_owner",
			"ALTER EXTENSION btree_gist SET SCHEMA sg_controls",
			"ALTER OPERATOR CLASS sg_controls.gist_int4_ops USING gist RENAME TO saved_int4_ops",
			"ALTER OPERATOR FAMILY sg_controls.gist_int4_ops USING gist RENAME TO saved_int4_family",
			"ALTER FUNCTION sg_controls.int4_dist(integer,integer) RENAME TO saved_int4_dist",
			"ALTER OPERATOR CLASS sg_controls.saved_int4_ops USING gist OWNER TO sg_controls_owner",
			"ALTER OPERATOR FAMILY sg_controls.saved_int4_family USING gist OWNER TO sg_controls_owner",
			"ALTER FUNCTION sg_controls.saved_int4_dist(integer,integer) OWNER TO sg_controls_owner",
		} {
			run(fixture.Exec(q, 0))
		}
		if got := btreeGiSTSavedIDs(t, p, conn); got != ids {
			t.Fatalf("relocation/rename changed the current identities: %v, want %v", got, ids)
		}
		btreeGiSTSavedPresentation(t, p, b, conn)
		classRoutes(t, p, b, conn, initial)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)

		var old *sql.Rows
		var oldMetadata []*sql.ColumnType
		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			emitted = dump.Bytes()
			if len(emitted) == 0 {
				t.Fatal("empty native btree_gist Dump")
			}
			unchanged := func() {
				t.Helper()
				var after bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &after); err != nil || !bytes.Equal(emitted, after.Bytes()) {
					t.Fatalf("native catalog/data image changed: %v", err)
				}
			}

			var err error
			old, err = b.DB.QueryContext(p.Ctx, initial.Query)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			oldMetadata, err = old.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			fixture.ScalarAssertDescription(t, oldMetadata, initial.Columns, initial.Types)
			fixture.ScalarAssertMetadata(t, false, oldMetadata)
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			run(amCount("SELECT count(*) FROM pg_extension WHERE extname='btree_gist'", 0))
			run(amCount("SELECT count(*) FROM pg_class WHERE relname IN('sg_saved','sg_saved_i','sg_saved_excl','sg_saved_distance')", 0))
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}

			foreign := fixture.NewFixture(t, false, true)
			target := foreign.Backends()[0]
			targetConn, targetRun := classConn(t, foreign, target)
			targetRun(fixture.Exec("CREATE ROLE sg_controls_owner", 0))
			if err := stuntgres.Restore(foreign.Ctx, foreign.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal("independent native replay", err)
			}
			btreeGiSTSavedPresentation(t, foreign, target, targetConn)
			classRoutes(t, foreign, target, targetConn, initial)
			classRoutes(t, foreign, target, targetConn, lookup)
			btreeGiSTSavedMutate(t, foreign, target, targetConn, targetRun)
			unchanged()

			bad := string(emitted) + "\nCREATE INDEX sg_saved_bad ON public.sg_saved USING gist(v sg_controls.saved_int4_ops,kind sg_controls.saved_int4_ops);"
			d := fixture.ControlsReferenceDiagnostic("42804", `operator class "sg_controls.saved_int4_ops" does not accept data type boolean`)
			fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad)), &d)
			unchanged()
			compoundIndexAbsent(run, "sg_saved", "sg_saved_bad", 2)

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
			run(fixture.Exec("DROP TABLE public.sg_saved CASCADE", 0))
			run(fixture.Exec("DROP SCHEMA sg_controls CASCADE", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual btree_gist Dump: %v\n%s", err, emitted)
			}
		}
		// An oracle-only leaf has no native image. It still checks the full
		// independently seeded logical scenario and skips only actual replay.
		btreeGiSTSavedPresentation(t, p, b, conn)
		classRoutes(t, p, b, conn, initial)
		classRoutes(t, p, b, conn, lookup)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(btreeGiSTSavedLookup, nil, nil))
		btreeGiSTSavedMutate(t, p, b, conn, run)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(btreeGiSTSavedLookup, []int64{1, 5}, 2))
		if old != nil {
			fixture.DeleteReferenceConsume(t, false, old, nil, initial)
			fixture.ScalarAssertDescription(t, oldMetadata, initial.Columns, initial.Types)
			fixture.ScalarAssertMetadata(t, false, oldMetadata)
		}
	})
}
