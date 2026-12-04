package reference_test

import (
	"context"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

var listPartitionMatchingDeletes = [...]struct{ name, query string }{
	{"using", "DELETE FROM %s d USING %s s WHERE %s"},
	{"exists", "DELETE FROM %s d WHERE EXISTS(SELECT 1 FROM %s s WHERE %s)"},
}

func TestReferenceListPartitionCompoundDeleteCascade(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			writer, reader := fixture.LockConnections(t, p.Ctx, b.DB)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, writer, b.Recorder, s) }
			for _, q := range []string{
				"CREATE TABLE fk_lp_p(bucket text, id int, PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)",
				"CREATE UNLOGGED TABLE fk_lp_p_default PARTITION OF fk_lp_p DEFAULT",
				"CREATE TABLE fk_lp_c(bucket text, token text, object_id int, PRIMARY KEY(bucket,token), CONSTRAINT fk_object FOREIGN KEY(bucket,object_id) REFERENCES fk_lp_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)",
				"CREATE UNLOGGED TABLE fk_lp_c_default PARTITION OF fk_lp_c DEFAULT",
				"CREATE TABLE fk_lp_p_z PARTITION OF fk_lp_p FOR VALUES IN ('z')",
				"CREATE TABLE fk_lp_c_z PARTITION OF fk_lp_c FOR VALUES IN ('z')",
				"CREATE TABLE pick(bucket text, pid int)",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO fk_lp_p VALUES ('a',1),('b',1),('z',1)", 3))
			run(fixture.Exec("INSERT INTO fk_lp_c VALUES ('a','one',1),('b','one',1),('z','one',1),('c','nullable',NULL)", 4))
			run(fixture.Exec("INSERT INTO pick VALUES ('a',1),('a',1),('z',1)", 3))
			run(fixture.Select("SELECT relname,relpersistence::text AS persistence FROM pg_class WHERE relname IN ('fk_lp_c_default','fk_lp_p_default') ORDER BY relname",
				[]string{"relname", "persistence"}, []string{"NAME", "TEXT"}, [][]any{{"fk_lp_c_default", "u"}, {"fk_lp_p_default", "u"}}))

			one := int64(1)
			pa, pb, pz := []any{"a", one}, []any{"b", one}, []any{"z", one}
			ca, cb, cc, cz := []any{"a", "one", one}, []any{"b", "one", one}, []any{"c", "nullable", nil}, []any{"z", "one", one}
			type contents struct{ parents, children [][]any }
			seed := contents{[][]any{pa, pb, pz}, [][]any{ca, cb, cc, cz}}
			rootSurvivors := contents{[][]any{pb}, [][]any{cb, cc}}
			pickRows := fixture.Select("SELECT bucket,pid FROM pick ORDER BY bucket,pid", []string{"bucket", "pid"}, []string{"TEXT", "INT4"}, [][]any{pa, pa, pz})
			checkRows := func(t *testing.T, db fixture.Executor, want contents) {
				t.Helper()
				for _, rel := range []struct {
					name, columnList string
					columns, types   []string
					rows             [][]any
				}{
					{"fk_lp_p", "bucket,id", []string{"bucket", "id"}, []string{"TEXT", "INT4"}, want.parents},
					{"fk_lp_c", "bucket,token,object_id", []string{"bucket", "token", "object_id"}, []string{"TEXT", "TEXT", "INT4"}, want.children},
				} {
					defaultRows := rel.rows
					var zRows [][]any
					if n := len(rel.rows); n > 0 && rel.rows[n-1][0] == "z" {
						defaultRows, zRows = rel.rows[:n-1], rel.rows[n-1:]
					}
					for _, leaf := range []struct {
						suffix string
						rows   [][]any
					}{{"", rel.rows}, {"_default", defaultRows}, {"_z", zRows}} {
						q := "SELECT " + rel.columnList + " FROM " + rel.name + leaf.suffix + " ORDER BY " + rel.columns[0] + "," + rel.columns[1]
						fixture.RunStep(t, p.Ctx, db, b.Recorder, fixture.Select(q, rel.columns, rel.types, leaf.rows))
					}
				}
				fixture.RunStep(t, p.Ctx, db, b.Recorder, pickRows)
			}

			const match = "d.bucket=s.bucket AND d.id=s.pid AND d.id="
			for _, form := range listPartitionMatchingDeletes {
				for _, target := range []struct {
					name, table string
					count       int64
					want        contents
				}{
					{"root", "fk_lp_p", 2, rootSurvivors},
					{"default", "fk_lp_p_default", 1, contents{[][]any{pb, pz}, [][]any{cb, cc, cz}}},
					{"named", "fk_lp_p_z", 1, contents{[][]any{pa, pb}, [][]any{ca, cb, cc}}},
				} {
					for _, route := range []string{"direct", "prepared"} {
						t.Run(form.name+"/"+target.name+"/"+route, func(t *testing.T) {
							tx, err := writer.BeginTx(p.Ctx, nil)
							if err != nil {
								t.Fatal(err)
							}
							defer tx.Rollback()
							if route == "prepared" {
								q := fmt.Sprintf(form.query, target.table, "pick", match+"$1")
								func() {
									stmt, err := tx.PrepareContext(p.Ctx, q)
									if err != nil {
										t.Fatal(err)
									}
									defer stmt.Close()
									checkRows(t, tx, seed)
									held := fixture.HeldStatement{Executor: tx, Statement: stmt, SQL: q}
									fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(q, target.count, one))
								}()
							} else {
								q := fmt.Sprintf(form.query, target.table, "pick", match+"1")
								fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec(q, target.count))
							}
							checkRows(t, tx, target.want)
							if err := tx.Rollback(); err != nil {
								t.Fatal(err)
							}
							checkRows(t, reader, seed)
						})
					}
				}
			}

			run(fixture.Exec("CREATE FUNCTION fn_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'blocked'; END $$", 0))
			run(fixture.Exec("CREATE TRIGGER fk_lp_block BEFORE DELETE ON fk_lp_c_z FOR EACH ROW EXECUTE FUNCTION fn_delete()", 0))
			const cascadeContext = `SQL statement "DELETE FROM "public"."fk_lp_c" WHERE $1 OPERATOR(pg_catalog.=) "bucket" AND $2 OPERATOR(pg_catalog.=) "object_id""`
			for _, form := range listPartitionMatchingDeletes {
				q := fmt.Sprintf(form.query, "fk_lp_p", "pick", match+"1")
				blocked := fixture.ImplicitError(q, fixture.Diagnostic{
					Code: "P0001", Message: "blocked", Context: "PL/pgSQL function fn_delete() line 1 at RAISE\n" + cascadeContext,
				})
				blocked.ErrorStage = "execute"
				run(blocked)
				checkRows(t, reader, seed)
			}
			run(fixture.Exec("DROP TRIGGER fk_lp_block ON fk_lp_c_z", 0))
			q := fmt.Sprintf(listPartitionMatchingDeletes[0].query, "fk_lp_p", "pick", match+"1")
			run(fixture.Exec(q, 2))
			checkRows(t, reader, rootSurvivors)
		})
	}
}

func TestReferenceListPartitionCompoundDeleteAuthority(t *testing.T) {
	const role = "compound_delete_actor"
	fixture.RoleReferenceCleanup(t, []string{role})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			actor, owner := fixture.LockConnections(t, p.Ctx, b.DB)
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
				defer cancel()
				if _, err := actor.ExecContext(ctx, "RESET SESSION AUTHORIZATION"); err != nil {
					t.Error(err)
				}
			})
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, owner, b.Recorder, s) }
			as := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, actor, b.Recorder, s) }
			const (
				target      = "compound_acl_target"
				leaf        = "compound_acl_target_leaf"
				source      = "compound_acl_source"
				sourceLeaf  = "compound_acl_source_leaf"
				grantDelete = "GRANT DELETE ON " + target + " TO " + role
				grantRead   = "GRANT SELECT(id) ON " + source + " TO " + role
			)
			for _, q := range []string{
				"CREATE ROLE " + role,
				"GRANT USAGE ON SCHEMA public TO " + role,
				"CREATE TABLE " + target + "(id int, payload text) PARTITION BY LIST(id)",
				"CREATE TABLE " + leaf + " PARTITION OF " + target + " FOR VALUES IN (1,2)",
				"CREATE TABLE compound_acl_target_default PARTITION OF " + target + " DEFAULT",
				"CREATE TABLE " + source + "(id int, tag text) PARTITION BY LIST(id)",
				"CREATE TABLE " + sourceLeaf + " PARTITION OF " + source + " FOR VALUES IN (1,2)",
				grantDelete,
				"GRANT SELECT(id) ON " + target + " TO " + role,
				grantRead,
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO "+target+" VALUES (1,'first'),(2,'second'),(3,'bystander')", 3))
			run(fixture.Exec("INSERT INTO "+source+" VALUES (1,'pick'),(2,'pick')", 2))
			first, second, bystander := []any{int64(1), "first"}, []any{int64(2), "second"}, []any{int64(3), "bystander"}
			checkRows := func(withFirst bool) {
				leafRows := [][]any{second}
				rootRows := [][]any{second, bystander}
				if withFirst {
					leafRows = [][]any{first, second}
					rootRows = [][]any{first, second, bystander}
				}
				for _, rel := range []struct {
					name string
					rows [][]any
				}{{target, rootRows}, {leaf, leafRows}, {"compound_acl_target_default", [][]any{bystander}}} {
					run(fixture.Select("SELECT id,payload FROM "+rel.name+" ORDER BY id", []string{"id", "payload"}, []string{"INT4", "TEXT"}, rel.rows))
				}
				run(fixture.Select("SELECT id,tag FROM "+source+" ORDER BY id", []string{"id", "tag"}, []string{"INT4", "TEXT"}, [][]any{{int64(1), "pick"}, {int64(2), "pick"}}))
			}
			deny := func(q, relation string) fixture.Step {
				s := fixture.RoleGrantDenied(q, relation)
				s.ErrorStage = "execute"
				return s
			}
			for _, form := range listPartitionMatchingDeletes {
				func() {
					const match = "d.id=s.id AND d.id="
					q := fmt.Sprintf(form.query, target, source, match+"$1")
					direct := fmt.Sprintf(form.query, target, source, match+"2")
					as(fixture.Exec("SET SESSION AUTHORIZATION "+role, 0))
					stmt, err := actor.PrepareContext(p.Ctx, q)
					if err != nil {
						t.Fatal(err)
					}
					defer stmt.Close()
					held := fixture.HeldStatement{Executor: actor, Statement: stmt, SQL: q}
					fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(q, 1, int64(1)))
					as(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
					checkRows(false)

					run(fixture.Exec("REVOKE DELETE ON "+target+" FROM "+role, 0))
					fixture.RoleGrantActor(as, role, func() { as(deny(direct, target)) })
					checkRows(false)
					run(fixture.Exec(grantDelete, 0))

					fixture.RoleGrantActor(as, role, func() {
						as(deny(fmt.Sprintf(form.query, leaf, source, match+"2"), leaf))
					})
					checkRows(false)

					run(fixture.Exec("REVOKE SELECT(id) ON "+source+" FROM "+role, 0))
					fixture.RoleGrantActor(as, role, func() {
						as(deny(direct, source))
						s := deny(q, source)
						s.Args = []any{int64(2)}
						fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
					})
					checkRows(false)
					run(fixture.Exec(grantRead, 0))
					run(fixture.Exec("INSERT INTO "+target+" VALUES (1,'first')", 1))
					checkRows(true)
				}()
			}
		})
	}
}
