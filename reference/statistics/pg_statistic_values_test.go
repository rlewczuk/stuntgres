package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePGStatisticAnalyze(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := fixture.IdentityConnection(t, p.Ctx, b.DB)

			// 1. Fresh empty table produces 0 pg_statistic rows after ANALYZE.
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_empty(a int4, b text)", 0)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_empty", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT count(*) FROM pg_catalog.pg_statistic WHERE starelid='pgs_empty'::regclass",
				[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}},
			))

			// 2. Populated table with int4, text COLLATE "C", text (default), and bool.
			// 40 rows: 20 x (1,'aaaa','aaaa',true), 10 x (2,'bbbb','bbbb',false), 10 x NULL.
			fixture.StatisticsExec(t, p, b, c, `CREATE TABLE pgs_skew(a int4, b text COLLATE "C", c text, d bool)`, 0)
			var vals []string
			for range 20 {
				vals = append(vals, "(1,'aaaa','aaaa',true)")
			}
			for range 10 {
				vals = append(vals, "(2,'bbbb','bbbb',false)")
			}
			for range 10 {
				vals = append(vals, "(NULL,NULL,NULL,NULL)")
			}
			fixture.StatisticsExec(t, p, b, c, "INSERT INTO pgs_skew VALUES "+strings.Join(vals, ","), 40)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_skew", 0)

			// stawidth for 4-byte text: native deterministic logical approximation uses len+4 (8);
			// PostgreSQL 1-byte short varlena header uses len+1 (5). Fixed-width int4 (4) and bool (1) are exact.
			textWidth := int64(8)
			if b.PG {
				textWidth = 5
			}
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT staattnum,stainherit,stanullfrac,stawidth,stadistinct,"+
					"stakind1,staop1::bigint,stacoll1::bigint,stanumbers1::text AS nums1,stavalues1::text AS vals1 "+
					"FROM pg_catalog.pg_statistic WHERE starelid='pgs_skew'::regclass ORDER BY staattnum",
				[]string{"staattnum", "stainherit", "stanullfrac", "stawidth", "stadistinct", "stakind1", "staop1", "stacoll1", "nums1", "vals1"},
				[]string{"INT2", "BOOL", "FLOAT4", "INT4", "FLOAT4", "INT2", "INT8", "INT8", "TEXT", "TEXT"},
				[][]any{
					{int64(1), false, float64(0.25), int64(4), float64(2), int64(1), int64(96), int64(0), "{0.5,0.25}", "{1,2}"},
					{int64(2), false, float64(0.25), textWidth, float64(2), int64(1), int64(98), int64(950), "{0.5,0.25}", "{aaaa,bbbb}"},
					{int64(3), false, float64(0.25), textWidth, float64(2), int64(1), int64(98), int64(100), "{0.5,0.25}", "{aaaa,bbbb}"},
					{int64(4), false, float64(0.25), int64(1), float64(2), int64(1), int64(91), int64(0), "{0.5,0.25}", "{t,f}"},
				},
			))

			// 3. Histogram (kind 2) on all-distinct int4 table.
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_hist(a int4)", 0)
			var histVals []string
			for i := 1; i <= 20; i++ {
				histVals = append(histVals, fmt.Sprintf("(%d)", i))
			}
			fixture.StatisticsExec(t, p, b, c, "INSERT INTO pgs_hist VALUES "+strings.Join(histVals, ","), 20)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_hist", 0)
			// Native ANALYZE does not emit physical heap-order correlation (kind 3); PostgreSQL emits it in slot 2.
			wantKind2, wantOp2 := int64(0), int64(0)
			var wantNums2 any
			if b.PG {
				wantKind2, wantOp2, wantNums2 = 3, 97, "{1}"
			}
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT staattnum,stainherit,stanullfrac,stawidth,stadistinct,"+
					"stakind1,staop1::bigint,stacoll1::bigint,stanumbers1,stavalues1::text AS vals1,"+
					"stakind2,staop2::bigint,stacoll2::bigint,stanumbers2::text AS nums2,stavalues2 "+
					"FROM pg_catalog.pg_statistic WHERE starelid='pgs_hist'::regclass",
				[]string{"staattnum", "stainherit", "stanullfrac", "stawidth", "stadistinct", "stakind1", "staop1", "stacoll1", "stanumbers1", "vals1", "stakind2", "staop2", "stacoll2", "nums2", "stavalues2"},
				[]string{"INT2", "BOOL", "FLOAT4", "INT4", "FLOAT4", "INT2", "INT8", "INT8", "_FLOAT4", "TEXT", "INT2", "INT8", "INT8", "TEXT", "ANYARRAY"},
				[][]any{{int64(1), false, float64(0), int64(4), float64(-1), int64(2), int64(97), int64(0), nil, "{1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20}", wantKind2, wantOp2, int64(0), wantNums2, nil}},
			))

			// 4. Inheritance parent + child: ANALYZE parent emits stainherit=false and stainherit=true.
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_inh_p(a int4)", 0)
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_inh_c() INHERITS (pgs_inh_p)", 0)
			fixture.StatisticsExec(t, p, b, c, "INSERT INTO pgs_inh_p VALUES (1),(2)", 2)
			fixture.StatisticsExec(t, p, b, c, "INSERT INTO pgs_inh_c VALUES (3),(4)", 2)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_inh_p", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT staattnum,stainherit,stanullfrac,stawidth,stadistinct FROM pg_catalog.pg_statistic WHERE starelid='pgs_inh_p'::regclass ORDER BY stainherit",
				[]string{"staattnum", "stainherit", "stanullfrac", "stawidth", "stadistinct"},
				[]string{"INT2", "BOOL", "FLOAT4", "INT4", "FLOAT4"},
				[][]any{
					{int64(1), false, float64(0), int64(4), float64(-1)},
					{int64(1), true, float64(0), int64(4), float64(-1)},
				},
			))

			// 5. Partitioned table + leaf partition: parent has stainherit=true, leaf has stainherit=false.
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_part(a int4) PARTITION BY RANGE (a)", 0)
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_part_1 PARTITION OF pgs_part FOR VALUES FROM (0) TO (100)", 0)
			fixture.StatisticsExec(t, p, b, c, "INSERT INTO pgs_part VALUES (1),(2),(3),(4)", 4)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_part", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT c.relname,s.staattnum,s.stainherit FROM pg_catalog.pg_statistic s JOIN pg_class c ON c.oid=s.starelid "+
					"WHERE c.relname IN ('pgs_part','pgs_part_1') ORDER BY c.relname,s.stainherit",
				[]string{"relname", "staattnum", "stainherit"},
				[]string{"NAME", "INT2", "BOOL"},
				[][]any{
					{"pgs_part", int64(1), true},
					{"pgs_part_1", int64(1), false},
				},
			))

			// 6. Materialized view: ANALYZE populates pg_statistic.
			fixture.StatisticsExec(t, p, b, c, "CREATE MATERIALIZED VIEW pgs_mv AS SELECT a FROM pgs_part", 4)
			fixture.StatisticsExec(t, p, b, c, "ANALYZE pgs_mv", 0)
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT staattnum,stainherit,stanullfrac,stawidth,stadistinct FROM pg_catalog.pg_statistic WHERE starelid='pgs_mv'::regclass",
				[]string{"staattnum", "stainherit", "stanullfrac", "stawidth", "stadistinct"},
				[]string{"INT2", "BOOL", "FLOAT4", "INT4", "FLOAT4"},
				[][]any{{int64(1), false, float64(0), int64(4), float64(-1)}},
			))
		})
	}
}

func TestReferencePGStatisticRestoreAndClear(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := fixture.IdentityConnection(t, p.Ctx, b.DB)
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE pgs_imp(a int4, arr int4[], doc tsvector, r int4range, m int4multirange)", 0)
			fixture.StatisticsExec(t, p, b, c, "CREATE INDEX pgs_imp_expr_idx ON pgs_imp ((a + 1))", 0)

			restore := func(rel, attClause, extra string) {
				t.Helper()
				q := fmt.Sprintf("SELECT pg_restore_attribute_stats('schemaname','public','relname','%s',%s,'inherited',false,%s)", rel, attClause, extra)
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(q, []string{"pg_restore_attribute_stats"}, []string{"BOOL"}, [][]any{{true}}))
			}

			// Kinds 1 (MCV), 2 (Histogram), 3 (Correlation) on int4 column a.
			restore("pgs_imp", "'attname','a'",
				"'null_frac',.25::real,'avg_width',4::integer,'n_distinct',5::real,"+
					"'most_common_vals','{1,2}','most_common_freqs','{0.5,0.25}'::real[],'histogram_bounds','{3,5,9}','correlation',.75::real")

			// Kinds 1, 2, 3, 4 (MCElem), 5 (DECHist) on int4[] column arr.
			restore("pgs_imp", "'attname','arr'",
				`'most_common_vals','{"{1,2}","{3}"}','most_common_freqs','{0.5,0.25}'::real[],`+
					`'histogram_bounds','{"{4}","{5,6}"}','correlation',.5::real,`+
					`'most_common_elems','{1,2}','most_common_elem_freqs','{0.5,0.25,0.25,0.5,0}'::real[],`+
					`'elem_count_histogram','{0,1,2,3}'::real[]`)

			// Kinds 4 and 5 on tsvector column doc (element type = text, staop = 98).
			restore("pgs_imp", "'attname','doc'",
				"'most_common_elems','{alpha,beta}','most_common_elem_freqs','{0.5,0.25,0.25,0.5,0}'::real[],'elem_count_histogram','{0,1,2,3}'::real[]")

			// Kinds 7 (BoundsHistogram) then 6 (RangeLengthHistogram + range_empty_frac) on int4range column r.
			// PostgreSQL attribute_stats.c populates slot order 1, 2, 3, 4, 5, 7, 6.
			restore("pgs_imp", "'attname','r'",
				`'range_length_histogram','{1,3,9}','range_empty_frac',.125::real,'range_bounds_histogram','{"[1,2)","[5,9)"}'`)

			// Kinds 1, 7, 6 on int4multirange column m.
			restore("pgs_imp", "'attname','m'",
				`'most_common_vals','{"{[1,2)}","{[5,9)}"}','most_common_freqs','{0.5,0.25}'::real[],`+
					`'range_length_histogram','{1,3,9}','range_empty_frac',.125::real,'range_bounds_histogram','{"[1,2)","[5,9)"}'`)

			// Verify exact slot kinds, operators, collations, numbers, and stavalues (direct & prepared).
			const slotQuery = "SELECT staattnum,stanullfrac,stawidth,stadistinct," +
				"stakind1,staop1::bigint,stacoll1::bigint,stanumbers1::text AS n1,stavalues1::text AS v1," +
				"stakind2,staop2::bigint,stacoll2::bigint,stanumbers2::text AS n2,stavalues2::text AS v2," +
				"stakind3,staop3::bigint,stacoll3::bigint,stanumbers3::text AS n3,stavalues3::text AS v3," +
				"stakind4,staop4::bigint,stacoll4::bigint,stanumbers4::text AS n4,stavalues4::text AS v4," +
				"stakind5,staop5::bigint,stacoll5::bigint,stanumbers5::text AS n5,stavalues5::text AS v5 " +
				"FROM pg_catalog.pg_statistic WHERE starelid='pgs_imp'::regclass ORDER BY staattnum"
			slotCols := []string{
				"staattnum", "stanullfrac", "stawidth", "stadistinct",
				"stakind1", "staop1", "stacoll1", "n1", "v1",
				"stakind2", "staop2", "stacoll2", "n2", "v2",
				"stakind3", "staop3", "stacoll3", "n3", "v3",
				"stakind4", "staop4", "stacoll4", "n4", "v4",
				"stakind5", "staop5", "stacoll5", "n5", "v5",
			}
			slotTypes := []string{
				"INT2", "FLOAT4", "INT4", "FLOAT4",
				"INT2", "INT8", "INT8", "TEXT", "TEXT",
				"INT2", "INT8", "INT8", "TEXT", "TEXT",
				"INT2", "INT8", "INT8", "TEXT", "TEXT",
				"INT2", "INT8", "INT8", "TEXT", "TEXT",
				"INT2", "INT8", "INT8", "TEXT", "TEXT",
			}
			pgStatisticRunBoth(t, p, b, c, fixture.Select(slotQuery, slotCols, slotTypes, [][]any{
				// a (int4): slots 1=MCV(96), 2=Hist(97), 3=Corr(97)
				{int64(1), float64(0.25), int64(4), float64(5),
					int64(1), int64(96), int64(0), "{0.5,0.25}", "{1,2}",
					int64(2), int64(97), int64(0), nil, "{3,5,9}",
					int64(3), int64(97), int64(0), "{0.75}", nil,
					int64(0), int64(0), int64(0), nil, nil,
					int64(0), int64(0), int64(0), nil, nil},
				// arr (int4[]): slots 1=MCV(1070), 2=Hist(1072), 3=Corr(1072), 4=MCElem(96), 5=DECHist(96)
				{int64(2), float64(0), int64(0), float64(0),
					int64(1), int64(1070), int64(0), "{0.5,0.25}", `{"{1,2}","{3}"}`,
					int64(2), int64(1072), int64(0), nil, `{"{4}","{5,6}"}`,
					int64(3), int64(1072), int64(0), "{0.5}", nil,
					int64(4), int64(96), int64(0), "{0.5,0.25,0.25,0.5,0}", "{1,2}",
					int64(5), int64(96), int64(0), "{0,1,2,3}", nil},
				// doc (tsvector): slots 1=MCElem(98, coll 100), 2=DECHist(98, coll 100)
				{int64(3), float64(0), int64(0), float64(0),
					int64(4), int64(98), int64(100), "{0.5,0.25,0.25,0.5,0}", "{alpha,beta}",
					int64(5), int64(98), int64(100), "{0,1,2,3}", nil,
					int64(0), int64(0), int64(0), nil, nil,
					int64(0), int64(0), int64(0), nil, nil,
					int64(0), int64(0), int64(0), nil, nil},
				// r (int4range): slot 1=BoundsHist(kind 7, op 0, coll 0), slot 2=RangeLenHist(kind 6, op 672, coll 0)
				{int64(4), float64(0), int64(0), float64(0),
					int64(7), int64(0), int64(0), nil, `{"[1,2)","[5,9)"}`,
					int64(6), int64(672), int64(0), "{0.125}", "{1,3,9}",
					int64(0), int64(0), int64(0), nil, nil,
					int64(0), int64(0), int64(0), nil, nil,
					int64(0), int64(0), int64(0), nil, nil},
				// m (int4multirange): slot 1=MCV(2860), slot 2=BoundsHist(kind 7, op 0), slot 3=RangeLenHist(kind 6, op 672)
				{int64(5), float64(0), int64(0), float64(0),
					int64(1), int64(2860), int64(0), "{0.5,0.25}", `{"{[1,2)}","{[5,9)}"}`,
					int64(7), int64(0), int64(0), nil, `{"[1,2)","[5,9)"}`,
					int64(6), int64(672), int64(0), "{0.125}", "{1,3,9}",
					int64(0), int64(0), int64(0), nil, nil,
					int64(0), int64(0), int64(0), nil, nil},
			}))

			// Expression index attribute statistics restored via pg_restore_attribute_stats.
			restore("pgs_imp_expr_idx", "'attnum',1::smallint", "'null_frac',.375::real,'avg_width',4::integer,'n_distinct',2::real")
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT staattnum,stainherit,stanullfrac,stawidth,stadistinct FROM pg_catalog.pg_statistic WHERE starelid='pgs_imp_expr_idx'::regclass",
				[]string{"staattnum", "stainherit", "stanullfrac", "stawidth", "stadistinct"},
				[]string{"INT2", "BOOL", "FLOAT4", "INT4", "FLOAT4"},
				[][]any{{int64(1), false, float64(0.375), int64(4), float64(2)}},
			))

			// pg_clear_attribute_stats removes only the targeted (starelid, staattnum, stainherit) row.
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				"SELECT pg_clear_attribute_stats('public','pgs_imp','doc',false)",
				[]string{"pg_clear_attribute_stats"}, []string{"VOID"}, [][]any{{""}},
			))
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT staattnum FROM pg_catalog.pg_statistic WHERE starelid='pgs_imp'::regclass ORDER BY staattnum",
				[]string{"staattnum"}, []string{"INT2"},
				[][]any{{int64(1)}, {int64(2)}, {int64(4)}, {int64(5)}},
			))
		})
	}
}
