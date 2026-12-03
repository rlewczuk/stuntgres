package reference_test

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionForeignKeyBranches(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"fk_branch_deleter"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			for _, q := range []string{
				"CREATE TABLE fk_bp(b text, id int, PRIMARY KEY (b,id)) PARTITION BY LIST(b)",
				"CREATE TABLE fk_bc(route text,b text,pid int, CONSTRAINT fk_split FOREIGN KEY(pid,b) REFERENCES fk_bp(id,b) ON DELETE CASCADE) PARTITION BY LIST(route)",
				"CREATE UNLOGGED TABLE fk_bc_default PARTITION OF fk_bc DEFAULT",
				"CREATE TABLE fk_bc_special PARTITION OF fk_bc FOR VALUES IN ('special')",
			} {
				run(fixture.Exec(q, 0))
			}
			const insert = "INSERT INTO fk_bc VALUES ($1,$2,$3)"
			stmt, err := b.DB.PrepareContext(p.Ctx, insert)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := func(s fixture.Step) {
				fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: insert}, b.Recorder, s)
			}
			missing := func(key string) fixture.Diagnostic {
				return fixture.ForeignKeyChild("fk_bc_special", "fk_split", `Key (pid, b)=(1, `+key+`) is not present in table "fk_bp".`)
			}
			held(fixture.ImplicitError(insert, missing("a"), "special", "a", 1))
			run(fixture.Exec("DELETE FROM fk_bp WHERE b='a' AND id=1", 0))
			run(fixture.Exec("CREATE UNLOGGED TABLE fk_bp_default PARTITION OF fk_bp DEFAULT", 0))
			run(fixture.Exec("CREATE TABLE fk_bp_b PARTITION OF fk_bp FOR VALUES IN ('b')", 0))
			run(fixture.Exec("INSERT INTO fk_bp VALUES ('a',1),('b',1)", 2))
			held(fixture.Exec(insert, 1, "special", "a", 1))
			run(fixture.Exec("INSERT INTO fk_bc VALUES ('default','a',1),('special','b',1)", 2))
			rows := func(table string, values ...[]any) fixture.Step {
				return fixture.Select("SELECT route,b,pid FROM "+table+" ORDER BY route,b", []string{"route", "b", "pid"}, []string{"TEXT", "TEXT", "INT4"}, values)
			}
			da, sa, sb := []any{"default", "a", int64(1)}, []any{"special", "a", int64(1)}, []any{"special", "b", int64(1)}
			if !b.PG {
				before := fixture.CheckDump(t, p)
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(before)); err != nil {
					t.Fatal(err)
				}
				if got := fixture.CheckDump(t, p); !bytes.Equal(before, got) {
					t.Fatalf("restoring the partition FK changed the canonical dump:\nbefore:\n%s\nafter:\n%s", before, got)
				}
				type identity struct {
					name string
					oid  int64
				}
				identities := func() []identity {
					t.Helper()
					rows, err := b.DB.QueryContext(p.Ctx, `
SELECT 'r:' || relname AS name, oid::bigint FROM pg_class WHERE relname LIKE 'fk_bp%' OR relname LIKE 'fk_bc%'
UNION ALL SELECT 'c:' || conrelid::regclass::text || ':' || conname, oid::bigint FROM pg_constraint WHERE conrelid::regclass::text LIKE 'fk_b%'
UNION ALL SELECT 't:' || tgrelid::regclass::text || ':' || tgname, oid::bigint FROM pg_trigger WHERE tgrelid::regclass::text LIKE 'fk_b%'
ORDER BY 1`)
					if err != nil {
						t.Fatal(err)
					}
					defer rows.Close()
					var result []identity
					for rows.Next() {
						var item identity
						if err := rows.Scan(&item.name, &item.oid); err != nil {
							t.Fatal(err)
						}
						result = append(result, item)
					}
					if err := rows.Err(); err != nil {
						t.Fatal(err)
					}
					return result
				}
				beforeIDs := identities()
				bad := io.MultiReader(bytes.NewReader(before), strings.NewReader("\nINSERT INTO fk_bc VALUES ('special','absent',1);\n"))
				want := missing("absent")
				fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, p.Native, bad), &want)
				if !bytes.Equal(before, fixture.CheckDump(t, p)) {
					t.Fatal("failed restore changed the partition FK or its data")
				}
				if got := identities(); !slices.Equal(beforeIDs, got) {
					t.Fatalf("failed restore replaced catalog identities: before %v, after %v", beforeIDs, got)
				}
			}
			held(fixture.ImplicitError(insert, missing("absent"), "special", "absent", 1))
			run(rows("fk_bc_default", da))
			run(rows("fk_bc_special", sa, sb))
			run(fixture.Exec("CREATE ROLE fk_branch_deleter", 0))
			run(fixture.Exec("GRANT USAGE ON SCHEMA public TO fk_branch_deleter", 0))
			run(fixture.Exec("GRANT DELETE, SELECT ON fk_bp TO fk_branch_deleter", 0))
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			as := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			as(fixture.Exec("SET ROLE fk_branch_deleter", 0))
			as(fixture.Prepared(fixture.Exec("DELETE FROM fk_bp WHERE b=$1 AND id=$2", 1, "a", 1)))
			as(fixture.Exec("RESET ROLE", 0))
			run(rows("fk_bc_default"))
			run(rows("fk_bc_special", sb))
			run(fixture.Select("SELECT b,id FROM fk_bp_b", []string{"b", "id"}, []string{"TEXT", "INT4"}, [][]any{{"b", int64(1)}}))
		})
	}
}
