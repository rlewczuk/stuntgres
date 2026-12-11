package reference_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTCompoundDiagnostics(t *testing.T) {
	t.Run("index_and_exclusion", func(t *testing.T) {
		classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			conn, run := classConn(t, p, b)
			both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
			run(fixture.Exec(`SET lc_monetary='C'`, 0))
			run(fixture.Exec(`CREATE TYPE cg_diag_enum AS ENUM('z','a','m')`, 0))
			run(fixture.Exec(`CREATE TABLE cg_diag(id integer NOT NULL,m money,b bit(3),v varbit,e cg_diag_enum,i integer,t text,n numeric(6,2))`, 0))
			run(fixture.Prepared(fixture.Exec(`INSERT INTO cg_diag(id,m,b,v,e) VALUES(1,'0.00','000','','z'),(2,NULL,NULL,NULL,NULL),(3,'7.25','100','01','a')`, 3)))
			rows := ginIDs(`SELECT id FROM cg_diag ORDER BY id`, []int64{1, 2, 3})

			for _, tc := range []struct{ col, typeName string }{
				{"m", "money"}, {"b", "bit"}, {"v", "bit varying"}, {"e", "cg_diag_enum"},
			} {
				d := fixture.ControlsReferenceDiagnostic("42704", `data type `+tc.typeName+` has no default operator class for access method "gist"`)
				d.Hint = compoundMissingDefaultHint
				s := fixture.ErrorDiagnostic(`CREATE INDEX cg_diag_retry ON cg_diag USING gist(`+tc.col+`)`, d)
				s.ErrorStage = "execute"
				both(s)
				compoundIndexAbsent(run, "cg_diag", "cg_diag_retry", 0)
			}

			run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
			run(fixture.Exec(`CREATE INDEX cg_diag_prior ON cg_diag USING gist(m gist_cash_ops)`, 0))

			const idsSQL = `SELECT 'public.cg_diag'::regclass::oid::bigint,'public.cg_diag_prior'::regclass::oid::bigint,
 c1.oid::bigint,c2.oid::bigint FROM pg_opclass c1 JOIN pg_opclass c2 ON c2.opcnamespace=c1.opcnamespace AND c2.opcmethod=c1.opcmethod
 WHERE c1.opcnamespace='public'::regnamespace AND c1.opcmethod=783 AND c1.opcname='gist_cash_ops' AND c2.opcname='gist_bit_ops'`
			var table, prior, cashClass, bitClass int64
			if err := conn.QueryRowContext(p.Ctx, idsSQL).Scan(&table, &prior, &cashClass, &bitClass); err != nil {
				t.Fatal(err)
			}
			stable := func(step func(fixture.Step)) {
				step(fixture.Select(`SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='cg_diag_retry'`, []string{"relname"}, []string{"NAME"}, nil))
				step(fixture.Select(`SELECT indexname FROM pg_indexes WHERE schemaname='public' AND tablename='cg_diag' ORDER BY indexname`,
					[]string{"indexname"}, []string{"NAME"}, [][]any{{"cg_diag_prior"}}))
				step(fixture.Select(`SELECT d.objid::bigint,d.objsubid,d.refclassid::bigint,d.refobjid::bigint,d.refobjsubid,d.deptype
 FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.deptype<>'i'
 AND ((d.refclassid='pg_class'::regclass AND d.refobjid=$1::oid)
   OR (d.refclassid='pg_opclass'::regclass AND d.refobjid IN ($2::oid,$3::oid)))
 ORDER BY d.refclassid,d.refobjid,d.refobjsubid,d.objid,d.objsubid,d.deptype`,
					[]string{"objid", "objsubid", "refclassid", "refobjid", "refobjsubid", "deptype"}, []string{"INT8", "INT4", "INT8", "INT8", "INT4", "CHAR"},
					[][]any{{prior, int64(0), int64(1259), table, int64(2), "a"}, {prior, int64(0), int64(2616), cashClass, int64(0), "n"}}, table, cashClass, bitClass))
				step(rows)
			}
			const good = `CREATE INDEX cg_diag_retry ON cg_diag USING gist(m public.gist_cash_ops,b public.gist_bit_ops)`
			const late = `CREATE INDEX cg_diag_retry ON cg_diag USING gist(m public.gist_cash_ops,b public.gist_cash_ops)`
			lateErr := fixture.ControlsReferenceDiagnostic("42804", `operator class "public.gist_cash_ops" does not accept data type bit`)
			stable(run)

			for _, prefix := range []string{"", "/*é*/ "} {
				for _, tc := range []struct{ query, code, message string }{
					{`CREATE INDEX cg_diag_retry ON cg_diag USING gist(m gist_bit_ops)`, "42804", `operator class "gist_bit_ops" does not accept data type money`},
					{`CREATE INDEX cg_diag_retry ON cg_diag USING gist(b gist_cash_ops)`, "42804", `operator class "gist_cash_ops" does not accept data type bit`},
					{`CREATE INDEX cg_diag_retry ON cg_diag USING gist(i gist_enum_ops)`, "42804", `operator class "gist_enum_ops" does not accept data type integer`},
					{`CREATE INDEX cg_diag_retry ON cg_diag USING gist(t gist_enum_ops)`, "42804", `operator class "gist_enum_ops" does not accept data type text`},
					{`CREATE INDEX cg_diag_retry ON cg_diag USING gist(n gist_cash_ops)`, "42804", `operator class "gist_cash_ops" does not accept data type numeric`},
					{`CREATE INDEX cg_diag_retry ON cg_diag USING btree(m gist_cash_ops)`, "42704", `operator class "gist_cash_ops" does not exist for access method "btree"`},
					{`CREATE INDEX cg_diag_retry ON cg_diag USING gist(m public.gist_cash_ops (siglen=32))`, "22023", `operator class public.gist_cash_ops has no options`},
					{`CREATE INDEX cg_diag_retry ON cg_diag USING gist(m DESC)`, "0A000", `access method "gist" does not support ASC/DESC options`},
					{`CREATE UNIQUE INDEX cg_diag_retry ON cg_diag USING gist(m)`, "0A000", `access method "gist" does not support unique indexes`},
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
					{"m WITH <", "42809", `operator <(money,money) is not commutative`, `Only commutative operators can be used in exclusion constraints.`},
					{"m WITH <->", "42809", `operator public.<->(money,money) is not a member of operator family "gist_cash_ops"`, `The exclusion operator must be related to the index operator class for the constraint.`},
					{"b gist_vbit_ops WITH =", "42809", `operator =(bit,bit) is not a member of operator family "gist_vbit_ops"`, `The exclusion operator must be related to the index operator class for the constraint.`},
				} {
					d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
					d.Detail = tc.detail
					s := fixture.ErrorDiagnostic(prefix+`ALTER TABLE cg_diag ADD CONSTRAINT cg_diag_retry EXCLUDE USING gist(`+tc.key+`)`, d)
					s.ErrorStage = "execute"
					for _, stmt := range []fixture.Step{s, fixture.Prepared(s)} {
						run(stmt)
						stable(run)
						run(amCount(`SELECT count(*) FROM pg_constraint WHERE conrelid=$1::oid AND conname='cg_diag_retry'`, 0, table))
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
			runTx(fixture.Exec(`SAVEPOINT before_cg_late`, 0))
			ls := fixture.ErrorDiagnostic(late, lateErr)
			ls.ErrorStage = "execute"
			runTx(ls)
			runTx(fixture.Exec(`ROLLBACK TO SAVEPOINT before_cg_late`, 0))
			stable(runTx)
			runTx(fixture.Exec(`RELEASE SAVEPOINT before_cg_late`, 0))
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
					t.Fatalf("pre-canceled compound index creation: result=%v err=%v", result, err)
				}
				stable(run)
			}

			// Reuse failed index name cleanly.
			run(fixture.Prepared(fixture.Exec(good, 0)))
			run(fixture.Exec(`DROP INDEX cg_diag_retry`, 0))
			stable(run)
		})
	})

	t.Run("install_collisions", func(t *testing.T) {
		classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			_, run := classConn(t, p, b)
			run(fixture.Exec("CREATE FUNCTION public.cg_cash_dist(money,money) RETURNS money LANGUAGE sql IMMUTABLE AS 'SELECT $1'", 0))
			for _, tc := range []struct{ create, drop, code, message, detail, context string }{
				{
					"CREATE OPERATOR public.<-> (LEFTARG=money,RIGHTARG=money,FUNCTION=public.cg_cash_dist)",
					"DROP OPERATOR public.<-> (money,money)",
					"42723", "operator <-> already exists", "",
					"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = money,\n\tRIGHTARG = money,\n\tPROCEDURE = cash_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 94",
				},
				{
					"CREATE OPERATOR CLASS public.cg_default DEFAULT FOR TYPE money USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.cg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_cash_ops" be default for type money`, `Operator class "cg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_cash_ops
DEFAULT FOR TYPE money USING gist
AS
	OPERATOR	1	< ,
	OPERATOR	2	<= ,
	OPERATOR	3	= ,
	OPERATOR	4	>= ,
	OPERATOR	5	> ,
	FUNCTION	1	gbt_cash_consistent (internal, money, int2, oid, internal),
	FUNCTION	2	gbt_cash_union (internal, internal),
	FUNCTION	3	gbt_cash_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_cash_penalty (internal, internal, internal),
	FUNCTION	6	gbt_cash_picksplit (internal, internal),
	FUNCTION	7	gbt_cash_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.2.sql", near line 1103`,
				},
				{
					"CREATE OPERATOR CLASS public.cg_default DEFAULT FOR TYPE bit USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.cg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_bit_ops" be default for type pg_catalog.bit`, `Operator class "cg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_bit_ops
DEFAULT FOR TYPE bit USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
	FUNCTION	1	gbt_bit_consistent (internal, bit, int2, oid, internal),
	FUNCTION	2	gbt_bit_union (internal, internal),
	FUNCTION	3	gbt_bit_compress (internal),
	FUNCTION	4	gbt_var_decompress (internal),
	FUNCTION	5	gbt_bit_penalty (internal, internal, internal),
	FUNCTION	6	gbt_bit_picksplit (internal, internal),
	FUNCTION	7	gbt_bit_same (gbtreekey_var, gbtreekey_var, internal),
	STORAGE			gbtreekey_var"
extension script file "btree_gist--1.2.sql", near line 1445`,
				},
				{
					"CREATE OPERATOR CLASS public.cg_default DEFAULT FOR TYPE varbit USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.cg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_vbit_ops" be default for type varbit`, `Operator class "cg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_vbit_ops
DEFAULT FOR TYPE varbit USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
	FUNCTION	1	gbt_bit_consistent (internal, bit, int2, oid, internal),
	FUNCTION	2	gbt_bit_union (internal, internal),
	FUNCTION	3	gbt_bit_compress (internal),
	FUNCTION	4	gbt_var_decompress (internal),
	FUNCTION	5	gbt_bit_penalty (internal, internal, internal),
	FUNCTION	6	gbt_bit_picksplit (internal, internal),
	FUNCTION	7	gbt_bit_same (gbtreekey_var, gbtreekey_var, internal),
	STORAGE			gbtreekey_var"
extension script file "btree_gist--1.2.sql", near line 1468`,
				},
				{
					"CREATE OPERATOR CLASS public.cg_default DEFAULT FOR TYPE anyenum USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.cg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_enum_ops" be default for type anyenum`, `Operator class "cg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_enum_ops
DEFAULT FOR TYPE anyenum USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
	FUNCTION	1	gbt_enum_consistent (internal, anyenum, int2, oid, internal),
	FUNCTION	2	gbt_enum_union (internal, internal),
	FUNCTION	3	gbt_enum_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_enum_penalty (internal, internal, internal),
	FUNCTION	6	gbt_enum_picksplit (internal, internal),
	FUNCTION	7	gbt_enum_same (gbtreekey8, gbtreekey8, internal),
	STORAGE		gbtreekey8"
extension script file "btree_gist--1.4--1.5.sql", near line 50`,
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
					run(amCount("SELECT count(*) FROM pg_opclass WHERE opcname IN "+compoundGiSTClassNames, 0))
				}
				run(fixture.Exec(tc.drop, 0))
			}
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		})
	})
}
