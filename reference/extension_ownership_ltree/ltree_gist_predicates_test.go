package reference_test

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceLtreeGiSTPredicates(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE EXTENSION ltree", 0))
			run(fixture.Exec("CREATE TABLE ltree_gist_pred(id integer,path ltree)", 0))
			run(fixture.Exec(`INSERT INTO ltree_gist_pred VALUES
				(1,'Top.leaf5.Child'),(2,'Top.leaf10.Child'),(3,'Top.leaf5.Child'),(4,NULL),
				(5,''),(6,'Top'),(7,'leaf5.Top.Child')`, 7))

			lquery := ltreeGiSTPredicatesIDs("path ~ $1::text::lquery", 1, 3)
			lquery.Args = []any{"Top.leaf5.Child"}
			alternatives := ltreeGiSTPredicatesIDs("path ? $1::text::lquery[]", 1, 3)
			alternatives.Args = []any{"{Other.*,Top.leaf5.Child}"}
			hold := func(s fixture.Step) fixture.HeldStatement {
				stmt, err := c.PrepareContext(p.Ctx, s.Query)
				if err != nil {
					t.Fatal(err)
				}
				return fixture.HeldStatement{Executor: c, Statement: stmt, SQL: s.Query}
			}
			pattern, array := hold(lquery), hold(alternatives)
			defer pattern.Statement.Close()
			defer array.Statement.Close()
			for _, indexed := range []bool{false, true} {
				if indexed {
					run(fixture.Exec("CREATE INDEX ltree_gist_pred_g ON ltree_gist_pred USING gist(path gist_ltree_ops(siglen=4))", 0))
				}
				ltreeGiSTPredicatesMatrix(run)
				ltreeGiSTPredicatesProjection(t, b, run)
				fixture.RunStep(t, p.Ctx, pattern, b.Recorder, lquery)
				fixture.RunStep(t, p.Ctx, array, b.Recorder, alternatives)
			}
			if b.PG {
				ltreeGiSTPredicatesPhysical(t, p, b, c)
			}
			ltreeGiSTPredicatesComparison(run)

			bad := fixture.ErrorDiagnostic(alternatives.Query,
				fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls"), "{Top.leaf5.Child,NULL}")
			bad.SelectRows, bad.ErrorStage = true, "execute"
			fixture.RunStep(t, p.Ctx, array, b.Recorder, bad)
			fixture.RunStep(t, p.Ctx, array, b.Recorder, alternatives)
			run(fixture.Exec("UPDATE ltree_gist_pred SET path='Top.leaf5.Child' WHERE id=2", 1))
			run(fixture.Prepared(fixture.Exec("DELETE FROM ltree_gist_pred WHERE id=$1", 1, int64(3))))
			run(fixture.Prepared(fixture.Exec("INSERT INTO ltree_gist_pred VALUES (8,$1::ltree)", 1, "Top.leaf5.Child")))
			updated := ltreeGiSTPredicatesIDs("path ~ $1::text::lquery", 1, 2, 8)
			updated.Args = lquery.Args
			fixture.RunStep(t, p.Ctx, pattern, b.Recorder, updated)
			alternatives.Rows = updated.Rows
			fixture.RunStep(t, p.Ctx, array, b.Recorder, alternatives)

			tx, err := c.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec("UPDATE ltree_gist_pred SET path=NULL WHERE id=1", 1))
			fixture.RunStep(t, p.Ctx, tx, b.Recorder, ltreeGiSTPredicatesIDs("path ~ 'Top.leaf5.Child'::lquery", 2, 8))
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			fixture.RunStep(t, p.Ctx, pattern, b.Recorder, updated)
		})
	}
}

func ltreeGiSTPredicatesIDs(predicate string, ids ...int64) fixture.Step {
	rows := make([][]any, len(ids))
	for i, id := range ids {
		rows[i] = []any{id}
	}
	q := "SELECT id FROM ltree_gist_pred"
	if predicate != "" {
		q += " WHERE " + predicate
	}
	return fixture.Select(q+" ORDER BY id", []string{"id"}, []string{"INT4"}, rows)
}

func ltreeGiSTPredicatesMatrix(run func(fixture.Step)) {
	for _, tc := range []struct {
		op, typ string
		value   any
		reverse bool
		ids     []int64
	}{
		{"<", "ltree", "Top.leaf5.Child", false, []int64{2, 5, 6}},
		{"<=", "ltree", "Top.leaf5.Child", false, []int64{1, 2, 3, 5, 6}},
		{"=", "ltree", "Top.leaf5.Child", false, []int64{1, 3}},
		{">=", "ltree", "Top.leaf5.Child", false, []int64{1, 3, 7}},
		{">", "ltree", "Top.leaf5.Child", false, []int64{7}},
		{"<@", "ltree", "Top", false, []int64{1, 2, 3, 6}},
		{"@>", "ltree", "Top.leaf5.Child", false, []int64{1, 3, 5, 6}},
		{"~", "lquery", "Top.leaf5.Child", false, []int64{1, 3}},
		{"~", "lquery", "Top.leaf5.Child", true, []int64{1, 3}},
		{"~", "lquery", "Top.*{1}.Child", false, []int64{1, 2, 3}},
		{"~", "lquery", "Top.*{1}.Child", true, []int64{1, 2, 3}},
		{"@", "ltxtquery", "leaf5 & Child", false, []int64{1, 3, 7}},
		{"@", "ltxtquery", "leaf5 & Child", true, []int64{1, 3, 7}},
		{"?", "lquery[]", "{Other.*,Top.leaf5.Child}", false, []int64{1, 3}},
		{"?", "lquery[]", "{Other.*,Top.leaf5.Child}", true, []int64{1, 3}},
		{"?", "lquery[]", "{}", false, nil},
		{"?", "lquery[]", "{}", true, nil},
		{"?", "lquery[]", nil, false, nil},
		{"?", "lquery[]", nil, true, nil},
	} {
		literal := "NULL"
		if s, ok := tc.value.(string); ok {
			literal = "'" + s + "'"
		}
		expr := func(value string) string {
			rhs := value + "::" + tc.typ
			if tc.reverse {
				return rhs + " " + tc.op + " path"
			}
			return "path " + tc.op + " " + rhs
		}
		run(ltreeGiSTPredicatesIDs(expr(literal), tc.ids...))
		prepared := ltreeGiSTPredicatesIDs(expr("$1"), tc.ids...)
		prepared.Args = []any{tc.value}
		run(fixture.Prepared(prepared))
	}
	ltreeGiSTPredicatesOrder(run)
}

func ltreeGiSTPredicatesOrder(run func(fixture.Step)) {
	s := ltreeGiSTPredicatesIDs("", 5, 6, 2, 1, 3, 7, 4)
	s.Query = "SELECT id FROM ltree_gist_pred ORDER BY path NULLS LAST,id"
	run(s)
	run(fixture.Prepared(s))
}

func ltreeGiSTPredicatesProjection(t *testing.T, b fixture.Backend, run func(fixture.Step)) {
	t.Helper()
	pathType, pathScan := "LTREE", reflect.TypeFor[string]()
	if b.PG {
		pathType, pathScan = "", reflect.TypeFor[any]()
	}
	const projection = `SELECT path,path ~ 'Top.leaf5.Child'::lquery AS pattern,
		path @ 'leaf5 & Child'::ltxtquery AS labels,
		path ? '{Other.*,Top.leaf5.Child}'::lquery[] AS alternatives,
		path ? '{}'::lquery[] AS empty_queries,path ? NULL::lquery[] AS null_queries FROM ltree_gist_pred`
	for _, tc := range []struct {
		filter string
		rows   [][]any
	}{
		{"", [][]any{
			{"Top.leaf5.Child", true, true, true, false, nil},
			{"Top.leaf10.Child", false, false, false, false, nil},
			{"Top.leaf5.Child", true, true, true, false, nil},
			{nil, nil, nil, nil, nil, nil},
			{"", false, false, false, false, nil},
			{"Top", false, false, false, false, nil},
			{"leaf5.Top.Child", false, true, false, false, nil},
		}},
		{" WHERE id=0", nil},
		{" WHERE id=4", [][]any{{nil, nil, nil, nil, nil, nil}}},
	} {
		s := fixture.Select(projection+tc.filter+" ORDER BY id",
			[]string{"path", "pattern", "labels", "alternatives", "empty_queries", "null_queries"},
			[]string{pathType, "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"}, tc.rows)
		s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			cols, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			for i, col := range cols {
				want := reflect.TypeFor[bool]()
				if i == 0 {
					want = pathScan
				}
				if col.ScanType() != want {
					t.Fatalf("%s ScanType = %v, want %v", col.Name(), col.ScanType(), want)
				}
			}
		}
		s.CheckRaw = func(t *testing.T, col, _ int, value any) bool {
			if col != 0 {
				return false
			}
			want := reflect.TypeFor[string]()
			if b.PG {
				want = reflect.TypeFor[[]byte]()
			}
			if value != nil && reflect.TypeOf(value) != want {
				t.Fatalf("raw ltree value = %T, want %v", value, want)
			}
			return true
		}
		run(s)
		run(fixture.Prepared(s))
	}
}

func ltreeGiSTPredicatesComparison(run func(fixture.Step)) {
	run(fixture.Exec("CREATE INDEX ltree_gist_pred_b ON ltree_gist_pred(path)", 0))
	run(fixture.Exec("CREATE INDEX ltree_gist_pred_h ON ltree_gist_pred USING hash(path)", 0))
	ltreeGiSTPredicatesOrder(run)
	for _, s := range []fixture.Step{
		ltreeGiSTPredicatesIDs("path='Top.leaf5.Child'::ltree", 1, 3),
		ltreeGiSTPredicatesIDs("path=''::ltree", 5),
		ltreeGiSTPredicatesIDs("path IS NULL", 4),
		ltreeGiSTPredicatesIDs("path=NULL::ltree"),
	} {
		run(s)
		run(fixture.Prepared(s))
	}

	// c0K and qek share hash word 1761096310 (the owner test checks the
	// callback independently) but are not equal index keys.
	run(fixture.Exec("CREATE TABLE ltree_gist_pred_hash(id integer,path ltree)", 0))
	run(fixture.Exec("CREATE INDEX ltree_gist_pred_hash_h ON ltree_gist_pred_hash USING hash(path)", 0))
	run(fixture.Exec("INSERT INTO ltree_gist_pred_hash VALUES (1,'c0K'),(2,'qek')", 2))
	for i, value := range []string{"c0K", "qek"} {
		run(fixture.Prepared(fixture.Select("SELECT id FROM ltree_gist_pred_hash WHERE path=$1::ltree",
			[]string{"id"}, []string{"INT4"}, [][]any{{int64(i + 1)}}, value)))
	}
}

func ltreeGiSTPredicatesPhysical(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	tx, err := c.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, tx, b.Recorder, s) }
	// leaf5 and leaf10 both set bit 21 at siglen=4. Enough copies of the
	// nonmatching leaf10 path force multiple pages without pinning a layout.
	run(fixture.Exec("INSERT INTO ltree_gist_pred SELECT n,'Top.leaf10.Child'::ltree FROM generate_series(100,611) AS g(n)", 512))
	type node struct {
		Kind     string `json:"Node Type"`
		Index    string `json:"Index Name"`
		Relation string `json:"Relation Name"`
		Cond     string `json:"Index Cond"`
		Children []node `json:"Plans"`
	}
	for _, indexed := range []bool{true, false} {
		if indexed {
			run(fixture.Exec("SET LOCAL enable_seqscan=off", 0))
		} else {
			for _, q := range []string{"enable_seqscan=on", "enable_indexscan=off", "enable_indexonlyscan=off", "enable_bitmapscan=off"} {
				run(fixture.Exec("SET LOCAL "+q, 0))
			}
		}
		for _, tc := range []struct {
			predicate, op string
			ids           []int64
		}{
			{"path ~ 'Top.leaf5.Child'::lquery", "~", []int64{1, 3}},
			{"path @ 'leaf5 & Child'::ltxtquery", "@", []int64{1, 3, 7}},
		} {
			step := ltreeGiSTPredicatesIDs(tc.predicate, tc.ids...)
			var raw []byte
			if err := tx.QueryRowContext(p.Ctx, "EXPLAIN (FORMAT JSON,COSTS OFF) "+step.Query).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var doc []struct{ Plan node }
			if err := json.Unmarshal(raw, &doc); err != nil || len(doc) != 1 {
				t.Fatalf("invalid EXPLAIN: %s (%v)", raw, err)
			}
			var index, scan bool
			var visit func(node)
			visit = func(n node) {
				index = index || n.Index == "ltree_gist_pred_g" && (n.Kind == "Index Scan" || n.Kind == "Bitmap Index Scan") && strings.Contains(n.Cond, "path "+tc.op+" ")
				scan = scan || n.Kind == "Seq Scan" && n.Relation == "ltree_gist_pred"
				for _, child := range n.Children {
					visit(child)
				}
			}
			visit(doc[0].Plan)
			if index != indexed || scan == indexed {
				t.Fatalf("%s: expected indexed=%t, got %s", step.Query, indexed, raw)
			}
			run(step)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}
