package reference_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	intarrayGiSTInstall = "CREATE EXTENSION intarray SCHEMA ia_provider VERSION '1.5'"
	intarrayGiSTRange   = "ia_provider.gist__int_ops"
	intarrayGiSTBig     = "ia_provider.gist__intbig_ops"
)

var intarrayGiSTClasses = []struct{ name, class, option string }{
	{"range", intarrayGiSTRange, "numranges"},
	{"signature", intarrayGiSTBig, "siglen"},
}

type intarrayGiSTRef struct {
	p *fixture.Pair
	b fixture.Backend
	c *sql.Conn
}

func intarrayGiSTScenario(t *testing.T, body func(*testing.T, intarrayGiSTRef)) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "ia_provider")
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
			r := intarrayGiSTRef{p, b, c}
			r.run(t, fixture.Exec("CREATE SCHEMA ia_provider", 0))
			r.run(t, fixture.Exec("SET search_path TO public", 0))
			body(t, r)
		})
	}
}

func (r intarrayGiSTRef) run(t *testing.T, s fixture.Step) {
	t.Helper()
	fixture.RunStep(t, r.p.Ctx, r.c, r.b.Recorder, s)
}

func (r intarrayGiSTRef) both(t *testing.T, s fixture.Step) {
	t.Helper()
	r.run(t, s)
	r.run(t, fixture.Prepared(s))
}

func (r intarrayGiSTRef) hold(t *testing.T, q string) fixture.HeldStatement {
	t.Helper()
	stmt, err := r.c.PrepareContext(r.p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stmt.Close() })
	return fixture.HeldStatement{Executor: r.c, Statement: stmt, SQL: q}
}

func (r intarrayGiSTRef) arrayRows(q string, rows [][]any, args ...any) fixture.Step {
	cols, types := []string{"id", "a"}, []string{"INT4", "_INT4"}
	s := fixture.ArrayReferenceSelect(q, cols, types, types, rows, r.b.PG, args...)
	arrayMetadata := s.CheckMetadata
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		arrayMetadata(t, rows)
		meta, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		for i, column := range meta {
			value, known := column.Nullable()
			if known != !r.b.PG || value != (!r.b.PG && i == 1) {
				t.Fatalf("column %s Nullable=%t/%t (postgres=%t)", cols[i], value, known, r.b.PG)
			}
		}
	}
	return s
}

type intarrayGiSTPredicate struct {
	schema, operator, typ, value string
	reversed                     bool
}

func (p intarrayGiSTPredicate) sql(rhs string) string {
	rhs += "::" + p.typ
	op := " OPERATOR(" + p.schema + "." + p.operator + ") "
	if p.reversed {
		return rhs + op + "a"
	}
	return "a" + op + rhs
}

func (p intarrayGiSTPredicate) selectSQL(table, rhs string) string {
	return "SELECT id,a FROM ia_provider." + table + " WHERE " + p.sql(rhs) + " ORDER BY id"
}

func intarrayGiSTSelectedRows(ids ...int) [][]any {
	values := [...]any{"{2,1,2}", "{1,2}", "{}", nil, "{-1,3}", "{2,1,2}", "[0:1]={1,2}", "{{1,2},{2,1}}", "{10}", "{2}"}
	rows := make([][]any, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, []any{int64(id), values[id-1]})
	}
	return rows
}

func TestReferenceIntarrayGiSTQueries(t *testing.T) {
	intarrayGiSTScenario(t, func(t *testing.T, r intarrayGiSTRef) {
		r.run(t, fixture.Exec(intarrayGiSTInstall, 0))
		for _, class := range intarrayGiSTClasses {
			t.Run(class.name, func(t *testing.T) {
				table := "gist_query_" + class.name
				index := table + "_i"
				option := "2"
				if class.name == "signature" {
					// With an eight-bit signature, keys {2} and {10} collide.
					option = "1"
				}
				intarrayGiSTQueryClass(t, r, table, index, class.class+"("+class.option+"="+option+")")
			})
		}
	})
}

func intarrayGiSTQueryClass(t *testing.T, r intarrayGiSTRef, table, index, class string) {
	t.Helper()
	qualified := "ia_provider." + table
	r.run(t, fixture.Exec("CREATE TABLE "+qualified+"(id integer NOT NULL,a integer[])", 0))
	r.run(t, fixture.Exec("INSERT INTO "+qualified+` VALUES
		(1,'{2,1,2}'),(2,'{1,2}'),(3,'{}'),(4,NULL),(5,'{-1,3}'),
		(6,'{2,1,2}'),(7,'[0:1]={1,2}'),(8,'{{1,2},{2,1}}'),(9,'{10}')`, 9))

	overlap := intarrayGiSTPredicate{"ia_provider", "&&", "integer[]", "{2}", false}
	cases := []struct {
		pred intarrayGiSTPredicate
		ids  []int
	}{
		{overlap, []int{1, 2, 6, 7, 8}},
		{intarrayGiSTPredicate{"ia_provider", "@>", "integer[]", "{1,2}", false}, []int{1, 2, 6, 7, 8}},
		{intarrayGiSTPredicate{"pg_catalog", "=", "integer[]", "{1,2}", false}, []int{2}},
		{intarrayGiSTPredicate{"ia_provider", "@@", "ia_provider.query_int", "2&!3", false}, []int{1, 2, 6, 7, 8}},
		{intarrayGiSTPredicate{"ia_provider", "@@", "ia_provider.query_int", "!2", false}, []int{3, 5, 9}},
		{intarrayGiSTPredicate{"ia_provider", "@>", "integer[]", "{}", false}, []int{1, 2, 3, 5, 6, 7, 8, 9}},
		{intarrayGiSTPredicate{"pg_catalog", "=", "integer[]", "{}", false}, []int{3}},
		{intarrayGiSTPredicate{"ia_provider", "&&", "integer[]", "{}", false}, nil},
		{intarrayGiSTPredicate{"ia_provider", "<@", "integer[]", "{}", false}, []int{3}},
		{intarrayGiSTPredicate{"ia_provider", "~~", "ia_provider.query_int", "2&!3", true}, []int{1, 2, 6, 7, 8}},
	}
	checkQueries := func() {
		for _, tc := range cases {
			rows := intarrayGiSTSelectedRows(tc.ids...)
			r.run(t, r.arrayRows(tc.pred.selectSQL(table, fixture.ArrayReferenceQuote(tc.pred.value)), rows))
			r.both(t, r.arrayRows(tc.pred.selectSQL(table, "$1"), rows, tc.pred.value))
		}
		r.both(t, r.arrayRows(overlap.selectSQL(table, "$1"), nil, nil))
		r.both(t, r.arrayRows(overlap.selectSQL(table, "NULL"), nil))
		intarrayGiSTProjection(t, r, table, overlap, 4, overlap.value, nil)
		intarrayGiSTProjection(t, r, table, overlap, 1, nil, nil)
		intarrayGiSTProjection(t, r, table, overlap, 2, overlap.value, true)
		intarrayGiSTProjection(t, r, table, overlap, 9, overlap.value, false)
	}

	held := r.hold(t, overlap.selectSQL(table, "$1"))
	checkHeld := func(arg any, ids ...int) {
		fixture.RunStep(t, r.p.Ctx, held, r.b.Recorder, r.arrayRows(held.SQL, intarrayGiSTSelectedRows(ids...), arg))
	}
	checkQueries()
	checkHeld(overlap.value, 1, 2, 6, 7, 8)
	r.run(t, fixture.Exec("CREATE INDEX "+index+" ON "+qualified+" USING gist(a "+class+")", 0))
	checkQueries()
	checkHeld(overlap.value, 1, 2, 6, 7, 8)
	checkHeld(nil)

	if r.b.PG {
		// Only PostgreSQL has these physical plan nodes. Execute each exact
		// explained literal in both modes, not merely a parity query nearby.
		tx, err := r.c.BeginTx(r.p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, indexed := range []bool{false, true} {
			intarrayGiSTMethods(t, r, tx, "SET LOCAL ", indexed)
			for _, tc := range cases {
				if tc.pred.reversed {
					continue // Commutator result is checked, not a separate strategy.
				}
				q := tc.pred.selectSQL(table, fixture.ArrayReferenceQuote(tc.pred.value))
				intarrayGiSTExplain(t, r, tx, q, table, index, tc.pred, indexed && tc.pred.operator != "<@")
				fixture.RunStep(t, r.p.Ctx, tx, r.b.Recorder, r.arrayRows(q, intarrayGiSTSelectedRows(tc.ids...)))
			}
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	}

	// The pool owns the retained cursor on another read connection; pg's
	// streaming rows must not share the connection performing the writes.
	old := r.arrayRows(overlap.selectSQL(table, fixture.ArrayReferenceQuote(overlap.value)), intarrayGiSTSelectedRows(1, 2, 6, 7, 8))
	cursor, err := r.b.DB.QueryContext(r.p.Ctx, old.Query)
	if err != nil {
		t.Fatal(err)
	}
	defer cursor.Close()
	r.run(t, fixture.Prepared(fixture.Exec("INSERT INTO "+qualified+" VALUES ($1::integer,$2::integer[])", 1, 10, "{2}")))
	r.run(t, fixture.Prepared(fixture.Exec("UPDATE "+qualified+" SET a=$1::integer[] WHERE id=$2::integer", 1, "{3}", 1)))
	r.run(t, fixture.Exec("DELETE FROM "+qualified+" WHERE id=6", 1))
	checkHeld(overlap.value, 2, 7, 8, 10)
	fixture.RunStep(t, r.p.Ctx, held, r.b.Recorder, r.arrayRows(held.SQL, [][]any{{int64(1), "{3}"}, {int64(5), "{-1,3}"}}, "{3}"))
	checkHeld(nil)
	r.both(t, r.arrayRows(overlap.selectSQL(table, "$1"), intarrayGiSTSelectedRows(2, 7, 8, 10), overlap.value))
	intarrayGiSTRetained(t, r, cursor, old)
}

func intarrayGiSTProjection(t *testing.T, r intarrayGiSTRef, table string, pred intarrayGiSTPredicate, id int64, probe, want any) {
	t.Helper()
	q := "SELECT id," + pred.sql("$1") + " AS hit FROM ia_provider." + table + " WHERE id=$2::integer"
	s := fixture.Select(q, []string{"id", "hit"}, []string{"INT4", "BOOL"}, [][]any{{id, want}}, probe, id)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		fixture.DriverBasicMetadata(t, rows, r.b.PG, s.Types, []bool{false, false}, 1)
	}
	r.both(t, s)
}

func intarrayGiSTRetained(t *testing.T, r intarrayGiSTRef, cursor *sql.Rows, want fixture.Step) {
	t.Helper()
	want.CheckMetadata(t, cursor)
	var rows [][]any
	for cursor.Next() {
		var id, a any
		if err := cursor.Scan(&id, &a); err != nil {
			t.Fatal(err)
		}
		fixture.AssertRawValue(t, r.b.PG, "INT4", id)
		fixture.AssertRawValue(t, r.b.PG, "_INT4", a)
		rows = append(rows, []any{fixture.Normalize(id), fixture.Normalize(a)})
	}
	if err := cursor.Err(); err != nil {
		t.Fatal(err)
	}
	if _, ok := fixture.CompareRows(rows, want.Rows, false); !ok {
		t.Fatalf("retained rows got %#v want %#v", rows, want.Rows)
	}
}

func intarrayGiSTMethods(t *testing.T, r intarrayGiSTRef, x fixture.Executor, set string, indexed bool) {
	t.Helper()
	seq, idx := "on", "off"
	if indexed {
		seq, idx = "off", "on"
	}
	for _, setting := range []string{"enable_seqscan=" + seq, "enable_indexscan=" + idx, "enable_indexonlyscan=" + idx, "enable_bitmapscan=" + idx} {
		fixture.RunStep(t, r.p.Ctx, x, r.b.Recorder, fixture.Exec(set+setting, 0))
	}
}

type intarrayGiSTPlanNode struct {
	NodeType     string `json:"Node Type"`
	RelationName string `json:"Relation Name"`
	IndexName    string `json:"Index Name"`
	IndexCond    string `json:"Index Cond"`
	Plans        []intarrayGiSTPlanNode
}

func intarrayGiSTExplain(t *testing.T, r intarrayGiSTRef, x interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, q, table, index string, pred intarrayGiSTPredicate, indexed bool) {
	t.Helper()
	var raw []byte
	if err := x.QueryRowContext(r.p.Ctx, "EXPLAIN (FORMAT JSON, COSTS OFF) "+q).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var document []struct{ Plan intarrayGiSTPlanNode }
	if err := json.Unmarshal(raw, &document); err != nil || len(document) != 1 {
		t.Fatalf("%s: invalid EXPLAIN document %s: %v", q, raw, err)
	}
	var seq, chosen, matching int
	var walk func(intarrayGiSTPlanNode, intarrayGiSTPlanNode)
	walk = func(node, parent intarrayGiSTPlanNode) {
		if node.NodeType == "Seq Scan" && node.RelationName == table {
			seq++
		}
		if node.IndexName == index {
			chosen++
			ordinary := node.NodeType == "Index Scan" && node.RelationName == table
			bitmap := node.NodeType == "Bitmap Index Scan" && parent.NodeType == "Bitmap Heap Scan" && parent.RelationName == table
			if (ordinary || bitmap) && intarrayGiSTCondition(node.IndexCond, pred) {
				matching++
			}
		}
		for _, child := range node.Plans {
			walk(child, node)
		}
	}
	walk(document[0].Plan, intarrayGiSTPlanNode{})
	if (indexed && (seq != 0 || chosen != 1 || matching != 1)) || (!indexed && (seq != 1 || chosen != 0)) {
		t.Fatalf("%s: table %s, index %s, indexed=%t, seq/chosen/matching=%d/%d/%d: %s", q, table, index, indexed, seq, chosen, matching, raw)
	}
}

func intarrayGiSTCondition(cond string, pred intarrayGiSTPredicate) bool {
	compact := func(s string) string { return strings.Join(strings.Fields(s), "") }
	cond = strings.Trim(compact(cond), "()")
	for _, op := range []string{pred.operator, "OPERATOR(" + pred.schema + "." + pred.operator + ")"} {
		lhs := "a" + op + fixture.ArrayReferenceQuote(compact(pred.value)) + "::"
		if typ, ok := strings.CutPrefix(cond, lhs); ok {
			return typ == pred.typ || typ == strings.TrimPrefix(pred.typ, "ia_provider.")
		}
	}
	return false
}
