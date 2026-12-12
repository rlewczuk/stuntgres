package reference_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTNetworkDiagnostics(t *testing.T) {
	t.Run("index_and_exclusion", func(t *testing.T) {
		classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			conn, run := classConn(t, p, b)
			both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
			run(fixture.Exec(`CREATE TABLE ng_diag(id integer NOT NULL,o oid,n inet,c cidr,m macaddr,m8 macaddr8,u uuid,i integer,t text)`, 0))
			run(fixture.Prepared(fixture.Exec(`INSERT INTO ng_diag(id,o,n,c,m,m8,u,i,t) VALUES
 (1,0,'0.0.0.0/0','0.0.0.0/0','00:00:00:00:00:00','00:00:00:00:00:00:00:00','00000000-0000-0000-0000-000000000000',1,'a'),
 (2,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL),
 (3,4294967295,'10.0.0.1/24','10.0.0.0/24','08:00:2b:01:02:03','08:00:2b:ff:fe:01:02:03','11111111-2222-3333-4444-555555555555',2,'b')`, 3)))
			rows := ginIDs(`SELECT id FROM ng_diag ORDER BY id`, []int64{1, 2, 3})

			for _, tc := range []struct{ col, typeName string }{
				{"o", "oid"}, {"n", "inet"}, {"c", "cidr"}, {"m", "macaddr"}, {"m8", "macaddr8"}, {"u", "uuid"},
			} {
				d := fixture.ControlsReferenceDiagnostic("42704", `data type `+tc.typeName+` has no default operator class for access method "gist"`)
				d.Hint = compoundMissingDefaultHint
				s := fixture.ErrorDiagnostic(`CREATE INDEX ng_diag_retry ON ng_diag USING gist(`+tc.col+`)`, d)
				s.ErrorStage = "execute"
				both(s)
				compoundIndexAbsent(run, "ng_diag", "ng_diag_retry", 0)
			}

			run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
			run(fixture.Exec(`CREATE INDEX ng_diag_prior ON ng_diag USING gist(o gist_oid_ops)`, 0))

			// gbtreekey32 opaque storage key input/cast rejection.
			btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 'x'::public.gbtreekey32",
				fixture.Diagnostic{Code: "0A000", Message: "cannot accept a value of type gbtreekey32", Position: "8"})
			btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT CAST('x' AS public.gbtreekey32)",
				fixture.Diagnostic{Code: "0A000", Message: "cannot accept a value of type gbtreekey32", Position: "13"})

			const idsSQL = `SELECT 'public.ng_diag'::regclass::oid::bigint,'public.ng_diag_prior'::regclass::oid::bigint,
 c1.oid::bigint,c2.oid::bigint FROM pg_opclass c1 JOIN pg_opclass c2 ON c2.opcnamespace=c1.opcnamespace AND c2.opcmethod=c1.opcmethod
 WHERE c1.opcnamespace='public'::regnamespace AND c1.opcmethod=783 AND c1.opcname='gist_oid_ops' AND c2.opcname='gist_cidr_ops'`
			var table, prior, oidClass, cidrClass int64
			if err := conn.QueryRowContext(p.Ctx, idsSQL).Scan(&table, &prior, &oidClass, &cidrClass); err != nil {
				t.Fatal(err)
			}
			stable := func(step func(fixture.Step)) {
				step(fixture.Select(`SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='ng_diag_retry'`, []string{"relname"}, []string{"NAME"}, nil))
				step(fixture.Select(`SELECT indexname FROM pg_indexes WHERE schemaname='public' AND tablename='ng_diag' ORDER BY indexname`,
					[]string{"indexname"}, []string{"NAME"}, [][]any{{"ng_diag_prior"}}))
				step(fixture.Select(`SELECT d.objid::bigint,d.objsubid,d.refclassid::bigint,d.refobjid::bigint,d.refobjsubid,d.deptype
 FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.deptype<>'i'
 AND ((d.refclassid='pg_class'::regclass AND d.refobjid=$1::oid)
   OR (d.refclassid='pg_opclass'::regclass AND d.refobjid IN ($2::oid,$3::oid)))
 ORDER BY d.refclassid,d.refobjid,d.refobjsubid,d.objid,d.objsubid,d.deptype`,
					[]string{"objid", "objsubid", "refclassid", "refobjid", "refobjsubid", "deptype"}, []string{"INT8", "INT4", "INT8", "INT8", "INT4", "CHAR"},
					[][]any{{prior, int64(0), int64(1259), table, int64(2), "a"}, {prior, int64(0), int64(2616), oidClass, int64(0), "n"}}, table, oidClass, cidrClass))
				step(rows)
			}
			const good = `CREATE INDEX ng_diag_retry ON ng_diag USING gist(o public.gist_oid_ops,c public.gist_cidr_ops)`
			const late = `CREATE INDEX ng_diag_retry ON ng_diag USING gist(o public.gist_oid_ops,n public.gist_cidr_ops)`
			lateErr := fixture.ControlsReferenceDiagnostic("42804", `operator class "public.gist_cidr_ops" does not accept data type inet`)
			stable(run)

			for _, prefix := range []string{"", "/*é*/ "} {
				for _, tc := range []struct{ query, code, message string }{
					{`CREATE INDEX ng_diag_retry ON ng_diag USING gist(n gist_cidr_ops)`, "42804", `operator class "gist_cidr_ops" does not accept data type inet`},
					{`CREATE INDEX ng_diag_retry ON ng_diag USING gist(m gist_macaddr8_ops)`, "42804", `operator class "gist_macaddr8_ops" does not accept data type macaddr`},
					{`CREATE INDEX ng_diag_retry ON ng_diag USING gist(m8 gist_macaddr_ops)`, "42804", `operator class "gist_macaddr_ops" does not accept data type macaddr8`},
					{`CREATE INDEX ng_diag_retry ON ng_diag USING gist(u gist_oid_ops)`, "42804", `operator class "gist_oid_ops" does not accept data type uuid`},
					{`CREATE INDEX ng_diag_retry ON ng_diag USING gist(o gist_inet_ops)`, "42804", `operator class "gist_inet_ops" does not accept data type oid`},
					{`CREATE INDEX ng_diag_retry ON ng_diag USING gist(t gist_uuid_ops)`, "42804", `operator class "gist_uuid_ops" does not accept data type text`},
					{`CREATE INDEX ng_diag_retry ON ng_diag USING btree(u gist_uuid_ops)`, "42704", `operator class "gist_uuid_ops" does not exist for access method "btree"`},
					{`CREATE INDEX ng_diag_retry ON ng_diag USING gist(u public.gist_uuid_ops (siglen=32))`, "22023", `operator class public.gist_uuid_ops has no options`},
					{`CREATE INDEX ng_diag_retry ON ng_diag USING gist(o DESC)`, "0A000", `access method "gist" does not support ASC/DESC options`},
					{`CREATE UNIQUE INDEX ng_diag_retry ON ng_diag USING gist(o)`, "0A000", `access method "gist" does not support unique indexes`},
					{late, lateErr.Code, lateErr.Message},
				} {
					s := fixture.ErrorDiagnostic(prefix+tc.query, fixture.ControlsReferenceDiagnostic(tc.code, tc.message))
					s.ErrorStage = "execute"
					for _, stmt := range []fixture.Step{s, fixture.Prepared(s)} {
						run(stmt)
						stable(run)
					}
				}
				for _, tc := range []struct{ key, code, message, detail string }{
					{"o WITH <", "42809", `operator <(oid,oid) is not commutative`, `Only commutative operators can be used in exclusion constraints.`},
					{"o WITH <->", "42809", `operator public.<->(oid,oid) is not a member of operator family "gist_oid_ops"`, `The exclusion operator must be related to the index operator class for the constraint.`},
					{"i gist_oid_ops WITH =", "42809", `operator =(integer,integer) is not a member of operator family "gist_oid_ops"`, `The exclusion operator must be related to the index operator class for the constraint.`},
				} {
					d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
					d.Detail = tc.detail
					s := fixture.ErrorDiagnostic(prefix+`ALTER TABLE ng_diag ADD CONSTRAINT ng_diag_retry EXCLUDE USING gist(`+tc.key+`)`, d)
					s.ErrorStage = "execute"
					for _, stmt := range []fixture.Step{s, fixture.Prepared(s)} {
						run(stmt)
						stable(run)
						run(amCount(`SELECT count(*) FROM pg_constraint WHERE conrelid=$1::oid AND conname='ng_diag_retry'`, 0, table))
					}
				}
			}

			// Savepoint rollback after late-key failure.
			tx, err := conn.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			runTx := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, tx, b.Recorder, s) }
			runTx(fixture.Exec(`SAVEPOINT before_ng_late`, 0))
			ls := fixture.ErrorDiagnostic(late, lateErr)
			ls.ErrorStage = "execute"
			runTx(ls)
			runTx(fixture.Exec(`ROLLBACK TO SAVEPOINT before_ng_late`, 0))
			stable(runTx)
			runTx(fixture.Exec(`RELEASE SAVEPOINT before_ng_late`, 0))
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}

			// Pre-canceled native context.
			if !b.PG {
				ctx, cancel := context.WithCancel(p.Ctx)
				cancel()
				result, err := conn.ExecContext(ctx, good)
				var state interface{ SQLState() string }
				if result != nil || !errors.Is(err, context.Canceled) || errors.As(err, &state) {
					t.Fatalf("pre-canceled network index creation: result=%v err=%v", result, err)
				}
				stable(run)
			}

			// Reuse failed index name cleanly.
			run(fixture.Prepared(fixture.Exec(good, 0)))
			run(fixture.Exec(`DROP INDEX ng_diag_retry`, 0))
			stable(run)
		})
	})

	t.Run("install_collisions", func(t *testing.T) {
		classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			_, run := classConn(t, p, b)
			run(fixture.Exec("CREATE FUNCTION public.ng_oid_dist(oid,oid) RETURNS oid LANGUAGE sql IMMUTABLE AS 'SELECT $1'", 0))
			for _, tc := range []struct{ create, drop, code, message, detail, context string }{
				{
					"CREATE OPERATOR public.<-> (LEFTARG=oid,RIGHTARG=oid,FUNCTION=public.ng_oid_dist)",
					"DROP OPERATOR public.<-> (oid,oid)",
					"42723", "operator <-> already exists", "",
					"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = oid,\n\tRIGHTARG = oid,\n\tPROCEDURE = oid_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 190",
				},
				{
					"CREATE OPERATOR CLASS public.ng_default DEFAULT FOR TYPE oid USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.ng_default USING gist CASCADE",
					"42710", `could not make operator class "gist_oid_ops" be default for type oid`, `Operator class "ng_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_oid_ops
DEFAULT FOR TYPE oid USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
	FUNCTION	1	gbt_oid_consistent (internal, oid, int2, oid, internal),
	FUNCTION	2	gbt_oid_union (internal, internal),
	FUNCTION	3	gbt_oid_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_oid_penalty (internal, internal, internal),
	FUNCTION	6	gbt_oid_picksplit (internal, internal),
	FUNCTION	7	gbt_oid_same (gbtreekey8, gbtreekey8, internal),
	STORAGE		gbtreekey8"
extension script file "btree_gist--1.2.sql", near line 298`,
				},
				{
					"CREATE OPERATOR CLASS public.ng_default DEFAULT FOR TYPE macaddr USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.ng_default USING gist CASCADE",
					"42710", `could not make operator class "gist_macaddr_ops" be default for type macaddr`, `Operator class "ng_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_macaddr_ops
DEFAULT FOR TYPE macaddr USING gist
AS
	OPERATOR	1	< ,
	OPERATOR	2	<= ,
	OPERATOR	3	= ,
	OPERATOR	4	>= ,
	OPERATOR	5	> ,
	FUNCTION	1	gbt_macad_consistent (internal, macaddr, int2, oid, internal),
	FUNCTION	2	gbt_macad_union (internal, internal),
	FUNCTION	3	gbt_macad_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_macad_penalty (internal, internal, internal),
	FUNCTION	6	gbt_macad_picksplit (internal, internal),
	FUNCTION	7	gbt_macad_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.2.sql", near line 1171`,
				},
				{
					"CREATE OPERATOR CLASS public.ng_default DEFAULT FOR TYPE inet USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.ng_default USING gist CASCADE",
					"42710", `could not make operator class "gist_inet_ops" be default for type inet`, `Operator class "ng_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_inet_ops
DEFAULT FOR TYPE inet USING gist
AS
	OPERATOR	1	<   ,
	OPERATOR	2	<=  ,
	OPERATOR	3	=   ,
	OPERATOR	4	>=  ,
	OPERATOR	5	>   ,
	FUNCTION	1	gbt_inet_consistent (internal, inet, int2, oid, internal),
	FUNCTION	2	gbt_inet_union (internal, internal),
	FUNCTION	3	gbt_inet_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_inet_penalty (internal, internal, internal),
	FUNCTION	6	gbt_inet_picksplit (internal, internal),
	FUNCTION	7	gbt_inet_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.2.sql", near line 1529`,
				},
				{
					"CREATE OPERATOR CLASS public.ng_default DEFAULT FOR TYPE cidr USING gist AS OPERATOR 1 pg_catalog.< (inet, inet)",
					"DROP OPERATOR FAMILY public.ng_default USING gist CASCADE",
					"42710", `could not make operator class "gist_cidr_ops" be default for type cidr`, `Operator class "ng_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_cidr_ops
DEFAULT FOR TYPE cidr USING gist
AS
	OPERATOR	1	<  (inet, inet)  ,
	OPERATOR	2	<= (inet, inet)  ,
	OPERATOR	3	=  (inet, inet)  ,
	OPERATOR	4	>= (inet, inet)  ,
	OPERATOR	5	>  (inet, inet)  ,
	FUNCTION	1	gbt_inet_consistent (internal, inet, int2, oid, internal),
	FUNCTION	2	gbt_inet_union (internal, internal),
	FUNCTION	3	gbt_inet_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_inet_penalty (internal, internal, internal),
	FUNCTION	6	gbt_inet_picksplit (internal, internal),
	FUNCTION	7	gbt_inet_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.2.sql", near line 1551`,
				},
				{
					"CREATE OPERATOR CLASS public.ng_default DEFAULT FOR TYPE uuid USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.ng_default USING gist CASCADE",
					"42710", `could not make operator class "gist_uuid_ops" be default for type uuid`, `Operator class "ng_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_uuid_ops
DEFAULT FOR TYPE uuid USING gist
AS
	OPERATOR	1	<   ,
	OPERATOR	2	<=  ,
	OPERATOR	3	=   ,
	OPERATOR	4	>=  ,
	OPERATOR	5	>   ,
	FUNCTION	1	gbt_uuid_consistent (internal, uuid, int2, oid, internal),
	FUNCTION	2	gbt_uuid_union (internal, internal),
	FUNCTION	3	gbt_uuid_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_uuid_penalty (internal, internal, internal),
	FUNCTION	6	gbt_uuid_picksplit (internal, internal),
	FUNCTION	7	gbt_uuid_same (gbtreekey32, gbtreekey32, internal),
	STORAGE		gbtreekey32"
extension script file "btree_gist--1.2--1.3.sql", near line 45`,
				},
				{
					"CREATE OPERATOR CLASS public.ng_default DEFAULT FOR TYPE macaddr8 USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.ng_default USING gist CASCADE",
					"42710", `could not make operator class "gist_macaddr8_ops" be default for type macaddr8`, `Operator class "ng_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_macaddr8_ops
DEFAULT FOR TYPE macaddr8 USING gist
AS
	OPERATOR	1	< ,
	OPERATOR	2	<= ,
	OPERATOR	3	= ,
	OPERATOR	4	>= ,
	OPERATOR	5	> ,
	FUNCTION	1	gbt_macad8_consistent (internal, macaddr8, int2, oid, internal),
	FUNCTION	2	gbt_macad8_union (internal, internal),
	FUNCTION	3	gbt_macad8_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_macad8_penalty (internal, internal, internal),
	FUNCTION	6	gbt_macad8_picksplit (internal, internal),
	FUNCTION	7	gbt_macad8_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.3--1.4.sql", near line 45`,
				},
			} {
				run(fixture.Exec(tc.create, 0))
				d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
				d.Detail, d.Context = tc.detail, tc.context
				s := fixture.ErrorDiagnostic("CREATE EXTENSION btree_gist", d)
				s.ErrorStage = "execute"
				for _, attempt := range []fixture.Step{s, fixture.Prepared(s)} {
					run(attempt)
					run(amCount("SELECT count(*) FROM pg_extension WHERE extname='btree_gist'", 0))
					run(amCount("SELECT count(*) FROM pg_opclass WHERE opcname IN "+networkGiSTClassNames, 0))
					run(amCount("SELECT count(*) FROM pg_type WHERE typname='gbtreekey32'", 0))
				}
				run(fixture.Exec(tc.drop, 0))
			}
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		})
	})
}
