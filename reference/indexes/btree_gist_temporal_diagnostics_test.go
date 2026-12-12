package reference_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTTemporalDiagnostics(t *testing.T) {
	t.Run("index_and_exclusion", func(t *testing.T) {
		classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			conn, run := classConn(t, p, b)
			both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
			run(fixture.Exec(`SET TimeZone='UTC'`, 0))
			run(fixture.Exec(`CREATE TABLE tg_diag(id integer NOT NULL,d date,tm time,tz timetz,ts timestamp,tstz timestamptz,iv interval)`, 0))
			run(fixture.Prepared(fixture.Exec(`INSERT INTO tg_diag VALUES(1,'2026-01-01','12:00:00','10:00:00+00','2026-01-01 00:00:00','2026-01-01 00:00:00+00','1 day'),(2,NULL,NULL,NULL,NULL,NULL,NULL)`, 2)))
			rows := ginIDs(`SELECT id FROM tg_diag ORDER BY id`, []int64{1, 2})

			// Pre-install: all 6 temporal types reject default GiST index creation with 42704 + Hint.
			for _, tc := range []struct{ col, typeName string }{
				{"d", "date"},
				{"tm", "time without time zone"},
				{"tz", "time with time zone"},
				{"ts", "timestamp without time zone"},
				{"tstz", "timestamp with time zone"},
				{"iv", "interval"},
			} {
				d := fixture.ControlsReferenceDiagnostic("42704", `data type `+tc.typeName+` has no default operator class for access method "gist"`)
				d.Hint = compoundMissingDefaultHint
				s := fixture.ErrorDiagnostic(`CREATE INDEX tg_diag_retry ON tg_diag USING gist(`+tc.col+`)`, d)
				s.ErrorStage = "execute"
				both(s)
				compoundIndexAbsent(run, "tg_diag", "tg_diag_retry", 0)
			}

			run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
			run(fixture.Exec(`CREATE INDEX tg_diag_prior ON tg_diag USING gist(d gist_date_ops)`, 0))

			// timetz <-> timetz is explicitly absent (42883 + Hint + exact Position, plain and multibyte prefix).
			for _, prefix := range []string{"", "/*é*/ "} {
				q := prefix + "SELECT '10:00:00+00'::timetz <-> '11:00:00+01'::timetz"
				pos := utf8.RuneCountInString(q[:strings.Index(q, "<->")]) + 1
				d := fixture.Diagnostic{
					Code:     "42883",
					Message:  "operator does not exist: time with time zone <-> time with time zone",
					Position: fixture.Position(pos),
					Hint:     compoundOperatorHint,
				}
				btreeGiSTDistanceUnavailable(t, p, b, conn, q, d)
			}

			const idsSQL = `SELECT 'public.tg_diag'::regclass::oid::bigint,'public.tg_diag_prior'::regclass::oid::bigint,
 c1.oid::bigint,c2.oid::bigint FROM pg_opclass c1 JOIN pg_opclass c2 ON c2.opcnamespace=c1.opcnamespace AND c2.opcmethod=c1.opcmethod
 WHERE c1.opcnamespace='public'::regnamespace AND c1.opcmethod=783 AND c1.opcname='gist_date_ops' AND c2.opcname='gist_interval_ops'`
			var table, prior, dateClass, intvClass int64
			if err := conn.QueryRowContext(p.Ctx, idsSQL).Scan(&table, &prior, &dateClass, &intvClass); err != nil {
				t.Fatal(err)
			}
			stable := func(step func(fixture.Step)) {
				step(fixture.Select(`SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='tg_diag_retry'`, []string{"relname"}, []string{"NAME"}, nil))
				step(fixture.Select(`SELECT indexname FROM pg_indexes WHERE schemaname='public' AND tablename='tg_diag' ORDER BY indexname`,
					[]string{"indexname"}, []string{"NAME"}, [][]any{{"tg_diag_prior"}}))
				step(fixture.Select(`SELECT d.objid::bigint,d.objsubid,d.refclassid::bigint,d.refobjid::bigint,d.refobjsubid,d.deptype
 FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.deptype<>'i'
 AND ((d.refclassid='pg_class'::regclass AND d.refobjid=$1::oid)
   OR (d.refclassid='pg_opclass'::regclass AND d.refobjid IN ($2::oid,$3::oid)))
 ORDER BY d.refclassid,d.refobjid,d.refobjsubid,d.objid,d.objsubid,d.deptype`,
					[]string{"objid", "objsubid", "refclassid", "refobjid", "refobjsubid", "deptype"}, []string{"INT8", "INT4", "INT8", "INT8", "INT4", "CHAR"},
					[][]any{{prior, int64(0), int64(1259), table, int64(2), "a"}, {prior, int64(0), int64(2616), dateClass, int64(0), "n"}}, table, dateClass, intvClass))
				step(rows)
			}
			const good = `CREATE INDEX tg_diag_retry ON tg_diag USING gist(d public.gist_date_ops,iv public.gist_interval_ops)`
			const late = `CREATE INDEX tg_diag_retry ON tg_diag USING gist(d public.gist_date_ops,iv public.gist_date_ops)`
			lateErr := fixture.ControlsReferenceDiagnostic("42804", `operator class "public.gist_date_ops" does not accept data type interval`)
			stable(run)

			for _, prefix := range []string{"", "/*é*/ "} {
				for _, tc := range []struct{ query, code, message string }{
					{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(d gist_timestamp_ops)`, "42804", `operator class "gist_timestamp_ops" does not accept data type date`},
					{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(tm gist_timetz_ops)`, "42804", `operator class "gist_timetz_ops" does not accept data type time without time zone`},
					{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(ts gist_timestamptz_ops)`, "42804", `operator class "gist_timestamptz_ops" does not accept data type timestamp without time zone`},
					{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(iv gist_date_ops)`, "42804", `operator class "gist_date_ops" does not accept data type interval`},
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
					{"d WITH <", "42809", `operator <(date,date) is not commutative`, `Only commutative operators can be used in exclusion constraints.`},
					{"d WITH <->", "42809", `operator public.<->(date,date) is not a member of operator family "gist_date_ops"`, `The exclusion operator must be related to the index operator class for the constraint.`},
					{"ts WITH <->", "42809", `operator public.<->(timestamp without time zone,timestamp without time zone) is not a member of operator family "gist_timestamp_ops"`, `The exclusion operator must be related to the index operator class for the constraint.`},
				} {
					d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
					d.Detail = tc.detail
					s := fixture.ErrorDiagnostic(prefix+`ALTER TABLE tg_diag ADD CONSTRAINT tg_diag_retry EXCLUDE USING gist(`+tc.key+`)`, d)
					s.ErrorStage = "execute"
					for _, stmt := range []fixture.Step{s, fixture.Prepared(s)} {
						run(stmt)
						stable(run)
						run(amCount(`SELECT count(*) FROM pg_constraint WHERE conrelid=$1::oid AND conname='tg_diag_retry'`, 0, table))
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
			runTx(fixture.Exec(`SAVEPOINT before_tg_late`, 0))
			ls := fixture.ErrorDiagnostic(late, lateErr)
			ls.ErrorStage = "execute"
			runTx(ls)
			runTx(fixture.Exec(`ROLLBACK TO SAVEPOINT before_tg_late`, 0))
			stable(runTx)
			runTx(fixture.Exec(`RELEASE SAVEPOINT before_tg_late`, 0))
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
					t.Fatalf("pre-canceled temporal index creation: result=%v err=%v", result, err)
				}
				stable(run)
			}

			// Reuse failed index name cleanly.
			run(fixture.Prepared(fixture.Exec(good, 0)))
			run(fixture.Exec(`DROP INDEX tg_diag_retry`, 0))
			stable(run)
		})
	})

	t.Run("install_collisions", func(t *testing.T) {
		classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			_, run := classConn(t, p, b)
			for _, fn := range []string{
				"CREATE FUNCTION public.tg_date_dist(date,date) RETURNS int4 LANGUAGE sql IMMUTABLE AS 'SELECT 0'",
				"CREATE FUNCTION public.tg_time_dist(time,time) RETURNS interval LANGUAGE sql IMMUTABLE AS 'SELECT interval ''0'''",
				"CREATE FUNCTION public.tg_ts_dist(timestamp,timestamp) RETURNS interval LANGUAGE sql IMMUTABLE AS 'SELECT interval ''0'''",
				"CREATE FUNCTION public.tg_tstz_dist(timestamptz,timestamptz) RETURNS interval LANGUAGE sql IMMUTABLE AS 'SELECT interval ''0'''",
				"CREATE FUNCTION public.tg_intv_dist(interval,interval) RETURNS interval LANGUAGE sql IMMUTABLE AS 'SELECT interval ''0'''",
			} {
				run(fixture.Exec(fn, 0))
			}
			for _, tc := range []struct{ create, drop, code, message, detail, context string }{
				{
					"CREATE OPERATOR public.<-> (LEFTARG=date,RIGHTARG=date,FUNCTION=public.tg_date_dist)",
					"DROP OPERATOR public.<-> (date,date)",
					"42723", "operator <-> already exists", "",
					"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = date,\n\tRIGHTARG = date,\n\tPROCEDURE = date_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 106",
				},
				{
					"CREATE OPERATOR public.<-> (LEFTARG=interval,RIGHTARG=interval,FUNCTION=public.tg_intv_dist)",
					"DROP OPERATOR public.<-> (interval,interval)",
					"42723", "operator <-> already exists", "",
					"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = interval,\n\tRIGHTARG = interval,\n\tPROCEDURE = interval_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 178",
				},
				{
					"CREATE OPERATOR public.<-> (LEFTARG=time,RIGHTARG=time,FUNCTION=public.tg_time_dist)",
					"DROP OPERATOR public.<-> (time,time)",
					"42723", "operator <-> already exists", "",
					"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = time,\n\tRIGHTARG = time,\n\tPROCEDURE = time_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 202",
				},
				{
					"CREATE OPERATOR public.<-> (LEFTARG=timestamp,RIGHTARG=timestamp,FUNCTION=public.tg_ts_dist)",
					"DROP OPERATOR public.<-> (timestamp,timestamp)",
					"42723", "operator <-> already exists", "",
					"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = timestamp,\n\tRIGHTARG = timestamp,\n\tPROCEDURE = ts_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 214",
				},
				{
					"CREATE OPERATOR public.<-> (LEFTARG=timestamptz,RIGHTARG=timestamptz,FUNCTION=public.tg_tstz_dist)",
					"DROP OPERATOR public.<-> (timestamptz,timestamptz)",
					"42723", "operator <-> already exists", "",
					"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = timestamptz,\n\tRIGHTARG = timestamptz,\n\tPROCEDURE = tstz_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 226",
				},
				{
					"CREATE OPERATOR CLASS public.tg_default DEFAULT FOR TYPE timestamp USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.tg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_timestamp_ops" be default for type pg_catalog.timestamp`, `Operator class "tg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_timestamp_ops
DEFAULT FOR TYPE timestamp USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
	FUNCTION	1	gbt_ts_consistent (internal, timestamp, int2, oid, internal),
	FUNCTION	2	gbt_ts_union (internal, internal),
	FUNCTION	3	gbt_ts_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_ts_penalty (internal, internal, internal),
	FUNCTION	6	gbt_ts_picksplit (internal, internal),
	FUNCTION	7	gbt_ts_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.2.sql", near line 751`,
				},
				{
					"CREATE OPERATOR CLASS public.tg_default DEFAULT FOR TYPE timestamptz USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.tg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_timestamptz_ops" be default for type timestamptz`, `Operator class "tg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_timestamptz_ops
DEFAULT FOR TYPE timestamptz USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
	FUNCTION	1	gbt_tstz_consistent (internal, timestamptz, int2, oid, internal),
	FUNCTION	2	gbt_ts_union (internal, internal),
	FUNCTION	3	gbt_tstz_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_ts_penalty (internal, internal, internal),
	FUNCTION	6	gbt_ts_picksplit (internal, internal),
	FUNCTION	7	gbt_ts_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.2.sql", near line 775`,
				},
				{
					"CREATE OPERATOR CLASS public.tg_default DEFAULT FOR TYPE time USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.tg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_time_ops" be default for type pg_catalog.time`, `Operator class "tg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_time_ops
DEFAULT FOR TYPE time USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
	FUNCTION	1	gbt_time_consistent (internal, time, int2, oid, internal),
	FUNCTION	2	gbt_time_union (internal, internal),
	FUNCTION	3	gbt_time_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_time_penalty (internal, internal, internal),
	FUNCTION	6	gbt_time_picksplit (internal, internal),
	FUNCTION	7	gbt_time_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.2.sql", near line 857`,
				},
				{
					"CREATE OPERATOR CLASS public.tg_default DEFAULT FOR TYPE timetz USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.tg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_timetz_ops" be default for type timetz`, `Operator class "tg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_timetz_ops
DEFAULT FOR TYPE timetz USING gist
AS
	OPERATOR	1	<   ,
	OPERATOR	2	<=  ,
	OPERATOR	3	=   ,
	OPERATOR	4	>=  ,
	OPERATOR	5	>   ,
	FUNCTION	1	gbt_timetz_consistent (internal, timetz, int2, oid, internal),
	FUNCTION	2	gbt_time_union (internal, internal),
	FUNCTION	3	gbt_timetz_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_time_penalty (internal, internal, internal),
	FUNCTION	6	gbt_time_picksplit (internal, internal),
	FUNCTION	7	gbt_time_same (gbtreekey16, gbtreekey16, internal),
	STORAGE		gbtreekey16"
extension script file "btree_gist--1.2.sql", near line 881`,
				},
				{
					"CREATE OPERATOR CLASS public.tg_default DEFAULT FOR TYPE date USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.tg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_date_ops" be default for type date`, `Operator class "tg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_date_ops
DEFAULT FOR TYPE date USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
	FUNCTION	1	gbt_date_consistent (internal, date, int2, oid, internal),
	FUNCTION	2	gbt_date_union (internal, internal),
	FUNCTION	3	gbt_date_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_date_penalty (internal, internal, internal),
	FUNCTION	6	gbt_date_picksplit (internal, internal),
	FUNCTION	7	gbt_date_same (gbtreekey8, gbtreekey8, internal),
	STORAGE		gbtreekey8"
extension script file "btree_gist--1.2.sql", near line 952`,
				},
				{
					"CREATE OPERATOR CLASS public.tg_default DEFAULT FOR TYPE interval USING gist AS OPERATOR 1 pg_catalog.<",
					"DROP OPERATOR FAMILY public.tg_default USING gist CASCADE",
					"42710", `could not make operator class "gist_interval_ops" be default for type pg_catalog.interval`, `Operator class "tg_default" already is the default.`,
					`SQL statement "CREATE OPERATOR CLASS gist_interval_ops
DEFAULT FOR TYPE interval USING gist
AS
	OPERATOR	1	< ,
	OPERATOR	2	<= ,
	OPERATOR	3	= ,
	OPERATOR	4	>= ,
	OPERATOR	5	> ,
	FUNCTION	1	gbt_intv_consistent (internal, interval, int2, oid, internal),
	FUNCTION	2	gbt_intv_union (internal, internal),
	FUNCTION	3	gbt_intv_compress (internal),
	FUNCTION	4	gbt_intv_decompress (internal),
	FUNCTION	5	gbt_intv_penalty (internal, internal, internal),
	FUNCTION	6	gbt_intv_picksplit (internal, internal),
	FUNCTION	7	gbt_intv_same (gbtreekey32, gbtreekey32, internal),
	STORAGE		gbtreekey32"
extension script file "btree_gist--1.2.sql", near line 1030`,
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
					run(amCount("SELECT count(*) FROM pg_opclass WHERE opcname IN "+temporalGiSTClassNames, 0))
				}
				run(fixture.Exec(tc.drop, 0))
			}
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		})
	})
}
