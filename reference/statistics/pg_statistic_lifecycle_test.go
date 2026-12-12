package reference_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePGStatisticLifecycle(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := fixture.IdentityConnection(t, p.Ctx, b.DB)
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_life(a int4, b text)", 0)
			fixture.StatisticsExec(t, p, b, c, "INSERT INTO pgs_life VALUES (1,'aaaa'),(2,'bbbb'),(3,'cccc'),(4,'dddd')", 4)

			// 1. Transactional visibility: ANALYZE and pg_restore_attribute_stats inside BEGIN...ROLLBACK.
			fixture.StatisticsExec(t, p, b, c, "BEGIN", 0)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_life", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(2)}},
			))
			fixture.StatisticsExec(t, p, b, c, "ROLLBACK", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}},
			))

			// 2. Savepoint rollback restores prior statistics.
			fixture.StatisticsExec(t, p, b, c, "BEGIN", 0)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				"SELECT pg_restore_attribute_stats('schemaname','public','relname','pgs_life','attname','a','inherited',false,'null_frac',.25::real,'n_distinct',4::real)",
				[]string{"pg_restore_attribute_stats"}, []string{"BOOL"}, [][]any{{true}},
			))
			fixture.StatisticsExec(t, p, b, c, "SAVEPOINT sp_stat", 0)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				"SELECT pg_restore_attribute_stats('schemaname','public','relname','pgs_life','attname','a','inherited',false,'null_frac',.5::real,'n_distinct',9::real)",
				[]string{"pg_restore_attribute_stats"}, []string{"BOOL"}, [][]any{{true}},
			))
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT stanullfrac,stadistinct FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass AND staattnum=1",
				[]string{"stanullfrac", "stadistinct"}, []string{"FLOAT4", "FLOAT4"}, [][]any{{float64(0.5), float64(9)}},
			))
			fixture.StatisticsExec(t, p, b, c, "ROLLBACK TO SAVEPOINT sp_stat", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT stanullfrac,stadistinct FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass AND staattnum=1",
				[]string{"stanullfrac", "stadistinct"}, []string{"FLOAT4", "FLOAT4"}, [][]any{{float64(0.25), float64(4)}},
			))
			fixture.StatisticsExec(t, p, b, c, "COMMIT", 0)

			// 3. DDL invalidation: DROP COLUMN, incompatible ALTER COLUMN TYPE, TRUNCATE, DROP TABLE.
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_life", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT staattnum FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass ORDER BY staattnum",
				[]string{"staattnum"}, []string{"INT2"}, [][]any{{int64(1)}, {int64(2)}},
			))
			fixture.StatisticsExec(t, p, b, c, "ALTER TABLE pgs_life DROP COLUMN b", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT staattnum FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass ORDER BY staattnum",
				[]string{"staattnum"}, []string{"INT2"}, [][]any{{int64(1)}},
			))
			fixture.StatisticsExec(t, p, b, c, "ALTER TABLE pgs_life ALTER COLUMN a TYPE text USING a::text", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}},
			))
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_life", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(1)}},
			))
			// TRUNCATE + ANALYZE on an empty table preserves existing pg_statistic rows until cleared or repopulated.
			fixture.StatisticsExec(t, p, b, c, "TRUNCATE pgs_life", 0)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_life", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(1)}},
			))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				"SELECT pg_clear_attribute_stats('public','pgs_life','a',false)",
				[]string{"pg_clear_attribute_stats"}, []string{"VOID"}, [][]any{{""}},
			))
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic WHERE starelid='pgs_life'::regclass",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}},
			))
			fixture.StatisticsExec(t, p, b, c, "INSERT INTO pgs_life VALUES ('1'),('2')", 2)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_life", 0)
			var droppedOID int64
			if err := c.QueryRowContext(p.Ctx, "SELECT 'pgs_life'::regclass::oid").Scan(&droppedOID); err != nil {
				t.Fatal(err)
			}
			fixture.StatisticsExec(t, p, b, c, "DROP TABLE pgs_life", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic WHERE starelid=$1::oid",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}, droppedOID,
			))

			// 4. Pre-canceled context returns ordinary context.Canceled on native;
			// lib/pq may return context.Canceled or complete a fast pre-canceled query.
			cancelConn := fixture.IdentityConnection(t, p.Ctx, b.DB)
			canceled, cancel := context.WithCancel(p.Ctx)
			cancel()
			rows, err := cancelConn.QueryContext(canceled, "SELECT * FROM pg_catalog.pg_statistic")
			if rows != nil {
				defer rows.Close()
			}
			if !b.PG || err != nil {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled pg_statistic query: got %v, want context.Canceled", err)
				}
			} else {
				for rows.Next() {
				}
				if rerr := rows.Err(); rerr != nil && !errors.Is(rerr, context.Canceled) {
					t.Fatalf("canceled pg_statistic rows err: %v", rerr)
				}
				rows.Close()
			}

			// 5. Native-only Dump -> Reset -> Restore round trip.
			if b.PG {
				return
			}
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_ctrl(a int4, r int4range)", 0)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				"SELECT pg_restore_attribute_stats('schemaname','public','relname','pgs_ctrl','attname','a','inherited',false,"+
					"'null_frac',.25::real,'avg_width',4::integer,'n_distinct',5::real,"+
					"'most_common_vals','{1,2}','most_common_freqs','{0.5,0.25}'::real[],'histogram_bounds','{3,5,9}')",
				[]string{"pg_restore_attribute_stats"}, []string{"BOOL"}, [][]any{{true}},
			))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				`SELECT pg_restore_attribute_stats('schemaname','public','relname','pgs_ctrl','attname','r','inherited',false,`+
					`'range_length_histogram','{1,3,9}','range_empty_frac',.125::real,'range_bounds_histogram','{"[1,2)","[5,9)"}')`,
				[]string{"pg_restore_attribute_stats"}, []string{"BOOL"}, [][]any{{true}},
			))
			const ctrlQuery = "SELECT staattnum,stanullfrac,stawidth,stadistinct," +
				"stakind1,staop1::bigint,stacoll1::bigint,stanumbers1::text AS n1,stavalues1::text AS v1," +
				"stakind2,staop2::bigint,stacoll2::bigint,stanumbers2::text AS n2,stavalues2::text AS v2 " +
				"FROM pg_catalog.pg_statistic WHERE starelid='pgs_ctrl'::regclass ORDER BY staattnum"
			ctrlCols := []string{"staattnum", "stanullfrac", "stawidth", "stadistinct", "stakind1", "staop1", "stacoll1", "n1", "v1", "stakind2", "staop2", "stacoll2", "n2", "v2"}
			ctrlTypes := []string{"INT2", "FLOAT4", "INT4", "FLOAT4", "INT2", "INT8", "INT8", "TEXT", "TEXT", "INT2", "INT8", "INT8", "TEXT", "TEXT"}
			ctrlWant := [][]any{
				{int64(1), float64(0.25), int64(4), float64(5),
					int64(1), int64(96), int64(0), "{0.5,0.25}", "{1,2}",
					int64(2), int64(97), int64(0), nil, "{3,5,9}"},
				{int64(2), float64(0), int64(0), float64(0),
					int64(7), int64(0), int64(0), nil, `{"[1,2)","[5,9)"}`,
					int64(6), int64(672), int64(0), "{0.125}", "{1,3,9}"},
			}
			pgStatisticRunBoth(t, p, b, c, fixture.Select(ctrlQuery, ctrlCols, ctrlTypes, ctrlWant))

			var dumped bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dumped); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}},
			))
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dumped.Bytes())); err != nil {
				t.Fatal(err)
			}
			pgStatisticRunBoth(t, p, b, c, fixture.Select(ctrlQuery, ctrlCols, ctrlTypes, ctrlWant))
		})
	}
}
