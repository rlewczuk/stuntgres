package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionForeignKey(t *testing.T) {
	for _, mode := range []struct {
		name     string
		prepared bool
	}{{"direct", false}, {"prepared", true}} {
		t.Run(mode.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					step := func(db fixture.Executor, s fixture.Step) {
						s.Prepared = mode.prepared
						fixture.RunStep(t, p.Ctx, db, b.Recorder, s)
					}
					run := func(s fixture.Step) { step(b.DB, s) }
					setup := func(db fixture.Executor) {
						for _, q := range []string{
							"CREATE TABLE fk_lp_p(bucket text, id int, PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)",
							"CREATE UNLOGGED TABLE fk_lp_p_default PARTITION OF fk_lp_p DEFAULT",
							"CREATE TABLE fk_lp_c(bucket text, token text, object_id int, PRIMARY KEY(bucket,token), CONSTRAINT fk_object FOREIGN KEY(bucket,object_id) REFERENCES fk_lp_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)",
							"CREATE UNLOGGED TABLE fk_lp_c_default PARTITION OF fk_lp_c DEFAULT",
							"CREATE TABLE fk_lp_p_z PARTITION OF fk_lp_p FOR VALUES IN ('z')",
							"CREATE TABLE fk_lp_c_z PARTITION OF fk_lp_c FOR VALUES IN ('z')",
						} {
							step(db, fixture.Exec(q, 0))
						}
					}
					begin := func(opts *sql.TxOptions) *sql.Tx {
						t.Helper()
						tx, err := b.DB.BeginTx(p.Ctx, opts)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { _ = tx.Rollback() })
						return tx
					}
					rollback := func(tx *sql.Tx) {
						t.Helper()
						if err := tx.Rollback(); err != nil {
							t.Fatal(err)
						}
					}
					tables := "SELECT relname FROM pg_class WHERE relname IN ('fk_lp_p','fk_lp_p_default','fk_lp_c','fk_lp_c_default','fk_lp_p_z','fk_lp_c_z') ORDER BY relname"
					absent := fixture.Select(tables, []string{"relname"}, []string{"NAME"}, nil)
					tx := begin(nil)
					setup(tx)
					step(tx, fixture.Exec("INSERT INTO fk_lp_p VALUES ('a',1)", 1))
					step(tx, fixture.Exec("INSERT INTO fk_lp_c VALUES ('a','private',1)", 1))
					run(absent)
					rollback(tx)
					run(absent)
					setup(b.DB)

					run(fixture.Select("SELECT relname,relpersistence::text AS persistence FROM pg_class WHERE relname IN ('fk_lp_c_default','fk_lp_p_default') ORDER BY relname",
						[]string{"relname", "persistence"}, []string{"NAME", "TEXT"}, [][]any{{"fk_lp_c_default", "u"}, {"fk_lp_p_default", "u"}}))
					run(fixture.Select(`SELECT f.conrelid::regclass::text AS owner, f.conname, f.confrelid::regclass::text AS target, f.conindid::regclass::text AS key
FROM pg_constraint f
WHERE f.oid IN (SELECT oid FROM pg_constraint WHERE conname = 'fk_object' AND conparentid = 0 AND conrelid = 'fk_lp_c'::regclass)
   OR f.conparentid IN (SELECT oid FROM pg_constraint WHERE conname = 'fk_object' AND conparentid = 0 AND conrelid = 'fk_lp_c'::regclass)
ORDER BY owner,target`, []string{"owner", "conname", "target", "key"}, []string{"TEXT", "NAME", "TEXT", "TEXT"}, [][]any{
						{"fk_lp_c", "fk_object", "fk_lp_p", "fk_lp_p_pkey"},
						{"fk_lp_c", "fk_object_1", "fk_lp_p_default", "fk_lp_p_default_pkey"},
						{"fk_lp_c", "fk_object_2", "fk_lp_p_z", "fk_lp_p_z_pkey"},
						{"fk_lp_c_default", "fk_object", "fk_lp_p", "fk_lp_p_pkey"},
						{"fk_lp_c_z", "fk_object", "fk_lp_p", "fk_lp_p_pkey"},
					}))
					run(fixture.Exec("INSERT INTO fk_lp_p VALUES ('a',1),('b',1),('z',1)", 3))
					run(fixture.Exec("INSERT INTO fk_lp_c VALUES ('a','one',1),('b','one',1),('z','one',1),('c','nullable',NULL)", 4))
					missing := func(q string, args ...any) fixture.Step {
						s := fixture.ImplicitError(q, fixture.Diagnostic{
							Code: "23503", Message: `insert or update on table "fk_lp_c_default" violates foreign key constraint "fk_object"`,
							Detail: `Key (bucket, object_id)=(c, 1) is not present in table "fk_lp_p".`, Schema: "public", Table: "fk_lp_c_default", Constraint: "fk_object",
						}, args...)
						s.ErrorStage = "execute"
						return s
					}
					run(missing("INSERT INTO fk_lp_c VALUES ('a','new',1),($1,'missing',$2)", "c", int64(1)))
					run(missing("UPDATE fk_lp_c SET object_id=$1 WHERE bucket=$2 AND token='nullable'", int64(1), "c"))
					run(missing("INSERT INTO fk_lp_c_default VALUES ('c','direct_leaf',1)"))
					pRows := func(table string, values ...[]any) fixture.Step {
						return fixture.Select("SELECT bucket,id FROM "+table+" ORDER BY bucket,id", []string{"bucket", "id"}, []string{"TEXT", "INT4"}, values)
					}
					cRows := func(table string, values ...[]any) fixture.Step {
						return fixture.Select("SELECT bucket,token,object_id FROM "+table+" ORDER BY bucket,token", []string{"bucket", "token", "object_id"}, []string{"TEXT", "TEXT", "INT4"}, values)
					}
					a, bb, z, c := []any{"a", "one", int64(1)}, []any{"b", "one", int64(1)}, []any{"z", "one", int64(1)}, []any{"c", "nullable", nil}
					pa, pb, pz := []any{"a", int64(1)}, []any{"b", int64(1)}, []any{"z", int64(1)}
					run(pRows("fk_lp_p_default", pa, pb))
					run(pRows("fk_lp_p_z", pz))
					run(cRows("fk_lp_c_default", a, bb, c))
					run(cRows("fk_lp_c_z", z))
					for _, change := range []struct{ sql, parent, constraint string }{
						{"UPDATE fk_lp_p SET id=2 WHERE bucket='a' AND id=1", "fk_lp_p_default", "fk_object_1"},
						{"UPDATE fk_lp_p SET bucket='z',id=2 WHERE bucket='a' AND id=1", "fk_lp_p", "fk_object"},
					} {
						err := fixture.ImplicitError(change.sql, fixture.Diagnostic{
							Code: "23503", Message: `update or delete on table "` + change.parent + `" violates foreign key constraint "` + change.constraint + `" on table "fk_lp_c"`,
							Detail: `Key (bucket, id)=(a, 1) is still referenced from table "fk_lp_c".`, Schema: "public", Table: "fk_lp_c", Constraint: change.constraint,
						})
						err.ErrorStage = "execute"
						run(err)
						run(pRows("fk_lp_p", pa, pb, pz))
						run(cRows("fk_lp_c", a, bb, c, z))
					}

					const cascadeContext = `SQL statement "DELETE FROM "public"."fk_lp_c" WHERE $1 OPERATOR(pg_catalog.=) "bucket" AND $2 OPERATOR(pg_catalog.=) "object_id""`
					tx = begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
					step(tx, cRows("fk_lp_c", a, bb, c, z))
					run(fixture.Exec("INSERT INTO fk_lp_c VALUES ('z','late',1)", 1))
					conflict := fixture.ImplicitError("DELETE FROM fk_lp_p WHERE bucket='z' AND id=1", fixture.Diagnostic{
						Code: "40001", Message: "could not serialize access due to concurrent update", Context: cascadeContext,
					})
					conflict.ErrorStage = "execute"
					step(tx, conflict)
					rollback(tx)
					run(pRows("fk_lp_p", pa, pb, pz))
					run(cRows("fk_lp_c_z", []any{"z", "late", int64(1)}, z))
					run(fixture.Exec("DELETE FROM fk_lp_c_z WHERE token='late'", 1))

					run(fixture.Exec("CREATE FUNCTION fn_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'blocked'; END $$", 0))
					run(fixture.Exec("CREATE TRIGGER fk_lp_block BEFORE DELETE ON fk_lp_c_z FOR EACH ROW EXECUTE FUNCTION fn_delete()", 0))
					blocked := fixture.ImplicitError("DELETE FROM fk_lp_p WHERE id=1", fixture.Diagnostic{
						Code: "P0001", Message: "blocked", Context: "PL/pgSQL function fn_delete() line 1 at RAISE\n" + cascadeContext,
					})
					blocked.ErrorStage = "execute"
					run(blocked)
					run(pRows("fk_lp_p", pa, pb, pz))
					run(cRows("fk_lp_c", a, bb, c, z))
					run(fixture.Exec("DROP TRIGGER fk_lp_block ON fk_lp_c_z", 0))

					run(fixture.Exec("DELETE FROM ONLY fk_lp_p WHERE bucket='a' AND id=1", 0))
					run(pRows("fk_lp_p", pa, pb, pz))
					run(cRows("fk_lp_c", a, bb, c, z))
					deleteA := fixture.Exec("DELETE FROM fk_lp_p WHERE bucket=$1 AND id=$2", 1, "a", int64(1))
					tx = begin(nil)
					step(tx, deleteA)
					step(tx, pRows("fk_lp_p", pb, pz))
					step(tx, cRows("fk_lp_c", bb, c, z))
					run(pRows("fk_lp_p", pa, pb, pz))
					run(cRows("fk_lp_c", a, bb, c, z))
					rollback(tx)
					run(deleteA)
					run(pRows("fk_lp_p_default", pb))
					run(cRows("fk_lp_c_default", bb, c))
					run(cRows("fk_lp_c", bb, c, z))
					run(fixture.Exec("DELETE FROM fk_lp_p_z WHERE bucket='z' AND id=1", 1))
					run(cRows("fk_lp_c", bb, c))

					// The same parent DELETE form must work without any incoming FK.
					run(fixture.Exec("DELETE FROM fk_lp_c WHERE bucket='b' AND token='one'", 1))
					run(cRows("fk_lp_c", c))
				})
			}
		})
	}
}
