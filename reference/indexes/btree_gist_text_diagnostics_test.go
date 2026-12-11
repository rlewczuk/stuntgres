package reference_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTTextDiagnostics(t *testing.T) {
	const classStatement = `SQL statement "CREATE OPERATOR CLASS gist_%[1]s_ops
DEFAULT FOR TYPE %[1]s USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
`
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		// Keep columns compact so PostgreSQL creates no TOAST table on tg_diag.
		run(fixture.Exec(`CREATE TABLE tg_diag(id integer NOT NULL,t text,v varchar(16),c char(4),b bytea)`, 0))
		run(fixture.Prepared(fixture.Exec(`INSERT INTO tg_diag VALUES(1,'a','a','a','\x01'),(2,NULL,NULL,NULL,NULL),(3,'b','b','b','\x02')`, 3)))
		rows := fixture.Select(`SELECT id,t FROM tg_diag ORDER BY id`, []string{"id", "t"}, []string{"INT4", "TEXT"},
			[][]any{{int64(1), "a"}, {int64(2), nil}, {int64(3), "b"}})
		prefixes := []string{"", "/*é*/ "}

		for _, prefix := range prefixes {
			for _, tc := range []struct {
				keys, msg string
				hint      string
			}{
				{"t", `data type text has no default operator class for access method "gist"`, compoundMissingDefaultHint},
				{"v", `data type character varying has no default operator class for access method "gist"`, compoundMissingDefaultHint},
				{"c", `data type character has no default operator class for access method "gist"`, compoundMissingDefaultHint},
				{"b", `data type bytea has no default operator class for access method "gist"`, compoundMissingDefaultHint},
				{"t gist_text_ops", `operator class "gist_text_ops" does not exist for access method "gist"`, ""},
				{"c gist_bpchar_ops", `operator class "gist_bpchar_ops" does not exist for access method "gist"`, ""},
				{"b gist_bytea_ops", `operator class "gist_bytea_ops" does not exist for access method "gist"`, ""},
			} {
				want := fixture.ControlsReferenceDiagnostic("42704", tc.msg)
				want.Hint = tc.hint
				s := fixture.ErrorDiagnostic(prefix+"CREATE INDEX tg_diag_retry ON tg_diag USING gist("+tc.keys+")", want)
				s.ErrorStage = "execute"
				for _, stmt := range []fixture.Step{s, fixture.Prepared(s)} {
					run(stmt)
					compoundIndexAbsent(run, "tg_diag", "tg_diag_retry", 0)
					run(rows)
				}
			}
		}

		// Default-class collisions during CREATE EXTENSION btree_gist.
		for _, tc := range []struct {
			typ, diagType, context string
		}{
			{"text", "text", fmt.Sprintf(classStatement, "text") + `	FUNCTION	1	gbt_text_consistent (internal, text, int2, oid, internal),
	FUNCTION	2	gbt_text_union (internal, internal),
	FUNCTION	3	gbt_text_compress (internal),
	FUNCTION	4	gbt_var_decompress (internal),
	FUNCTION	5	gbt_text_penalty (internal, internal, internal),
	FUNCTION	6	gbt_text_picksplit (internal, internal),
	FUNCTION	7	gbt_text_same (gbtreekey_var, gbtreekey_var, internal),
	STORAGE			gbtreekey_var"
extension script file "btree_gist--1.2.sql", near line 1242`},
			{"bpchar", "bpchar", fmt.Sprintf(classStatement, "bpchar") + `	FUNCTION	1	gbt_bpchar_consistent (internal, bpchar , int2, oid, internal),
	FUNCTION	2	gbt_text_union (internal, internal),
	FUNCTION	3	gbt_bpchar_compress (internal),
	FUNCTION	4	gbt_var_decompress (internal),
	FUNCTION	5	gbt_text_penalty (internal, internal, internal),
	FUNCTION	6	gbt_text_picksplit (internal, internal),
	FUNCTION	7	gbt_text_same (gbtreekey_var, gbtreekey_var, internal),
	STORAGE			gbtreekey_var"
extension script file "btree_gist--1.2.sql", near line 1265`},
			{"bytea", "bytea", fmt.Sprintf(classStatement, "bytea") + `	FUNCTION	1	gbt_bytea_consistent (internal, bytea, int2, oid, internal),
	FUNCTION	2	gbt_bytea_union (internal, internal),
	FUNCTION	3	gbt_bytea_compress (internal),
	FUNCTION	4	gbt_var_decompress (internal),
	FUNCTION	5	gbt_bytea_penalty (internal, internal, internal),
	FUNCTION	6	gbt_bytea_picksplit (internal, internal),
	FUNCTION	7	gbt_bytea_same (gbtreekey_var, gbtreekey_var, internal),
	STORAGE			gbtreekey_var"
extension script file "btree_gist--1.2.sql", near line 1324`},
		} {
			run(fixture.Exec("CREATE OPERATOR CLASS public.tg_default DEFAULT FOR TYPE "+tc.typ+" USING gist AS OPERATOR 1 pg_catalog.<", 0))
			d := fixture.ControlsReferenceDiagnostic("42710", `could not make operator class "gist_`+tc.typ+`_ops" be default for type `+tc.diagType)
			d.Detail = `Operator class "tg_default" already is the default.`
			d.Context = tc.context
			s := fixture.ErrorDiagnostic("CREATE EXTENSION btree_gist", d)
			s.ErrorStage = "execute"
			for _, attempt := range []fixture.Step{s, fixture.Prepared(s)} {
				run(attempt)
				run(amCount("SELECT count(*) FROM pg_extension WHERE extname='btree_gist'", 0))
			}
			run(fixture.Exec("DROP OPERATOR FAMILY public.tg_default USING gist CASCADE", 0))
		}

		run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
		run(fixture.Prepared(fixture.Exec(`CREATE INDEX tg_diag_retry ON tg_diag USING gist(t)`, 0)))
		run(fixture.Exec(`DROP INDEX tg_diag_retry`, 0))
		run(fixture.Exec(`CREATE INDEX tg_diag_prior ON tg_diag USING gist(t gist_text_ops)`, 0))

		const ids = `SELECT 'public.tg_diag'::regclass::oid::bigint,'public.tg_diag_prior'::regclass::oid::bigint,
 ct.oid::bigint,cb.oid::bigint FROM pg_opclass ct JOIN pg_opclass cb ON cb.opcnamespace=ct.opcnamespace AND cb.opcmethod=ct.opcmethod
 WHERE ct.opcnamespace='public'::regnamespace AND ct.opcmethod=783 AND ct.opcname='gist_text_ops' AND cb.opcname='gist_bytea_ops'`
		var table, prior, textClass, byteaClass int64
		if err := conn.QueryRowContext(p.Ctx, ids).Scan(&table, &prior, &textClass, &byteaClass); err != nil {
			t.Fatal(err)
		}
		probe := ginIDs(`SELECT id FROM tg_diag WHERE t <> $1::text ORDER BY id`, []int64{3}, "a")
		stable := func(step func(fixture.Step)) {
			step(fixture.Select(`SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='tg_diag_retry'`, []string{"relname"}, []string{"NAME"}, nil))
			step(fixture.Select(`SELECT indexname FROM pg_indexes WHERE schemaname='public' AND tablename='tg_diag' ORDER BY indexname`,
				[]string{"indexname"}, []string{"NAME"}, [][]any{{"tg_diag_prior"}}))
			step(fixture.Select(`SELECT i.indexrelid::bigint,c.relam::bigint,i.indclass[0]::bigint AS class,i.indkey::text,i.indisvalid,i.indisready,i.indislive
 FROM pg_index i LEFT JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indrelid=$1::oid`,
				[]string{"indexrelid", "relam", "class", "indkey", "indisvalid", "indisready", "indislive"}, []string{"INT8", "INT8", "INT8", "TEXT", "BOOL", "BOOL", "BOOL"},
				[][]any{{prior, int64(783), textClass, "2", true, true, true}}, table))
			step(fixture.Select(`SELECT d.objid::bigint,d.objsubid,d.refclassid::bigint,d.refobjid::bigint,d.refobjsubid,d.deptype
 FROM pg_depend d JOIN pg_class c ON c.oid=d.objid AND c.relkind='i' WHERE d.classid='pg_class'::regclass
 AND ((d.refclassid='pg_class'::regclass AND d.refobjid=$1::oid)
   OR (d.refclassid='pg_opclass'::regclass AND d.refobjid IN ($2::oid,$3::oid)))
 ORDER BY d.refclassid,d.refobjid,d.refobjsubid,d.objid,d.objsubid,d.deptype`,
				[]string{"objid", "objsubid", "refclassid", "refobjid", "refobjsubid", "deptype"}, []string{"INT8", "INT4", "INT8", "INT8", "INT4", "CHAR"},
				[][]any{{prior, int64(0), int64(1259), table, int64(2), "a"}, {prior, int64(0), int64(2616), textClass, int64(0), "n"}}, table, textClass, byteaClass))
			step(rows)
			step(probe)
		}
		const good = `CREATE INDEX tg_diag_retry ON tg_diag USING gist(t public.gist_text_ops,b public.gist_bytea_ops)`
		retry := func(prepared bool) {
			s := fixture.Exec(good, 0)
			s.Prepared = prepared
			run(s)
			both(fixture.Select(`SELECT c.oid<>$1::oid AS distinct_index,i.indrelid::bigint,i.indclass[0]::bigint AS first_class,
 i.indclass[1]::bigint AS second_class,i.indkey::text,i.indisvalid,i.indisready,i.indislive
 FROM pg_class c JOIN pg_index i ON i.indexrelid=c.oid WHERE c.oid='public.tg_diag_retry'::regclass`,
				[]string{"distinct_index", "indrelid", "first_class", "second_class", "indkey", "indisvalid", "indisready", "indislive"}, []string{"BOOL", "INT8", "INT8", "INT8", "TEXT", "BOOL", "BOOL", "BOOL"},
				[][]any{{true, table, textClass, byteaClass, "2 5", true, true, true}}, prior))
			run(fixture.Exec(`DROP INDEX tg_diag_retry`, 0))
		}
		const late = `CREATE INDEX tg_diag_retry ON tg_diag USING gist(t public.gist_text_ops,b public.gist_text_ops)`
		lateError := fixture.ControlsReferenceDiagnostic("42804", `operator class "public.gist_text_ops" does not accept data type bytea`)
		stable(run)

		for _, prefix := range prefixes {
			for _, tc := range []struct {
				query, code, message string
			}{
				{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(v gist_varchar_ops)`, "42704", `operator class "gist_varchar_ops" does not exist for access method "gist"`},
				{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(c gist_text_ops)`, "42804", `operator class "gist_text_ops" does not accept data type character`},
				{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(b gist_text_ops)`, "42804", `operator class "gist_text_ops" does not accept data type bytea`},
				{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(t gist_bytea_ops)`, "42804", `operator class "gist_bytea_ops" does not accept data type text`},
				{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(b COLLATE "C")`, "42804", `collations are not supported by type bytea`},
				{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(t public.gist_text_ops (siglen=32))`, "22023", `operator class public.gist_text_ops has no options`},
				{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(t DESC)`, "0A000", `access method "gist" does not support ASC/DESC options`},
				{`CREATE INDEX tg_diag_retry ON tg_diag USING gist(t NULLS FIRST)`, "0A000", `access method "gist" does not support NULLS FIRST/LAST options`},
				{`CREATE UNIQUE INDEX tg_diag_retry ON tg_diag USING gist(t)`, "0A000", `access method "gist" does not support unique indexes`},
				{late, lateError.Code, lateError.Message},
			} {
				s := fixture.ErrorDiagnostic(prefix+tc.query, fixture.ControlsReferenceDiagnostic(tc.code, tc.message))
				s.ErrorStage = "execute"
				for _, stmt := range []fixture.Step{s, fixture.Prepared(s)} {
					run(stmt)
					stable(run)
					if tc.query == late {
						retry(stmt.Prepared)
					}
				}
			}
			// Explicit absence of <-> distance operator on text, varchar, char, bytea.
			scalarGiSTMissingOperator(run, prefix, `SELECT 'a'::text <-> 'b'::text`, "text", 18)
			scalarGiSTMissingOperator(run, prefix, `SELECT 'a'::varchar <-> 'b'::varchar`, "character varying", 21)
			scalarGiSTMissingOperator(run, prefix, `SELECT 'a'::char(2) <-> 'b'::char(2)`, "character", 21)
			scalarGiSTMissingOperator(run, prefix, `SELECT '\x01'::bytea <-> '\x02'::bytea`, "bytea", 22)

			for _, tc := range []struct{ key, code, message, detail string }{
				{"t WITH <", "42809", `operator <(text,text) is not commutative`, `Only commutative operators can be used in exclusion constraints.`},
				{"t gist_bpchar_ops WITH =", "42809", `operator =(text,text) is not a member of operator family "gist_bpchar_ops"`, `The exclusion operator must be related to the index operator class for the constraint.`},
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

		// Savepoint rollback atomicity on late multi-key failure.
		tx, err := conn.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		runTx := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, tx, b.Recorder, s) }
		for _, prepared := range []bool{false, true} {
			runTx(fixture.Exec(`SAVEPOINT before_late_key`, 0))
			s := fixture.ErrorDiagnostic(late, lateError)
			s.ErrorStage, s.Prepared = "execute", prepared
			runTx(s)
			aborted := fixture.ErrorDiagnostic(`SELECT 1`, fixture.ControlsReferenceDiagnostic("25P02", `current transaction is aborted, commands ignored until end of transaction block`))
			aborted.SelectRows, aborted.ErrorStage = true, "execute"
			runTx(aborted)
			runTx(fixture.Exec(`ROLLBACK TO SAVEPOINT before_late_key`, 0))
			stable(runTx)
			runTx(fixture.Exec(`RELEASE SAVEPOINT before_late_key`, 0))
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		stable(run)
		if !b.PG {
			ctx, cancel := context.WithCancel(p.Ctx)
			cancel()
			result, err := conn.ExecContext(ctx, good)
			var state interface{ SQLState() string }
			if result != nil || !errors.Is(err, context.Canceled) || errors.As(err, &state) {
				t.Fatalf("pre-canceled index creation: result=%v err=%v", result, err)
			}
			stable(run)
		}
		retry(true)
	})
}
