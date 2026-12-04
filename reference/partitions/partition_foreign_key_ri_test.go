package reference_test

import (
	"context"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionForeignKeyConcurrentNoAction(t *testing.T) {
	for _, outcome := range []string{"commit", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
					for _, q := range []string{
						"CREATE TABLE fk_wait_p(b text,id int,PRIMARY KEY(b,id)) PARTITION BY LIST(b)",
						"CREATE UNLOGGED TABLE fk_wait_p_default PARTITION OF fk_wait_p DEFAULT",
						"CREATE TABLE fk_wait_c(b text,pid int,CONSTRAINT fk_wait FOREIGN KEY(b,pid) REFERENCES fk_wait_p(b,id) ON DELETE CASCADE) PARTITION BY LIST(b)",
						"CREATE UNLOGGED TABLE fk_wait_c_default PARTITION OF fk_wait_c DEFAULT",
					} {
						run(fixture.Exec(q, 0))
					}
					run(fixture.Exec("INSERT INTO fk_wait_p VALUES ('a',1)", 1))
					run(fixture.Exec("INSERT INTO fk_wait_c VALUES ('a',1)", 1))
					a, z := fixture.LockConnections(t, p.Ctx, b.DB)
					var holderPID, waiterPID int
					if b.PG {
						holderPID = fixture.LockPID(t, p.Ctx, a)
						waiterPID = fixture.LockPID(t, p.Ctx, z)
					}
					holder, err := a.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer holder.Rollback()
					fixture.RowAffected(t, p.Ctx, holder, "DELETE FROM fk_wait_c_default WHERE pid=1", false, 1)
					finished := make(chan struct{})
					join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
						defer close(finished)
						return fixture.RowExecute(ctx, z, "UPDATE fk_wait_p SET id=2 WHERE b='a' AND id=1", true)
					})
					if b.PG {
						ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
						defer cancel()
						fixture.RowWait(t, ctx, waiterPID, holderPID)
					} else {
						fixture.NativeForeignKeyRowWait(t, p.Ctx, finished)
					}
					if outcome == "commit" {
						if err := holder.Commit(); err != nil {
							t.Fatal(err)
						}
						o := join()
						if o.Err != nil {
							t.Fatal(o.Err)
						}
						fixture.LockAffected(t, o.Result, 1)
						run(fixture.Select("SELECT id FROM fk_wait_p", []string{"id"}, []string{"INT4"}, [][]any{{int64(2)}}))
						run(fixture.Select("SELECT pid FROM fk_wait_c", []string{"pid"}, []string{"INT4"}, nil))
					} else {
						if err := holder.Rollback(); err != nil {
							t.Fatal(err)
						}
						want := fixture.ForeignKeyParent("fk_wait_p_default", "fk_wait_c", "fk_wait_1", `Key (b, id)=(a, 1) is still referenced from table "fk_wait_c".`)
						fixture.AssertDiagnostic(t, join().Err, &want)
						run(fixture.Select("SELECT id FROM fk_wait_p", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}))
						run(fixture.Select("SELECT pid FROM fk_wait_c", []string{"pid"}, []string{"INT4"}, [][]any{{int64(1)}}))
					}
				})
			}
		})
	}
}

func TestReferenceListPartitionForeignKeyCascadePublication(t *testing.T) {
	for _, shape := range []struct {
		name, parentType, childType string
		parentDBType, childDBType   string
		explicitBound               string
		one, two, noChild           any
	}{
		{"text", "text", "text", "TEXT", "TEXT", "'a'", "a", "b", "c"},
		{"mixed_width", "bigint", "integer", "INT8", "INT4", "1", int64(1), int64(2), int64(1 << 34)},
	} {
		t.Run(shape.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
					t.Cleanup(func() {
						ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
						defer cancel()
						if _, err := b.DB.ExecContext(ctx, "DROP PUBLICATION IF EXISTS fk_pub_for_delete"); err != nil {
							t.Error(err)
						}
					})
					for _, q := range []string{
						fmt.Sprintf("CREATE TABLE fk_pub_p (bucket %s,id int,PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)", shape.parentType),
						"CREATE TABLE fk_pub_p_default PARTITION OF fk_pub_p DEFAULT",
						fmt.Sprintf("CREATE TABLE fk_pub_c (bucket %s,pid int, CONSTRAINT fk_live FOREIGN KEY(bucket,pid) REFERENCES fk_pub_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)", shape.childType),
						"CREATE TABLE fk_pub_c_default PARTITION OF fk_pub_c DEFAULT",
						"CREATE TABLE fk_pub_c_a PARTITION OF fk_pub_c FOR VALUES IN (" + shape.explicitBound + ")",
						"CREATE PUBLICATION fk_pub_for_delete FOR TABLE fk_pub_c_a WITH (publish='delete')",
					} {
						run(fixture.Exec(q, 0))
					}
					run(fixture.Exec("INSERT INTO fk_pub_p VALUES ($1,1),($2,1),($3,1),($1,2)", 4, shape.one, shape.two, shape.noChild))
					run(fixture.Exec("INSERT INTO fk_pub_c VALUES ($1,1),($2,1)", 2, shape.one, shape.two))
					const deletion = "DELETE FROM fk_pub_p WHERE bucket=$1 AND id=$2"
					for _, id := range []int{1, 2} {
						s := fixture.ImplicitError(deletion, fixture.Diagnostic{
							Code:    "55000",
							Message: `cannot delete from table "fk_pub_c_a" because it does not have a replica identity and publishes deletes`,
							Hint:    "To enable deleting from the table, set REPLICA IDENTITY using ALTER TABLE.",
							Context: `SQL statement "DELETE FROM "public"."fk_pub_c" WHERE $1 OPERATOR(pg_catalog.=) "bucket" AND $2 OPERATOR(pg_catalog.=) "pid""`,
						}, shape.one, id)
						s.ErrorStage = "execute"
						run(fixture.Prepared(s))
					}
					run(fixture.Exec(deletion, 1, shape.two, 1))
					run(fixture.Exec(deletion, 1, shape.noChild, 1))
					run(fixture.Select("SELECT bucket,id FROM fk_pub_p ORDER BY bucket,id", []string{"bucket", "id"}, []string{shape.parentDBType, "INT4"}, [][]any{{shape.one, int64(1)}, {shape.one, int64(2)}}))
					run(fixture.Select("SELECT bucket,pid FROM fk_pub_c", []string{"bucket", "pid"}, []string{shape.childDBType, "INT4"}, [][]any{{shape.one, int64(1)}}))
				})
			}
		})
	}
}

func TestReferenceListPartitionForeignKeyCascadeTemporalBounds(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			tx, err := conn.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, tx, b.Recorder, s) }
			for _, q := range []string{
				"SET LOCAL TIME ZONE 'America/New_York'",
				// PostgreSQL 18.6's own pruning can leave an orphan for
				// these bounds. Exercise its unpruned RI semantics.
				"SET LOCAL enable_partition_pruning=off",
				"CREATE TABLE fk_dst_p(bucket timestamptz,id int,PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_dst_p_default PARTITION OF fk_dst_p DEFAULT",
				"CREATE TABLE fk_dst_c(bucket timestamp,pid int, FOREIGN KEY(bucket,pid) REFERENCES fk_dst_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_dst_c_after PARTITION OF fk_dst_c FOR VALUES IN ('2018-03-11 03:30')",
				"CREATE TABLE fk_dst_c_gap PARTITION OF fk_dst_c FOR VALUES IN ('2018-03-11 02:30')",
				"CREATE TABLE fk_dst_c_default PARTITION OF fk_dst_c DEFAULT",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO fk_dst_p VALUES ('2018-03-11 07:30+00',1),('2018-03-11 08:30+00',2)", 2))
			run(fixture.Exec("INSERT INTO fk_dst_c VALUES ('2018-03-11 02:30',1),('2018-03-11 03:30',1),('2018-03-11 04:30',2)", 3))
			run(fixture.Exec("DELETE FROM fk_dst_p WHERE bucket='2018-03-11 07:30+00' AND id=1", 1))
			run(fixture.Select("SELECT pid FROM fk_dst_c", []string{"pid"}, []string{"INT4"}, [][]any{{int64(2)}}))
		})
	}
}
