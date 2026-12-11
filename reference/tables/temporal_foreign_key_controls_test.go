package reference_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceTemporalForeignKeyControls(t *testing.T) {
	temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE p_r(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
			"CREATE TABLE c_r(id INT, valid_at int4range, CONSTRAINT c_r_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_r(id, PERIOD valid_at) MATCH FULL DEFERRABLE INITIALLY DEFERRED)",
			"CREATE TABLE p_m(id INT, valid_at int4multirange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
			"CREATE TABLE c_m(id INT, valid_at int4multirange, CONSTRAINT c_m_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_m(id, PERIOD valid_at))",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO p_r VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
		run(fixture.Exec("INSERT INTO c_r VALUES(1,'[2,4)')", 1))
		run(fixture.Exec("INSERT INTO p_m VALUES(1,'{[1,3)}'),(1,'{[3,5)}')", 2))
		run(fixture.Exec("INSERT INTO c_m VALUES(1,'{[2,4)}')", 1))

		verify := func() {
			run(fixture.Select(
				"SELECT conname, conperiod, pg_get_constraintdef(oid) AS def FROM pg_constraint WHERE conname IN ('c_r_fk','c_m_fk') ORDER BY conname",
				[]string{"conname", "conperiod", "def"}, []string{"NAME", "BOOL", "TEXT"},
				[][]any{
					{"c_m_fk", true, "FOREIGN KEY (id, PERIOD valid_at) REFERENCES p_m(id, PERIOD valid_at)"},
					{"c_r_fk", true, "FOREIGN KEY (id, PERIOD valid_at) REFERENCES p_r(id, PERIOD valid_at) MATCH FULL DEFERRABLE INITIALLY DEFERRED"},
				},
			))
			run(fixture.Select(
				"SELECT u.ord::int AS ord, u.op::regoperator::text AS op FROM pg_constraint c, LATERAL unnest(c.conpfeqop) WITH ORDINALITY AS u(op, ord) WHERE c.conname='c_r_fk' ORDER BY u.ord",
				[]string{"ord", "op"}, []string{"INT4", "TEXT"},
				[][]any{{int64(1), "=(integer,integer)"}, {int64(2), "&&(anyrange,anyrange)"}},
			))
			run(fixture.Select("SELECT id, valid_at FROM c_r", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "[2,4)"}}))
			run(fixture.Select("SELECT id, valid_at::text AS valid_at, pg_typeof(valid_at)::text AS typ FROM c_m",
				[]string{"id", "valid_at", "typ"}, []string{"INT4", "TEXT", "TEXT"},
				[][]any{{int64(1), "{[2,4)}", "int4multirange"}}))
			run(fixture.ForeignKeyFail("INSERT INTO c_r VALUES(1,'[2,6)')",
				fixture.ForeignKeyChild("c_r", "c_r_fk", `Key (id, valid_at)=(1, [2,6)) is not present in table "p_r".`), false))
			run(fixture.ForeignKeyFail("DELETE FROM p_r WHERE id=1 AND valid_at='[1,3)'",
				fixture.ForeignKeyParent("p_r", "c_r", "c_r_fk", `Key (id, valid_at)=(1, [1,3)) is still referenced from table "c_r".`), false))
		}
		verify()

		if b.PG {
			return
		}

		// Native Dump -> Reset -> Restore -> redump roundtrip.
		foreignKeyRoundtrip(t, p)
		verify()

		// Adjacent child insert still works post-restore.
		run(fixture.Exec("INSERT INTO c_r VALUES(1,'[1,5)')", 1))
		run(fixture.Exec("DELETE FROM c_r WHERE valid_at='[1,5)'", 1))

		// Failed/canceled Restore must leave target rows, constraints, and OIDs untouched.
		var before bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &before); err != nil {
			t.Fatal(err)
		}
		var origOID int64
		if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_constraint WHERE conname='c_r_fk'").Scan(&origOID); err != nil || origOID <= 0 {
			t.Fatal(origOID, err)
		}

		badScript := "CREATE EXTENSION btree_gist; CREATE TABLE p_r(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS)); CREATE TABLE c_r(id INT, valid_at int4range, CONSTRAINT c_r_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_r(id, PERIOD valid_at)); INSERT INTO p_r VALUES(1,'[1,3)'); INSERT INTO c_r VALUES(1,'[2,4)');"
		wantErr := fixture.ForeignKeyChild("c_r", "c_r_fk", `Key (id, valid_at)=(1, [2,4)) is not present in table "p_r".`)
		fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(badScript)), &wantErr)

		ctx, cancel := context.WithCancel(p.Ctx)
		cancel()
		if err := stuntgres.Restore(ctx, p.Native, bytes.NewReader(before.Bytes())); !errors.Is(err, context.Canceled) {
			t.Fatal("expected context.Canceled, got", err)
		}

		ioErr := errors.New("temporal FK restore input error")
		if err := stuntgres.Restore(p.Ctx, p.Native, foreignKeyFailedReader{ioErr}); !errors.Is(err, ioErr) {
			t.Fatal("expected ioErr, got", err)
		}

		var afterOID int64
		if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_constraint WHERE conname='c_r_fk'").Scan(&afterOID); err != nil || afterOID != origOID {
			t.Fatal("failed Restore changed constraint OID", origOID, afterOID, err)
		}
		var after bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &after); err != nil || !bytes.Equal(before.Bytes(), after.Bytes()) {
			t.Fatal("failed Restore mutated database state", err)
		}
		verify()
	})
}
