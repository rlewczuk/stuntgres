package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTemporalForeignKeyLifecycleAndMetadata(t *testing.T) {
	t.Run("catalog_metadata_and_deparse", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE parent(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE child(id INT, valid_at int4range, CONSTRAINT child_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES parent(id, PERIOD valid_at))", 0))
			run(fixture.Exec("CREATE TABLE child_opts(id INT, valid_at int4range, CONSTRAINT child_opts_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES parent(id, PERIOD valid_at) MATCH FULL DEFERRABLE INITIALLY DEFERRED)", 0))
			run(fixture.Exec("CREATE TABLE parent_mr(id INT, valid_at int4multirange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE child_mr(id INT, valid_at int4multirange, CONSTRAINT child_mr_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES parent_mr(id, PERIOD valid_at))", 0))

			run(fixture.Select(
				"SELECT conname, contype, conperiod, convalidated, conindid > 0 AS has_index, pg_get_constraintdef(oid) AS def FROM pg_constraint WHERE conname IN ('child_fk','child_opts_fk','child_mr_fk') ORDER BY conname",
				[]string{"conname", "contype", "conperiod", "convalidated", "has_index", "def"},
				[]string{"NAME", "CHAR", "BOOL", "BOOL", "BOOL", "TEXT"},
				[][]any{
					{"child_fk", "f", true, true, true, "FOREIGN KEY (id, PERIOD valid_at) REFERENCES parent(id, PERIOD valid_at)"},
					{"child_mr_fk", "f", true, true, true, "FOREIGN KEY (id, PERIOD valid_at) REFERENCES parent_mr(id, PERIOD valid_at)"},
					{"child_opts_fk", "f", true, true, true, "FOREIGN KEY (id, PERIOD valid_at) REFERENCES parent(id, PERIOD valid_at) MATCH FULL DEFERRABLE INITIALLY DEFERRED"},
				},
			))

			// Verify conpfeqop, conppeqop, conffeqop operator names and operand types.
			for _, tc := range []struct {
				conname, rangeOp string
			}{
				{"child_fk", "&&(anyrange,anyrange)"},
				{"child_mr_fk", "&&(anymultirange,anymultirange)"},
			} {
				for _, col := range []string{"conpfeqop", "conppeqop", "conffeqop"} {
					run(fixture.Select(
						"SELECT u.ord::int AS ord, u.op::regoperator::text AS op FROM pg_constraint c, LATERAL unnest(c."+col+") WITH ORDINALITY AS u(op, ord) WHERE c.conname='"+tc.conname+"' ORDER BY u.ord",
						[]string{"ord", "op"}, []string{"INT4", "TEXT"},
						[][]any{
							{int64(1), "=(integer,integer)"},
							{int64(2), tc.rangeOp},
						},
					))
				}
			}
		})
	})

	t.Run("deferrability", func(t *testing.T) {
		fixture.DeferredConstraintScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step)) {
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT c_def_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at) DEFERRABLE INITIALLY DEFERRED)", 0))

			// Child inserted before parents; coverage supplied before COMMIT.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Prepared(fixture.Exec("INSERT INTO c VALUES($1,$2)", 1, 1, "[2,4)")))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
			run(fixture.Exec("COMMIT", 0))

			// Parent deleted temporarily and restored before COMMIT.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("DELETE FROM p WHERE id=1 AND valid_at='[1,3)'", 1))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)')", 1))
			run(fixture.Exec("COMMIT", 0))

			// Unresolved gap fails 23503 at SET CONSTRAINTS ... IMMEDIATE.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("INSERT INTO c VALUES(1,'[2,6)')", 1))
			run(fixture.ForeignKeyFail("SET CONSTRAINTS c_def_fk IMMEDIATE",
				fixture.ForeignKeyChild("c", "c_def_fk", `Key (id, valid_at)=(1, [2,6)) is not present in table "p".`), false))
			run(fixture.Exec("ROLLBACK", 0))

			// Unresolved parent delete fails 23503 at COMMIT.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("DELETE FROM p WHERE id=1 AND valid_at='[1,3)'", 1))
			run(fixture.ForeignKeyFail("COMMIT",
				fixture.ForeignKeyParent("p", "c", "c_def_fk", `Key (id, valid_at)=(1, [1,3)) is still referenced from table "c".`), false))

			run(fixture.Select("SELECT id, valid_at FROM c ORDER BY lower(valid_at), upper(valid_at)",
				[]string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "[2,4)"}}))
			run(fixture.Select("SELECT id, valid_at FROM p ORDER BY lower(valid_at), upper(valid_at)",
				[]string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "[1,3)"}, {int64(1), "[3,5)"}}))
		})
	})

	t.Run("not_valid_and_validate", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c(id INT, valid_at int4range)", 0))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)')", 1))
			run(fixture.Exec("INSERT INTO c VALUES(1,'[5,7)')", 1))

			// Validated ADD CONSTRAINT catches partially overlapping [2,4) against [1,3).
			run(fixture.Exec("CREATE TABLE c_partial(id INT, valid_at int4range)", 0))
			run(fixture.Exec("INSERT INTO c_partial VALUES(1,'[2,4)')", 1))
			run(fixture.ForeignKeyFail("ALTER TABLE c_partial ADD CONSTRAINT c_part_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at)",
				fixture.ForeignKeyChild("c_partial", "c_part_fk", `Key (id, valid_at)=(1, [2,4)) is not present in table "p".`), false))

			run(fixture.Exec("ALTER TABLE c ADD CONSTRAINT c_nv_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at) NOT VALID", 0))
			run(fixture.Select("SELECT convalidated, pg_get_constraintdef(oid) AS def FROM pg_constraint WHERE conname='c_nv_fk'",
				[]string{"convalidated", "def"}, []string{"BOOL", "TEXT"},
				[][]any{{false, "FOREIGN KEY (id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at) NOT VALID"}}))

			// New uncovered writes are still enforced immediately.
			run(fixture.ForeignKeyFail("INSERT INTO c VALUES(1,'[2,5)')",
				fixture.ForeignKeyChild("c", "c_nv_fk", `Key (id, valid_at)=(1, [2,5)) is not present in table "p".`), false))

			// VALIDATE fails while [5,7) is uncovered.
			run(fixture.ForeignKeyFail("ALTER TABLE c VALIDATE CONSTRAINT c_nv_fk",
				fixture.ForeignKeyChild("c", "c_nv_fk", `Key (id, valid_at)=(1, [5,7)) is not present in table "p".`), false))

			// Restoring coverage allows VALIDATE to succeed.
			run(fixture.Exec("INSERT INTO p VALUES(1,'[5,7)')", 1))
			run(fixture.Exec("ALTER TABLE c VALIDATE CONSTRAINT c_nv_fk", 0))
			run(fixture.Select("SELECT convalidated, pg_get_constraintdef(oid) AS def FROM pg_constraint WHERE conname='c_nv_fk'",
				[]string{"convalidated", "def"}, []string{"BOOL", "TEXT"},
				[][]any{{true, "FOREIGN KEY (id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at)"}}))
		})
	})

	t.Run("alter_type_rename_and_drop", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT c_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
			run(fixture.Exec("INSERT INTO c VALUES(1,'[2,4)')", 1))

			var fkOID int64
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_constraint WHERE conname='c_fk'").Scan(&fkOID); err != nil || fkOID <= 0 {
				t.Fatal(fkOID, err)
			}

			// Rename column and table: OID preserved and pg_get_constraintdef updated.
			run(fixture.Exec("ALTER TABLE p RENAME valid_at TO span", 0))
			run(fixture.Exec("ALTER TABLE p RENAME TO p_renamed", 0))
			var afterRenameOID int64
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_constraint WHERE conname='c_fk'").Scan(&afterRenameOID); err != nil || afterRenameOID != fkOID {
				t.Fatal("rename changed constraint OID", fkOID, afterRenameOID, err)
			}
			run(fixture.Select("SELECT pg_get_constraintdef(oid) AS def FROM pg_constraint WHERE conname='c_fk'",
				[]string{"def"}, []string{"TEXT"},
				[][]any{{"FOREIGN KEY (id, PERIOD valid_at) REFERENCES p_renamed(id, PERIOD span)"}}))

			// Compatible ALTER COLUMN TYPE (parent id INT -> BIGINT) rebinds and enforces.
			run(fixture.Exec("ALTER TABLE p_renamed ALTER COLUMN id TYPE BIGINT", 0))
			run(fixture.ForeignKeyFail("INSERT INTO c VALUES(1,'[2,6)')",
				fixture.ForeignKeyChild("c", "c_fk", `Key (id, valid_at)=(1, [2,6)) is not present in table "p_renamed".`), false))

			// Incompatible ALTER COLUMN TYPE fails 42804 atomically.
			run(fixture.ForeignKeyFail("ALTER TABLE c ALTER COLUMN valid_at TYPE daterange USING '[2026-01-01,2026-01-02)'::daterange",
				fixture.ForeignKeyError("42804", `foreign key constraint "c_fk" cannot be implemented`,
					`Key columns "valid_at" of the referencing table and "span" of the referenced table are of incompatible types: daterange and int4range.`, "", ""), false))

			// DROP parent constraint RESTRICT fails 2BP01; CASCADE drops FK only and preserves child rows.
			dropErr := fixture.ForeignKeyError("2BP01", "cannot drop constraint p_pkey on table p_renamed because other objects depend on it",
				"constraint c_fk on table c depends on index p_pkey", "", "")
			dropErr.Hint = "Use DROP ... CASCADE to drop the dependent objects too."
			run(fixture.ForeignKeyFail("ALTER TABLE p_renamed DROP CONSTRAINT p_pkey RESTRICT", dropErr, false))
			run(fixture.Exec("ALTER TABLE p_renamed DROP CONSTRAINT p_pkey CASCADE", 0))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conname='c_fk'", []string{"conname"}, []string{"NAME"}, nil))
			run(fixture.Select("SELECT id, valid_at FROM c", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"}, [][]any{{int64(1), "[2,4)"}}))
		})
	})
}
