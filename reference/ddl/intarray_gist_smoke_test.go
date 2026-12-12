package reference_test

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func intarrayGiSTIDSelect(b fixture.Backend, query string, rows [][]any, arg string) fixture.Step {
	s := fixture.Select(query, []string{"id"}, []string{"INT4"}, rows, arg)
	s.RawTypes = []string{"INT4"}
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		fixture.TableDDLColumnTypes(t, b.PG, cols, s.Columns, s.Types, []bool{false})
	}
	return s
}

const intarrayGiSTSmokeSchema = "ia_gist_smoke"

func intarrayGiSTSmokeOverlap(b fixture.Backend, table string, ids ...int64) fixture.Step {
	rows := make([][]any, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, []any{id})
	}
	return intarrayGiSTIDSelect(b, "SELECT id FROM public."+table+" WHERE a OPERATOR(ia_gist_smoke.&&) $1::integer[] ORDER BY id", rows, "{2}")
}

func intarrayGiSTSmokeNegated(b fixture.Backend, table string) fixture.Step {
	return intarrayGiSTIDSelect(b, "SELECT id FROM public."+table+" WHERE a OPERATOR(ia_gist_smoke.@@) $1::ia_gist_smoke.query_int ORDER BY id",
		[][]any{{int64(3)}, {int64(9)}}, "!2")
}

func intarrayGiSTSmokeHeld(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, step fixture.Step) {
	t.Helper()
	stmt, err := c.PrepareContext(p.Ctx, step.Query)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: step.Query}
	fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
}

func intarrayGiSTSmokePhysical(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, table string) {
	t.Helper()
	tx, err := c.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, tx, b.Recorder, s) }
	type node struct {
		Kind      string `json:"Node Type"`
		Relation  string `json:"Relation Name"`
		Index     string `json:"Index Name"`
		Condition string `json:"Index Cond"`
		Plans     []node `json:"Plans"`
	}
	for _, forceIndex := range []bool{false, true} {
		if forceIndex {
			run(fixture.Exec("SET LOCAL enable_seqscan=off", 0))
			run(fixture.Exec("SET LOCAL enable_indexscan=on", 0))
			run(fixture.Exec("SET LOCAL enable_bitmapscan=on", 0))
		} else {
			run(fixture.Exec("SET LOCAL enable_seqscan=on", 0))
			run(fixture.Exec("SET LOCAL enable_indexscan=off", 0))
			run(fixture.Exec("SET LOCAL enable_indexonlyscan=off", 0))
			run(fixture.Exec("SET LOCAL enable_bitmapscan=off", 0))
		}
		for _, tc := range []struct {
			step          fixture.Step
			op, rhs, cast string
		}{
			{intarrayGiSTSmokeOverlap(b, table, 1), "&&", "'{2}'", "integer[]"},
			{intarrayGiSTSmokeNegated(b, table), "@@", "'!2'", "query_int"},
		} {
			query := strings.Replace(tc.step.Query, "$1", tc.rhs, 1)
			var raw []byte
			if err := tx.QueryRowContext(p.Ctx, "EXPLAIN (FORMAT JSON,COSTS OFF) "+query).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var document []struct{ Plan node }
			if err := json.Unmarshal(raw, &document); err != nil || len(document) != 1 {
				t.Fatalf("invalid EXPLAIN document: %s (%v)", raw, err)
			}
			seq, indexed, matching := 0, 0, 0
			var walk func(node, node)
			walk = func(n, parent node) {
				if n.Kind == "Seq Scan" && n.Relation == table {
					seq++
				}
				if n.Index != "" {
					indexed++
				}
				if n.Index == table+"_i" && ((n.Kind == "Index Scan" && n.Relation == table) ||
					(n.Kind == "Bitmap Index Scan" && parent.Kind == "Bitmap Heap Scan" && parent.Relation == table)) &&
					strings.Contains(n.Condition, "a ") && strings.Contains(n.Condition, tc.op) &&
					strings.Contains(n.Condition, tc.rhs) && strings.Contains(n.Condition, tc.cast) {
					matching++
				}
				for _, child := range n.Plans {
					walk(child, n)
				}
			}
			walk(document[0].Plan, node{})
			if forceIndex && (seq != 0 || indexed != 1 || matching != 1) || !forceIndex && (seq != 1 || indexed != 0) {
				t.Fatalf("%s: force index=%t, expected scan for %s (%s): %s", query, forceIndex, table, tc.op, raw)
			}
			run(tc.step)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func TestReferenceIntarrayGiSTFeatureSmoke(t *testing.T) {
	const rangeTable, bigTable = "ia_gist_smoke_range", "ia_gist_smoke_big"
	fixture.SchemaReferenceCleanup(t, intarrayGiSTSmokeSchema)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			intarrayGiSTInstallSchema(run, intarrayGiSTSmokeSchema)
			cases := []struct{ table, class, option, value string }{
				{rangeTable, "gist__int_ops", "numranges", "2"},
				{bigTable, "gist__intbig_ops", "siglen", "1"},
			}
			check := func(physical bool) {
				for _, tc := range cases {
					intarrayGiSTIndexProjection(run, intarrayGiSTSmokeSchema, tc.table, tc.table+"_i", tc.class, "{"+tc.option+"="+tc.value+"}")
					for _, step := range []fixture.Step{intarrayGiSTSmokeOverlap(b, tc.table, 1), intarrayGiSTSmokeNegated(b, tc.table)} {
						run(step)
						run(fixture.Prepared(step))
						intarrayGiSTSmokeHeld(t, p, b, c, step)
					}
					if physical {
						intarrayGiSTSmokePhysical(t, p, b, c, tc.table)
					}
				}
			}
			for _, tc := range cases {
				run(fixture.Exec("CREATE TABLE public."+tc.table+"(id integer NOT NULL,a integer[])", 0))
				run(fixture.Exec("INSERT INTO public."+tc.table+" VALUES (1,'{2,1,2}'),(3,'{}'),(4,NULL),(9,'{10}')", 4))
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+tc.table+"_i ON public."+tc.table+" USING gist(a "+intarrayGiSTSmokeSchema+"."+tc.class+"("+tc.option+"="+tc.value+"))", 0)))
			}
			check(b.PG)
			if !b.PG {
				emitted := fixture.ExtensionDump(t, p.Ctx, p.Native)
				if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
					t.Fatal(err)
				}
				check(false)
			}
			for _, tc := range cases {
				run(fixture.Exec("INSERT INTO public."+tc.table+" VALUES (10,'{2}')", 1))
				intarrayGiSTSmokeHeld(t, p, b, c, intarrayGiSTSmokeOverlap(b, tc.table, 1, 10))
			}
			const oversized = " VALUES (11,'{1,2,3,4}')"
			want := fixture.ControlsReferenceDiagnostic("54000", "input array is too big (3 maximum allowed, 4 current), use gist__intbig_ops opclass instead")
			run(fixture.Prepared(fixture.ErrorDiagnostic("INSERT INTO public."+rangeTable+oversized, want)))
			rows := [][]any{{int64(1), "{2,1,2}"}, {int64(3), "{}"}, {int64(4), nil}, {int64(9), "{10}"}, {int64(10), "{2}"}}
			run(intarrayGiSTData(b, rangeTable, rows))
			run(fixture.Prepared(fixture.Exec("INSERT INTO public."+bigTable+oversized, 1)))
			run(intarrayGiSTData(b, bigTable, append(rows, []any{int64(11), "{1,2,3,4}"})))
			run(fixture.Prepared(intarrayGiSTSmokeOverlap(b, bigTable, 1, 10, 11)))
		})
	}
}
