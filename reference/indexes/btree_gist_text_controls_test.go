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

const btreeGiSTTextSavedLookup = "SELECT id FROM public.tg_saved WHERE t <> $1::text ORDER BY id"
const btreeGiSTTextSavedVarcharLookup = "SELECT id FROM public.tg_saved WHERE v = $1::text ORDER BY id"

const btreeGiSTTextSavedGraph = `
 FROM pg_index i
 JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=783
 JOIN pg_opfamily f ON f.oid=c.opcfamily AND f.opfmethod=c.opcmethod
 JOIN pg_extension e ON e.extname='btree_gist'
 JOIN pg_namespace n ON n.oid=e.extnamespace AND n.oid=c.opcnamespace AND n.oid=f.opfnamespace`

func btreeGiSTTextSavedIDs(t *testing.T, p *fixture.Pair, conn *sql.Conn) (ids [7]int64) {
	t.Helper()
	err := conn.QueryRowContext(p.Ctx, `SELECT e.oid::bigint,
 ct.oid::bigint,ft.oid::bigint,cb.oid::bigint,fb.oid::bigint,cy.oid::bigint,fy.oid::bigint
 FROM pg_extension e
 JOIN pg_index it ON it.indexrelid='public.tg_saved_t'::regclass
 JOIN pg_opclass ct ON ct.oid=it.indclass[0] JOIN pg_opfamily ft ON ft.oid=ct.opcfamily
 JOIN pg_index ib ON ib.indexrelid='public.tg_saved_c'::regclass
 JOIN pg_opclass cb ON cb.oid=ib.indclass[0] JOIN pg_opfamily fb ON fb.oid=cb.opcfamily
 JOIN pg_index iy ON iy.indexrelid='public.tg_saved_b'::regclass
 JOIN pg_opclass cy ON cy.oid=iy.indclass[0] JOIN pg_opfamily fy ON fy.oid=cy.opcfamily
 WHERE e.extname='btree_gist'`).
		Scan(&ids[0], &ids[1], &ids[2], &ids[3], &ids[4], &ids[5], &ids[6])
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

func btreeGiSTTextSavedPresentation(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) {
	t.Helper()
	for _, tc := range []struct {
		index, class, family string
		input                int64
	}{
		{"public.tg_saved_t", "saved_text_ops", "saved_text_family", 25},
		{"public.tg_saved_v", "saved_text_ops", "saved_text_family", 25},
		{"public.tg_saved_c", "saved_bpchar_ops", "saved_bpchar_family", 1042},
		{"public.tg_saved_b", "saved_bytea_ops", "saved_bytea_family", 17},
	} {
		classRoutes(t, p, b, conn, fixture.Select(`SELECT n.nspname,e.extversion,e.extrelocatable,c.opcname,f.opfname,c.opcintype::bigint,c.opcdefault,
 e.extowner=eo.oid AS extension_owner,c.opcowner=r.oid AS class_owner,f.opfowner=r.oid AS family_owner
 `+btreeGiSTTextSavedGraph+`
 JOIN pg_roles eo ON eo.rolname=current_user
 JOIN pg_roles r ON r.rolname='tg_controls_owner'
 WHERE i.indexrelid=$1::regclass AND i.indrelid='public.tg_saved'::regclass AND i.indisvalid AND i.indisready`,
			[]string{"nspname", "extversion", "extrelocatable", "opcname", "opfname", "opcintype", "opcdefault", "extension_owner", "class_owner", "family_owner"},
			[]string{"NAME", "TEXT", "BOOL", "NAME", "NAME", "INT8", "BOOL", "BOOL", "BOOL", "BOOL"},
			[][]any{{"tg_controls", "1.8", true, tc.class, tc.family, tc.input, true, true, true, true}}, tc.index))
	}
	for _, member := range []struct{ catalog, alias string }{
		{"pg_opclass", "c"}, {"pg_opfamily", "f"},
	} {
		q := `SELECT count(*)` + btreeGiSTTextSavedGraph + ` JOIN pg_depend d ON d.objid=` + member.alias + `.oid
 AND d.classid='` + member.catalog + `'::regclass AND d.refclassid='pg_extension'::regclass AND d.refobjid=e.oid AND d.deptype='e'
 WHERE i.indexrelid='public.tg_saved_t'::regclass`
		classRoutes(t, p, b, conn, amCount(q, 1))
	}
	classRoutes(t, p, b, conn, fixture.Select(`SELECT x.indisexclusion,x.indisvalid,x.indclass[1]=i.indclass[0] AS same_class
 FROM pg_index x JOIN pg_index i ON i.indrelid=x.indrelid
 WHERE x.indexrelid='public.tg_saved_excl'::regclass AND i.indexrelid='public.tg_saved_t'::regclass`,
		[]string{"indisexclusion", "indisvalid", "same_class"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true}}))
}

func btreeGiSTTextSavedMutate(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Prepared(fixture.Exec("INSERT INTO public.tg_saved VALUES($1,$2::integer,$3::text,$4::varchar(16),$5::char(6),$6::bytea)",
		1, 5, 2, "tiger", "tiger", "zz", []byte{0x05})))
	classRoutes(t, p, b, conn, fixture.ErrorDiagnostic("INSERT INTO public.tg_saved VALUES(6,2,'bear','bear','yy','\\x06')",
		fixture.ExclusionReferenceConflict("tg_saved", "tg_saved_excl", "cage, t", "2, bear", "2, tiger")))
	run(fixture.Prepared(fixture.Exec("UPDATE public.tg_saved SET t=$1,v=$2 WHERE id=1", 1, "zebra", "zebra")))
	classRoutes(t, p, b, conn, ginIDs(btreeGiSTTextSavedLookup, []int64{5}, "zebra"))
	classRoutes(t, p, b, conn, ginIDs(btreeGiSTTextSavedVarcharLookup, []int64{1, 2, 4}, "zebra"))
	classRoutes(t, p, b, conn, ginIDs("SELECT id FROM public.tg_saved WHERE c='ab  '::char(6) ORDER BY id", []int64{1, 2}))
	classRoutes(t, p, b, conn, ginIDs("SELECT id FROM public.tg_saved WHERE b='\\x05'::bytea ORDER BY id", []int64{5}))
}

func TestReferenceBtreeGiSTTextControls(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"tg_controls_owner"})
	fixture.SchemaReferenceCleanup(t, "tg_controls")
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		for _, q := range []string{
			"CREATE EXTENSION btree_gist VERSION '1.8'",
			`CREATE TABLE public.tg_saved(id integer NOT NULL,cage integer,t text,v varchar(16),c char(6),b bytea,
 CONSTRAINT tg_saved_excl EXCLUDE USING gist(cage WITH =,t WITH <>))`,
			"CREATE INDEX tg_saved_t ON public.tg_saved USING gist(t public.gist_text_ops)",
			"CREATE INDEX tg_saved_v ON public.tg_saved USING gist(v)",
			"CREATE INDEX tg_saved_c ON public.tg_saved USING gist(c public.gist_bpchar_ops)",
			"CREATE INDEX tg_saved_b ON public.tg_saved USING gist(b public.gist_bytea_ops)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Prepared(fixture.Exec(`INSERT INTO public.tg_saved VALUES
 (1,1,'zebra','zebra','ab','\x00'),
 (2,1,'zebra','zebra','ab  ','\x01'),
 (3,1,NULL,NULL,NULL,NULL),
 (4,1,'zebra','zebra',E'ab\t','\x02')`, 4)))
		held := classHeld(t, p, conn, btreeGiSTTextSavedLookup)
		lookup := ginIDs(btreeGiSTTextSavedLookup, nil, "zebra")
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)
		ids := btreeGiSTTextSavedIDs(t, p, conn)

		for _, q := range []string{
			"CREATE SCHEMA tg_controls",
			"CREATE ROLE tg_controls_owner",
			"GRANT USAGE,CREATE ON SCHEMA tg_controls TO tg_controls_owner",
			"ALTER EXTENSION btree_gist SET SCHEMA tg_controls",
			"ALTER OPERATOR CLASS tg_controls.gist_text_ops USING gist RENAME TO saved_text_ops",
			"ALTER OPERATOR FAMILY tg_controls.gist_text_ops USING gist RENAME TO saved_text_family",
			"ALTER OPERATOR CLASS tg_controls.gist_bpchar_ops USING gist RENAME TO saved_bpchar_ops",
			"ALTER OPERATOR FAMILY tg_controls.gist_bpchar_ops USING gist RENAME TO saved_bpchar_family",
			"ALTER OPERATOR CLASS tg_controls.gist_bytea_ops USING gist RENAME TO saved_bytea_ops",
			"ALTER OPERATOR FAMILY tg_controls.gist_bytea_ops USING gist RENAME TO saved_bytea_family",
			"ALTER OPERATOR CLASS tg_controls.saved_text_ops USING gist OWNER TO tg_controls_owner",
			"ALTER OPERATOR FAMILY tg_controls.saved_text_family USING gist OWNER TO tg_controls_owner",
			"ALTER OPERATOR CLASS tg_controls.saved_bpchar_ops USING gist OWNER TO tg_controls_owner",
			"ALTER OPERATOR FAMILY tg_controls.saved_bpchar_family USING gist OWNER TO tg_controls_owner",
			"ALTER OPERATOR CLASS tg_controls.saved_bytea_ops USING gist OWNER TO tg_controls_owner",
			"ALTER OPERATOR FAMILY tg_controls.saved_bytea_family USING gist OWNER TO tg_controls_owner",
		} {
			run(fixture.Exec(q, 0))
		}
		if got := btreeGiSTTextSavedIDs(t, p, conn); got != ids {
			t.Fatalf("relocation/rename changed the current identities: %v, want %v", got, ids)
		}
		btreeGiSTTextSavedPresentation(t, p, b, conn)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)

		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			emitted = dump.Bytes()
			if len(emitted) == 0 {
				t.Fatal("empty native btree_gist text Dump")
			}
			unchanged := func() {
				t.Helper()
				var after bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &after); err != nil || !bytes.Equal(emitted, after.Bytes()) {
					t.Fatalf("native catalog/data image changed: %v", err)
				}
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			run(amCount("SELECT count(*) FROM pg_extension WHERE extname='btree_gist'", 0))
			run(amCount("SELECT count(*) FROM pg_class WHERE relname IN('tg_saved','tg_saved_t','tg_saved_v','tg_saved_c','tg_saved_b','tg_saved_excl')", 0))
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}

			foreign := fixture.NewFixture(t, false, true)
			target := foreign.Backends()[0]
			targetConn, targetRun := classConn(t, foreign, target)
			targetRun(fixture.Exec("CREATE ROLE tg_controls_owner", 0))
			if err := stuntgres.Restore(foreign.Ctx, foreign.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal("independent native replay", err)
			}
			btreeGiSTTextSavedPresentation(t, foreign, target, targetConn)
			classRoutes(t, foreign, target, targetConn, lookup)
			btreeGiSTTextSavedMutate(t, foreign, target, targetConn, targetRun)
			unchanged()

			bad := string(emitted) + "\nCREATE INDEX tg_saved_bad ON public.tg_saved USING gist(b tg_controls.saved_text_ops);"
			d := fixture.ControlsReferenceDiagnostic("42804", `operator class "tg_controls.saved_text_ops" does not accept data type bytea`)
			fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad)), &d)
			unchanged()
			compoundIndexAbsent(run, "tg_saved", "tg_saved_bad", 5)

			wantHostError := func(err, target error) {
				t.Helper()
				var sqlState interface{ SQLState() string }
				if !errors.Is(err, target) || errors.As(err, &sqlState) {
					t.Fatalf("Restore error %v, want ordinary %v", err, target)
				}
				unchanged()
			}
			ctx, cancel := context.WithCancel(p.Ctx)
			err := stuntgres.Restore(ctx, p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel})
			cancel()
			wantHostError(err, context.Canceled)
			wantHostError(stuntgres.Restore(p.Ctx, p.Native, fixture.CatalogControlFailingReader{Err: io.ErrUnexpectedEOF}), io.ErrUnexpectedEOF)
		} else if len(emitted) != 0 {
			run(fixture.Exec("DROP TABLE public.tg_saved CASCADE", 0))
			run(fixture.Exec("DROP SCHEMA tg_controls CASCADE", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual btree_gist text Dump: %v\n%s", err, emitted)
			}
		}

		btreeGiSTTextSavedPresentation(t, p, b, conn)
		classRoutes(t, p, b, conn, lookup)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, lookup)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(btreeGiSTTextSavedLookup, nil, nil))
		btreeGiSTTextSavedMutate(t, p, b, conn, run)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(btreeGiSTTextSavedLookup, []int64{5}, "zebra"))
	})
}
