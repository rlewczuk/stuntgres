package reference_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTScalarDiagnostics(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		// The numeric typmod bounds the row width, so PostgreSQL creates no TOAST
		// table and every dependency on sg_diag below belongs to an index.
		run(fixture.Exec(`CREATE TABLE sg_diag(id integer NOT NULL,i integer,s smallint,n numeric(6,2))`, 0))
		run(fixture.Prepared(fixture.Exec(`INSERT INTO sg_diag(id,i,s) VALUES(1,0,-32768),(2,NULL,NULL),(3,7,32767)`, 3)))
		rows := fixture.Select(`SELECT id,i,s FROM sg_diag ORDER BY id`, []string{"id", "i", "s"}, []string{"INT4", "INT4", "INT2"},
			[][]any{{int64(1), int64(0), int64(-32768)}, {int64(2), nil, nil}, {int64(3), int64(7), int64(32767)}})
		prefixes := []string{"", "/*é*/ "}
		missingDefault := fixture.ControlsReferenceDiagnostic("42704", `data type integer has no default operator class for access method "gist"`)
		missingDefault.Hint = compoundMissingDefaultHint
		for _, prefix := range prefixes {
			for _, tc := range []struct {
				keys string
				want fixture.Diagnostic
			}{
				{"i gist_int4_ops", fixture.ControlsReferenceDiagnostic("42704", `operator class "gist_int4_ops" does not exist for access method "gist"`)},
				{"i", missingDefault},
			} {
				s := fixture.ErrorDiagnostic(prefix+"CREATE INDEX sg_diag_retry ON sg_diag USING gist("+tc.keys+")", tc.want)
				s.ErrorStage = "execute"
				for _, stmt := range []fixture.Step{s, fixture.Prepared(s)} {
					run(stmt)
					compoundIndexAbsent(run, "sg_diag", "sg_diag_retry", 0)
					run(rows)
				}
			}
			scalarGiSTMissingOperator(run, prefix, `SELECT 3 <-> 2`, "integer", 10)
		}
		run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
		// This name failed both before and after a successful utility Prepare.
		run(fixture.Prepared(fixture.Exec(`CREATE INDEX sg_diag_retry ON sg_diag USING gist(i)`, 0)))
		run(fixture.Exec(`DROP INDEX sg_diag_retry`, 0))
		run(fixture.Exec(`CREATE INDEX sg_diag_prior ON sg_diag USING gist(i gist_int4_ops)`, 0))

		const ids = `SELECT 'public.sg_diag'::regclass::oid::bigint,'public.sg_diag_prior'::regclass::oid::bigint,
 c4.oid::bigint,c2.oid::bigint FROM pg_opclass c4 JOIN pg_opclass c2 ON c2.opcnamespace=c4.opcnamespace AND c2.opcmethod=c4.opcmethod
 WHERE c4.opcnamespace='public'::regnamespace AND c4.opcmethod=783 AND c4.opcname='gist_int4_ops' AND c2.opcname='gist_int2_ops'`
		var table, prior, int4Class, int2Class int64
		if err := conn.QueryRowContext(p.Ctx, ids).Scan(&table, &prior, &int4Class, &int2Class); err != nil {
			t.Fatal(err)
		}
		if table <= 0 || prior <= 0 || table == prior || int4Class <= 0 || int2Class <= 0 || int4Class == int2Class {
			t.Fatalf("invalid identity: table=%d prior=%d int4_opclass=%d int2_opclass=%d", table, prior, int4Class, int2Class)
		}
		probe := ginIDs(`SELECT id FROM sg_diag WHERE i <> $1::integer ORDER BY id`, []int64{3}, 0)
		stable := func(step func(fixture.Step)) {
			step(fixture.Select(`SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='sg_diag_retry'`, []string{"relname"}, []string{"NAME"}, nil))
			step(fixture.Select(`SELECT indexname FROM pg_indexes WHERE schemaname='public' AND tablename='sg_diag' ORDER BY indexname`,
				[]string{"indexname"}, []string{"NAME"}, [][]any{{"sg_diag_prior"}}))
			step(fixture.Select(`SELECT i.indexrelid::bigint,c.relam::bigint,i.indclass[0]::bigint AS class,i.indkey::text,i.indisvalid,i.indisready,i.indislive
 FROM pg_index i LEFT JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indrelid=$1::oid`,
				[]string{"indexrelid", "relam", "class", "indkey", "indisvalid", "indisready", "indislive"}, []string{"INT8", "INT8", "INT8", "TEXT", "BOOL", "BOOL", "BOOL"},
				[][]any{{prior, int64(783), int4Class, "2", true, true, true}}, table))
			// Follow the referenced table and classes, not a join on the failed name:
			// a leaked dependency must be visible even if no pg_class row survived.
			step(fixture.Select(`SELECT d.objid::bigint,d.objsubid,d.refclassid::bigint,d.refobjid::bigint,d.refobjsubid,d.deptype
 FROM pg_depend d WHERE d.classid='pg_class'::regclass
 AND ((d.refclassid='pg_class'::regclass AND d.refobjid=$1::oid)
   OR (d.refclassid='pg_opclass'::regclass AND d.refobjid IN ($2::oid,$3::oid)))
 ORDER BY d.refclassid,d.refobjid,d.refobjsubid,d.objid,d.objsubid,d.deptype`,
				[]string{"objid", "objsubid", "refclassid", "refobjid", "refobjsubid", "deptype"}, []string{"INT8", "INT4", "INT8", "INT8", "INT4", "CHAR"},
				[][]any{{prior, int64(0), int64(1259), table, int64(2), "a"}, {prior, int64(0), int64(2616), int4Class, int64(0), "n"}}, table, int4Class, int2Class))
			step(rows)
			step(probe)
		}
		const good = `CREATE INDEX sg_diag_retry ON sg_diag USING gist(i public.gist_int4_ops,s public.gist_int2_ops)`
		retry := func(prepared bool) {
			s := fixture.Exec(good, 0)
			s.Prepared = prepared
			run(s)
			both(fixture.Select(`SELECT c.oid<>$1::oid AS distinct_index,i.indrelid::bigint,i.indclass[0]::bigint AS first_class,
 i.indclass[1]::bigint AS second_class,i.indkey::text,i.indisvalid,i.indisready,i.indislive
 FROM pg_class c JOIN pg_index i ON i.indexrelid=c.oid WHERE c.oid='public.sg_diag_retry'::regclass`,
				[]string{"distinct_index", "indrelid", "first_class", "second_class", "indkey", "indisvalid", "indisready", "indislive"}, []string{"BOOL", "INT8", "INT8", "INT8", "TEXT", "BOOL", "BOOL", "BOOL"},
				[][]any{{true, table, int4Class, int2Class, "2 3", true, true, true}}, prior))
			run(fixture.Exec(`DROP INDEX sg_diag_retry`, 0))
		}
		const late = `CREATE INDEX sg_diag_retry ON sg_diag USING gist(i public.gist_int4_ops,s public.gist_int4_ops)`
		lateError := fixture.ControlsReferenceDiagnostic("42804", `operator class "public.gist_int4_ops" does not accept data type smallint`)
		stable(run)
		for _, prefix := range prefixes {
			for _, tc := range []struct {
				query, code, message string
			}{
				{`CREATE INDEX sg_diag_retry ON sg_diag USING gist(i gist_int2_ops)`, "42804", `operator class "gist_int2_ops" does not accept data type integer`},
				{`CREATE INDEX sg_diag_retry ON sg_diag USING btree(i gist_int4_ops)`, "42704", `operator class "gist_int4_ops" does not exist for access method "btree"`},
				{`CREATE INDEX sg_diag_retry ON sg_diag USING gist(i public.gist_int4_ops (siglen=32))`, "22023", `operator class public.gist_int4_ops has no options`},
				{`CREATE INDEX sg_diag_retry ON sg_diag USING gist(i DESC)`, "0A000", `access method "gist" does not support ASC/DESC options`},
				{`CREATE UNIQUE INDEX sg_diag_retry ON sg_diag USING gist(i)`, "0A000", `access method "gist" does not support unique indexes`},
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
			scalarGiSTMissingOperator(run, prefix, `SELECT true <-> false`, "boolean", 13)
			for _, tc := range []struct{ key, code, message, detail string }{
				{"i WITH <", "42809", `operator <(integer,integer) is not commutative`, `Only commutative operators can be used in exclusion constraints.`},
				{"i WITH <->", "42809", `operator public.<->(integer,integer) is not a member of operator family "gist_int4_ops"`, `The exclusion operator must be related to the index operator class for the constraint.`},
				{"n WITH <->", "42883", `operator requires run-time type coercion: numeric <-> numeric`, ""},
			} {
				d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
				d.Detail = tc.detail
				s := fixture.ErrorDiagnostic(prefix+`ALTER TABLE sg_diag ADD CONSTRAINT sg_diag_retry EXCLUDE USING gist(`+tc.key+`)`, d)
				s.ErrorStage = "execute"
				for _, stmt := range []fixture.Step{s, fixture.Prepared(s)} {
					run(stmt)
					stable(run)
					run(amCount(`SELECT count(*) FROM pg_constraint WHERE conrelid=$1::oid AND conname='sg_diag_retry'`, 0, table))
				}
			}
		}
		run(fixture.Prepared(fixture.Exec(`ALTER TABLE sg_diag ADD CONSTRAINT sg_diag_retry EXCLUDE USING gist(i WITH =)`, 0)))
		run(fixture.Exec(`ALTER TABLE sg_diag DROP CONSTRAINT sg_diag_retry`, 0))
		both(rows)
		both(probe)

		for _, prefix := range prefixes {
			// Parameters keep arithmetic out of Prepare and let the very same
			// statement prove recovery after an execution error.
			q := prefix + `SELECT $1::integer <-> $2::integer AS d`
			d := fixture.ControlsReferenceDiagnostic("22003", `integer out of range`)
			s := fixture.ErrorDiagnostic(q, d, int64(-2147483648), 0)
			s.SelectRows, s.ErrorStage = true, "execute"
			both(s)
			held := classHeld(t, p, conn, q)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"d"}, []string{"INT4"}, [][]any{{int64(5)}}, 7, 2))
		}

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

func scalarGiSTMissingOperator(run func(fixture.Step), prefix, query, typ string, position int) {
	d := fixture.ControlsReferenceDiagnostic("42883", "operator does not exist: "+typ+" <-> "+typ)
	d.Hint = compoundOperatorHint
	if prefix != "" {
		position += 6 // /*é*/ plus one space, in characters, not bytes
	}
	d.Position = fixture.Position(position)
	s := fixture.ErrorDiagnostic(prefix+query, d)
	s.SelectRows, s.ErrorStage = true, "execute"
	run(s)
	s.Prepared, s.ErrorStage = true, "prepare"
	run(s)
}
