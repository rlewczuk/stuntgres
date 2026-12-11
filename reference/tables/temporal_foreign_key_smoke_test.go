package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTemporalForeignKeyFeatureSmoke(t *testing.T) {
	temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		run(fixture.Exec("CREATE TABLE parent(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
		run(fixture.Exec("CREATE TABLE child(id int4, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES parent(id, PERIOD valid_at))", 0))
		run(fixture.Exec("INSERT INTO parent VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
		run(fixture.Prepared(fixture.Exec("INSERT INTO child VALUES($1,$2)", 1, 1, "[2,4)")))

		// Forbidden action rejected with 0A000.
		run(fixture.ForeignKeyFail(
			"CREATE TABLE child_bad(id int4, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES parent(id, PERIOD valid_at) ON DELETE CASCADE)",
			fixture.ForeignKeyError("0A000", "unsupported ON DELETE action for foreign key constraint using PERIOD", "", "", ""),
			false,
		))

		verify := func() {
			run(fixture.ForeignKeyFail("INSERT INTO child VALUES(1,'[2,6)')",
				fixture.ForeignKeyChild("child", "child_id_valid_at_fkey", `Key (id, valid_at)=(1, [2,6)) is not present in table "parent".`), false))
			run(fixture.ForeignKeyFail("INSERT INTO child VALUES(1,'empty')",
				fixture.ForeignKeyChild("child", "child_id_valid_at_fkey", `Key (id, valid_at)=(1, empty) is not present in table "parent".`), false))
			run(fixture.ForeignKeyFail("DELETE FROM parent WHERE valid_at='[1,3)'",
				fixture.ForeignKeyParent("parent", "child", "child_id_valid_at_fkey", `Key (id, valid_at)=(1, [1,3)) is still referenced from table "child".`), false))

			run(fixture.Select("SELECT id, valid_at FROM child ORDER BY id, lower(valid_at), upper(valid_at)",
				[]string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "[2,4)"}}))
			run(fixture.Select("SELECT id, valid_at FROM parent ORDER BY id, lower(valid_at), upper(valid_at)",
				[]string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "[1,3)"}, {int64(1), "[3,5)"}}))
			run(fixture.Select(
				"SELECT conperiod, pg_get_constraintdef(oid) AS def FROM pg_constraint WHERE conname='child_id_valid_at_fkey'",
				[]string{"conperiod", "def"}, []string{"BOOL", "TEXT"},
				[][]any{{true, "FOREIGN KEY (id, PERIOD valid_at) REFERENCES parent(id, PERIOD valid_at)"}},
			))
			run(fixture.Select(
				"SELECT u.ord::int AS ord, u.op::regoperator::text AS op FROM pg_constraint c, LATERAL unnest(c.conpfeqop) WITH ORDINALITY AS u(op, ord) WHERE c.conname='child_id_valid_at_fkey' ORDER BY u.ord",
				[]string{"ord", "op"}, []string{"INT4", "TEXT"},
				[][]any{{int64(1), "=(integer,integer)"}, {int64(2), "&&(anyrange,anyrange)"}},
			))
		}
		verify()

		if !b.PG {
			foreignKeyRoundtrip(t, p)
			verify()
		}
	})
}
