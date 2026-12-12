package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceBrinMaintenanceControls(t *testing.T) {
	for _, compact := range []bool{false, true} {
		t.Run(map[bool]string{false: "retained", true: "compacted"}[compact], func(t *testing.T) {
			p := fixture.NewScenario(t)
			var stream string
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
					brinMaintenanceSeed(run)
					if b.PG {
						run(fixture.Exec("DROP TABLE t CASCADE", 0))
						if _, err := b.DB.ExecContext(p.Ctx, stream); err != nil {
							t.Fatal("real server rejected native maintenance replay", err)
						}
						run(brinIndexIDs("n>=4", 2, 3, 5))
						return
					}
					run(fixture.Exec("DROP INDEX bx", 0))
					run(fixture.Exec("CREATE INDEX bx ON t USING brin(n) WITH(pages_per_range=2)", 0))
					if compact {
						run(brinMaintenanceDesum(2))
						run(fixture.Exec("DELETE FROM t WHERE id=1", 1))
					} else {
						run(brinMaintenanceDesum(0))
						run(brinMaintenanceDesum(4))
					}
					run(fixture.Exec("ALTER INDEX bx SET(pages_per_range=1)", 0))
					retained, err := p.Native.QueryContext(p.Ctx, "SELECT id,n FROM t WHERE id=2")
					if err != nil {
						t.Fatal(err)
					}
					defer retained.Close()
					var snapshot bytes.Buffer
					if err := stuntgres.Dump(p.Ctx, p.Native, &snapshot); err != nil {
						t.Fatal(err)
					}
					stream = snapshot.String()
					connector, err := stuntgres.NewDriver().OpenConnector("brin-maintenance-destination")
					if err != nil {
						t.Fatal(err)
					}
					destination := sql.OpenDB(connector)
					defer destination.Close()
					recorded, recorder := fixture.RecordedNativePool(t, connector)
					defer recorded.Close()
					var sourceOID int64
					if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'bx'::regclass::oid::bigint").Scan(&sourceOID); err != nil {
						t.Fatal(err)
					}
					// Retain a real TEMP collision in the destination allocator.
					// The helper's Pair owns the same destination used by its recorder.
					foreign := fixture.NewFixture(t, false, true)
					collision, err := foreign.Memory.Conn(foreign.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer collision.Close()
					identities := heapRetainProcedureCollision(t, foreign, collision, foreign.MemoryRecord, sourceOID)
					if err := stuntgres.Restore(foreign.Ctx, foreign.Native, strings.NewReader(stream)); err != nil {
						t.Fatal(err)
					}
					if got := heapTemporaryIdentities(t, foreign, collision); !reflect.DeepEqual(got, identities) {
						t.Fatal(got, identities)
					}
					fixture.RunStep(t, foreign.Ctx, collision, foreign.MemoryRecord, fixture.Select("SELECT v FROM pg_temp.heap_retained_0", []string{"v"}, []string{"INT4"}, [][]any{{int64(73)}}))
					if err := stuntgres.Restore(p.Ctx, destination, strings.NewReader(stream)); err != nil {
						t.Fatal(err)
					}
					frun := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, recorded, recorder, s) }
					frun(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(2)))
					frun(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(0)))
					// Width is still two despite lexical intent one: desum1 targets0.
					frun(brinMaintenanceDesum(1))
					frun(brinMaintenanceChanged("SELECT brin_summarize_range('bx',0) AS changed", int64(1)))
					frun(fixture.Exec("REINDEX INDEX bx", 0))
					frun(brinMaintenanceDesum(1))
					frun(brinMaintenanceChanged("SELECT brin_summarize_range('bx',0) AS changed", int64(0)))
					frun(brinMaintenanceChanged("SELECT brin_summarize_range('bx',1) AS changed", int64(1)))
					frun(fixture.Exec("INSERT INTO t VALUES(6,13)", 1))
					frun(brinIndexIDs("n>=4", 2, 3, 5, 6))
					frun(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(1)))
					for _, bad := range []string{
						stream + "\n-- stuntgres-brin-width-v1 {\"schema\":\"public\",\"name\":\"bx\",\"width\":2}\n",
						"-- stuntgres-brin-width-v1 {\"schema\":\"public\",\"name\":\"missing\",\"width\":2}\n",
						stream + "\nSELECT brin_desummarize_range('bx',0);",
						strings.Replace(stream, `"width":2`, `"width":0`, 1),
					} {
						if err := stuntgres.Restore(p.Ctx, destination, strings.NewReader(bad)); err == nil {
							t.Fatal("invalid replay accepted")
						}
						frun(brinIndexIDs("n>=4", 2, 3, 5, 6))
						frun(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(0)))
					}
					failure := errors.New("BRIN restore reader failed")
					if err := stuntgres.Restore(p.Ctx, destination, fixture.CatalogControlFailingReader{Err: failure}); !errors.Is(err, failure) {
						t.Fatal(err)
					}
					ctx, cancel := context.WithCancel(p.Ctx)
					err = stuntgres.Restore(ctx, destination, &fixture.CatalogControlCancelReader{Cancel: cancel})
					cancel()
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
					frun(brinIndexIDs("n>=4", 2, 3, 5, 6))
					if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
						t.Fatal(err)
					}
					if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(stream)); err != nil {
						t.Fatal(err)
					}
					run(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(2)))
					if !retained.Next() {
						t.Fatal(retained.Err())
					}
					var id, n int64
					if err := retained.Scan(&id, &n); err != nil || id != 2 || n != 9 {
						t.Fatal(id, n, err)
					}
					if retained.Next() || retained.Err() != nil {
						t.Fatal(retained.Err())
					}
				})
			}
		})
	}
}
