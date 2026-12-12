package reference_test

import (
	"bytes"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func brinMaintenanceSeed(run func(fixture.Step)) {
	run(fixture.Exec("CREATE TABLE t(id INT,n INT)", 0))
	run(fixture.Exec("INSERT INTO t VALUES(1,1),(2,9),(3,4),(4,NULL),(5,7)", 5))
	run(fixture.Exec("CREATE INDEX bx ON t USING brin(n)", 0))
}
func brinMaintenanceChanged(query string, count any, args ...any) fixture.Step {
	return fixture.Select(query, []string{"changed"}, []string{"INT4"}, [][]any{{count}}, args...)
}
func brinMaintenanceDesum(block int64) fixture.Step {
	return fixture.Select("SELECT pg_catalog.brin_desummarize_range('bx', $1::bigint) AS result", []string{"result"}, []string{"VOID"}, [][]any{{""}}, block)
}
func brinMaintenanceQuery(run func(fixture.Step)) {
	run(brinIndexIDs("n=4", 3))
	run(brinIndexIDs("n>=4", 2, 3, 5))
	run(brinIndexIDs("n IS NULL", 4))
	run(brinIndexIDs("n=5"))
}

func TestReferenceBrinMaintenanceCounts(t *testing.T) {
	brinIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		brinMaintenanceSeed(run)
		run(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(0)))
		brinMaintenanceQuery(run)
		for range 2 {
			run(brinMaintenanceDesum(0))
		}
		brinMaintenanceQuery(run)
		for _, prepared := range []bool{false, true} {
			for _, count := range []int64{1, 0} {
				s := brinMaintenanceChanged("SELECT pg_catalog.brin_summarize_range($1::regclass,$2::bigint) AS changed", count, "bx", int64(0))
				if prepared {
					s = fixture.Prepared(s)
				}
				run(s)
			}
			run(brinMaintenanceDesum(0))
		}
		for _, count := range []int64{1, 0} {
			run(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", count))
		}
		run(brinMaintenanceDesum(0))
		for _, count := range []int64{1, 0} {
			run(brinMaintenanceChanged("SELECT brin_summarize_range('bx',4294967295) AS changed", count))
		}
		run(brinMaintenanceChanged("SELECT brin_summarize_range('bx',4294967294) AS changed", int64(0)))
		run(brinMaintenanceDesum(4294967294))
		run(fixture.Select("SELECT * FROM brin_summarize_range('bx',0)", []string{"brin_summarize_range"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(fixture.Exec("SELECT brin_summarize_range('bx',0)", 1))
		brinMaintenanceQuery(run)
		run(fixture.Exec("CREATE TABLE empty_brin(n INT)", 0))
		run(fixture.Exec("CREATE INDEX be ON empty_brin USING brin(n)", 0))
		run(brinMaintenanceChanged("SELECT brin_summarize_new_values('be') AS changed", int64(0)))
		run(fixture.Exec("INSERT INTO t VALUES(6,4)", 1))
		run(fixture.Exec("CREATE INDEX bp ON t USING brin(abs(n),id) WHERE id>1", 0))
		for phase := range 3 {
			if phase == 1 {
				run(fixture.Select("SELECT brin_desummarize_range('bp',0) AS result", []string{"result"}, []string{"VOID"}, [][]any{{""}}))
			}
			if phase == 2 {
				run(brinMaintenanceChanged("SELECT brin_summarize_range('bp',0) AS changed", int64(1)))
			}
			run(brinIndexIDs("id>1 AND abs(n)=4", 3, 6))
			run(brinIndexIDs("id>1 AND n>=4", 2, 3, 5, 6))
			run(brinIndexIDs("id>1 AND n=5"))
		}
	})
}

func TestReferenceBrinMaintenanceNulls(t *testing.T) {
	brinIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		brinMaintenanceSeed(run)
		for _, query := range []string{
			"SELECT brin_summarize_new_values(NULL::regclass) AS changed",
			"SELECT brin_summarize_range(NULL::regclass,-1) AS changed",
			"SELECT brin_summarize_range('bx',NULL::bigint) AS changed",
			"SELECT brin_summarize_range($1::regclass,$2::bigint) AS changed",
		} {
			var args []any
			if strings.Contains(query, "$1") {
				args = []any{nil, int64(-1)}
			}
			s := brinMaintenanceChanged(query, nil, args...)
			run(s)
			run(fixture.Prepared(s))
		}
		for _, query := range []string{"SELECT brin_desummarize_range(NULL::regclass,-1) AS result", "SELECT brin_desummarize_range('bx',NULL::bigint) AS result"} {
			s := fixture.Select(query, []string{"result"}, []string{"VOID"}, [][]any{{nil}})
			run(s)
			run(fixture.Prepared(s))
		}
		run(brinMaintenanceChanged("SELECT brin_summarize_new_values('bx') AS changed", int64(0)))
	})
}

func TestReferenceBrinMaintenanceMetadata(t *testing.T) {
	brinIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		brinMaintenanceSeed(run)
		run(fixture.Select("SELECT oid::bigint,proname,prorettype::bigint,proisstrict,provolatile,proparallel,proretset FROM pg_proc WHERE proname IN ('brin_summarize_new_values','brin_summarize_range','brin_desummarize_range') ORDER BY oid",
			[]string{"oid", "proname", "prorettype", "proisstrict", "provolatile", "proparallel", "proretset"},
			[]string{"INT8", "NAME", "INT8", "BOOL", "CHAR", "CHAR", "BOOL"},
			[][]any{{int64(3952), "brin_summarize_new_values", int64(23), true, "v", "u", false}, {int64(3999), "brin_summarize_range", int64(23), true, "v", "u", false}, {int64(4014), "brin_desummarize_range", int64(2278), true, "v", "u", false}}))
		for _, tc := range []struct {
			query, label, typ string
			scan              reflect.Type
			value             any
		}{
			{"SELECT brin_summarize_new_values('bx')", "brin_summarize_new_values", "INT4", reflect.TypeOf(int64(0)), int64(0)},
			{"SELECT brin_summarize_range('bx',0)", "brin_summarize_range", "INT4", reflect.TypeOf(int64(0)), int64(0)},
			{"SELECT brin_desummarize_range('bx',0)", "brin_desummarize_range", "VOID", reflect.TypeOf(""), ""},
		} {
			s := fixture.Select(tc.query, []string{tc.label}, []string{tc.typ}, [][]any{{tc.value}})
			s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
				types, err := rows.ColumnTypes()
				if err != nil || len(types) != 1 {
					t.Fatal(types, err)
				}
				want := tc.scan
				if b.PG && tc.typ == "INT4" {
					want = reflect.TypeOf(int32(0))
				}
				if b.PG && tc.typ == "VOID" {
					want = reflect.TypeFor[any]()
				}
				if types[0].ScanType() != want {
					t.Fatal("scan type", types[0].ScanType(), want)
				}
				if _, known := types[0].Nullable(); known {
					t.Fatal("computed nullability must be unknown")
				}
			}
			run(s)
			run(fixture.Prepared(s))
		}
		if b.PG {
			return
		}
		rows, err := p.Native.QueryContext(p.Ctx, "SELECT brin_summarize_range('bx',0) AS changed")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil || !reflect.DeepEqual(columns, []string{"changed"}) {
			t.Fatal(columns, err)
		}
		if !rows.Next() {
			t.Fatal(rows.Err())
		}
		var changed int64
		if err := rows.Scan(&changed); err != nil || changed != 1 {
			t.Fatal(changed, err)
		}
		if rows.Next() || rows.Err() != nil {
			t.Fatal(rows.Err())
		}
	})
}
