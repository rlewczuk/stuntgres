package reference_test

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	segGiSTTable    = "public.seg_oracle"
	segGiSTIndex    = "seg_oracle_i"
	segGiSTExplicit = "seg_oracle_explicit_i"
	segGiSTPath     = "SET search_path TO seg_idx,public"
	segGiSTProbe    = "0 .. 1"
	segGiSTData     = "SELECT id,s FROM " + segGiSTTable + " ORDER BY id"
	segGiSTDefault  = "CREATE INDEX " + segGiSTIndex + " ON " + segGiSTTable + " USING gist(s)"
)

// Strategy numbers are one-based. The backers retain the scalar provider's
// semantics: only equality sees the annotations or significance counts.
type segGiSTStrategy struct {
	op, column, backer string
	ids                []int64
}

var segGiSTStrategies = [...]segGiSTStrategy{
	{"<<", "left_of", "seg_left", []int64{9}},
	{"&<", "over_left", "seg_over_left", []int64{1, 2, 3, 5, 8, 9}},
	{"&&", "overlap", "seg_overlap", []int64{1, 2, 3, 4, 5, 8}},
	{"&>", "over_right", "seg_over_right", []int64{2, 3, 4, 5, 6, 8}},
	{">>", "right_of", "seg_right", []int64{6}},
	{"=", "same", "seg_same", []int64{2, 8}},
	{"@>", "contains", "seg_contains", []int64{2, 3, 8}},
	{"<@", "contained", "seg_contained", []int64{2, 3, 5, 8}},
}

var segGiSTSeedRows = [][]any{
	{int64(1), ".. 0"}, {int64(2), "0 .. 1"}, {int64(3), "~0 .. >1"},
	{int64(4), "1 .."}, {int64(5), "1"}, {int64(6), "2 .. 3"},
	{int64(7), nil}, {int64(8), "0 .. 1"}, {int64(9), "-2 .. -1"},
}

var segGiSTWrittenRows = [][]any{
	{int64(1), ".. 0"}, {int64(3), "~0 .. >1"}, {int64(4), "1 .."},
	{int64(5), "1"}, {int64(6), "~1 .. >2"}, {int64(7), nil},
	{int64(8), "0 .. 1"}, {int64(9), "-2 .. -1"}, {int64(10), "-1 .. 0"},
}

var segGiSTWrittenOverlap = []int64{1, 3, 4, 5, 6, 8, 10}

func segGiSTScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn)) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "seg_idx")
	queryIntScenario(t, body)
}

func segGiSTSeed(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor) {
	t.Helper()
	for _, s := range []fixture.Step{
		fixture.Exec("CREATE SCHEMA seg_idx", 0),
		fixture.Exec("CREATE EXTENSION seg WITH SCHEMA seg_idx", 0),
		fixture.Exec(segGiSTPath, 0),
		fixture.Exec("CREATE TABLE "+segGiSTTable+"(id integer NOT NULL,s seg_idx.seg)", 0),
		fixture.Exec("INSERT INTO "+segGiSTTable+` VALUES
			(1,'.. 0'),(2,'0 .. 1'),(3,'~0 .. >1'),(4,'1 ..'),(5,'1'),
			(6,'2 .. 3'),(7,NULL),(8,'0 .. 1'),(9,'-2 .. -1')`, 9),
	} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
	}
}

func segGiSTWriteCorpus(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor) {
	t.Helper()
	for _, q := range []string{
		"UPDATE " + segGiSTTable + " SET s='~1 .. >2' WHERE id=6",
		"DELETE FROM " + segGiSTTable + " WHERE id=2",
		"INSERT INTO " + segGiSTTable + " VALUES (10,'-1 .. 0')",
	} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(fixture.Exec(q, 1)))
	}
}

func segGiSTCreateExplicit(index, table, column, class string) string {
	return "CREATE INDEX " + index + " ON " + table + " USING gist(" + column + " " + class + ") WITH (buffering=off,fillfactor=80)"
}

func segGiSTIDMetadata(t *testing.T, b fixture.Backend, c *sql.ColumnType) {
	t.Helper()
	want := reflect.TypeFor[int64]()
	if b.PG {
		want = reflect.TypeFor[int32]()
	}
	if c.Name() != "id" || c.DatabaseTypeName() != "INT4" || c.ScanType() != want {
		t.Fatalf("id metadata: %q/%q/%v, want id/INT4/%v", c.Name(), c.DatabaseTypeName(), c.ScanType(), want)
	}
}

func segGiSTIDs(b fixture.Backend, query string, ids []int64, args ...any) fixture.Step {
	var rows [][]any
	for _, id := range ids {
		rows = append(rows, []any{id})
	}
	step := fixture.Select(query, []string{"id"}, []string{"INT4"}, rows, args...)
	step.CheckMetadata = func(t *testing.T, r *sql.Rows) {
		cols, err := r.ColumnTypes()
		if err != nil || len(cols) != 1 {
			t.Fatalf("id columns: %v (%v)", cols, err)
		}
		segGiSTIDMetadata(t, b, cols[0])
	}
	return step
}

func segGiSTFilter(b fixture.Backend, op string, rhs any, ids ...int64) fixture.Step {
	return segGiSTIDs(b, "SELECT id FROM "+segGiSTTable+" WHERE s "+op+" $1::seg_idx.seg ORDER BY id", ids, rhs)
}

func segGiSTDataStep(b fixture.Backend, q, column string, want [][]any) fixture.Step {
	names := []string{"id", column}
	step := segSelect(b, q, names, want)
	step.CheckMetadata = func(t *testing.T, r *sql.Rows) {
		cols, err := r.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		segMetadata(t, b.PG, cols, names, []bool{false, true})
		segGiSTIDMetadata(t, b, cols[0])
	}
	return step
}

func segGiSTHold(t *testing.T, p *fixture.Pair, c *sql.Conn, query string) fixture.HeldStatement {
	t.Helper()
	stmt, err := c.PrepareContext(p.Ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	return fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
}

func segGiSTQueryCases(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor) {
	t.Helper()
	both := func(s fixture.Step) { segIntervalBoth(t, p, b, c, s) }
	both(segGiSTDataStep(b, segGiSTData, "s", segGiSTSeedRows))
	both(segGiSTDataStep(b, "SELECT id,s FROM "+segGiSTTable+" WHERE id=99 ORDER BY id", "s", nil))
	for _, tc := range segGiSTStrategies {
		both(segGiSTFilter(b, tc.op, segGiSTProbe, tc.ids...))
		both(segGiSTFilter(b, tc.op, nil))
	}
	both(segGiSTFilter(b, "&&", ".. 0", 1, 2, 3, 8, 9))
	both(segGiSTFilter(b, "&&", "0 ..", 1, 2, 3, 4, 5, 6, 8))
	both(segGiSTIDs(b, "SELECT id FROM "+segGiSTTable+" WHERE s IS NULL ORDER BY id", []int64{7}))
	both(segGiSTIDs(b, "SELECT id FROM "+segGiSTTable+" WHERE s IS NOT NULL ORDER BY id", []int64{1, 2, 3, 4, 5, 6, 8, 9}))

	for _, tc := range []struct {
		left, right string
		id          int
		args        []any
		want        [][]any
	}{
		{"s::seg_idx.seg", "$1::seg_idx.seg", 7, []any{segGiSTProbe}, [][]any{make([]any, 8)}},
		{"s::seg_idx.seg", "$1::seg_idx.seg", 2, []any{nil}, [][]any{make([]any, 8)}},
		{"$1::seg_idx.seg", "s::seg_idx.seg", 2, []any{nil}, [][]any{make([]any, 8)}},
		{"s::seg_idx.seg", "$1::seg_idx.seg", 2, []any{segGiSTProbe}, [][]any{{false, true, true, true, false, true, true, true}}},
		{"s::seg_idx.seg", "$1::seg_idx.seg", 3, []any{segGiSTProbe}, [][]any{{false, true, true, true, false, false, true, true}}},
		{"$1::seg_idx.seg", "$2::seg_idx.seg", 5, []any{"1.0", "1.00"}, [][]any{{false, true, true, true, false, false, true, true}}},
		{"s::seg_idx.seg", "$1::seg_idx.seg", 99, []any{segGiSTProbe}, nil},
	} {
		var expr, names []string
		for _, strategy := range segGiSTStrategies {
			expr = append(expr, tc.left+" "+strategy.op+" "+tc.right+" AS "+strategy.column)
			names = append(names, strategy.column)
		}
		q := "SELECT " + strings.Join(expr, ",") + " FROM " + segGiSTTable + " WHERE id=" + strconv.Itoa(tc.id)
		both(segIntervalSelect(b, q, names, segIntervalTypes, tc.want, false, tc.args...))
	}
}

func TestReferenceSegGiSTQueries(t *testing.T) {
	segGiSTScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		segGiSTSeed(t, p, b, c)
		segGiSTQueryCases(t, p, b, c)
		overlap := segGiSTFilter(b, "&&", segGiSTProbe, 1, 2, 3, 4, 5, 8)
		held := segGiSTHold(t, p, c, overlap.Query)
		defer held.Statement.Close()
		fixture.RunStep(t, p.Ctx, held, b.Recorder, overlap)
		if b.PG {
			segGiSTPhysical(t, p, b, c, false, segGiSTProbe, segGiSTStrategies[:])
			segGiSTPhysicalOpen(t, p, b, c, false)
		}
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(segGiSTDefault, 0))
		segGiSTQueryCases(t, p, b, c)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, overlap)
		if b.PG {
			segGiSTPhysical(t, p, b, c, true, segGiSTProbe, segGiSTStrategies[:])
			segGiSTPhysicalOpen(t, p, b, c, true)
		}
		before := segGiSTOriginal.indexIDs(t, p, c, segGiSTIndex)
		segGiSTWriteCorpus(t, p, b, c)
		after := segGiSTFilter(b, "&&", segGiSTProbe, segGiSTWrittenOverlap...)
		checkCommitted := func() {
			fixture.RunStep(t, p.Ctx, held, b.Recorder, after)
			segIntervalBoth(t, p, b, c, segGiSTFilter(b, "=", segGiSTProbe, 8))
			segIntervalBoth(t, p, b, c, segGiSTDataStep(b, segGiSTData, "s", segGiSTWrittenRows))
			if got := segGiSTOriginal.indexIDs(t, p, c, segGiSTIndex); !reflect.DeepEqual(got, before) {
				t.Fatalf("catalog identities changed: %v want %v", got, before)
			}
		}
		checkCommitted()
		tx, err := c.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec("INSERT INTO "+segGiSTTable+" VALUES (11,'1')", 1))
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec("UPDATE "+segGiSTTable+" SET s=NULL WHERE id=6", 1))
		segIntervalBoth(t, p, b, tx, segGiSTFilter(b, "&&", segGiSTProbe, 1, 3, 4, 5, 8, 10, 11))
		segIntervalBoth(t, p, b, tx, segGiSTIDs(b, "SELECT id FROM "+segGiSTTable+" WHERE s IS NULL ORDER BY id", []int64{6, 7}))
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		checkCommitted()
	})
}

func segGiSTPhysicalOpen(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, indexed bool) {
	t.Helper()
	for _, tc := range []struct {
		probe string
		ids   []int64
	}{
		{".. 0", []int64{1, 2, 3, 8, 9}},
		{"0 ..", []int64{1, 2, 3, 4, 5, 6, 8}},
	} {
		overlap := segGiSTStrategies[2]
		overlap.ids = tc.ids
		segGiSTPhysical(t, p, b, c, indexed, tc.probe, []segGiSTStrategy{overlap})
	}
}

// Only PostgreSQL owns a physical access path. Check the node's clause and the
// result of exactly the same SQL under the same transaction-local settings.
func segGiSTPhysical(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, indexed bool, probe string, strategies []segGiSTStrategy) {
	t.Helper()
	tx, err := c.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if indexed {
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec("SET LOCAL enable_seqscan=off", 0))
	}
	type node struct {
		Type      string `json:"Node Type"`
		Relation  string `json:"Relation Name"`
		Index     string `json:"Index Name"`
		Filter    string `json:"Filter"`
		IndexCond string `json:"Index Cond"`
		Children  []node `json:"Plans"`
	}
	for _, tc := range strategies {
		step := segGiSTFilter(b, tc.op, probe, tc.ids...)
		step.Query = strings.Replace(step.Query, "$1", queryIntLiteral(probe), 1)
		step.Args = nil
		var raw []byte
		if err := tx.QueryRowContext(p.Ctx, "EXPLAIN (FORMAT JSON,COSTS OFF) "+step.Query).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var document []struct{ Plan node }
		if err := json.Unmarshal(raw, &document); err != nil || len(document) != 1 {
			t.Fatalf("invalid EXPLAIN for %s: %s (%v)", step.Query, raw, err)
		}
		matches := func(clause string) bool {
			return strings.Contains(clause, "s "+tc.op+" ") && strings.Contains(clause, queryIntLiteral(probe))
		}
		var found, matching int
		var visit func(node)
		visit = func(n node) {
			if indexed && n.Index == segGiSTIndex {
				found++
				if (n.Type == "Index Scan" || n.Type == "Index Only Scan" || n.Type == "Bitmap Index Scan") && matches(n.IndexCond) {
					matching++
				}
			} else if !indexed && n.Type == "Seq Scan" && n.Relation == "seg_oracle" {
				found++
				if matches(n.Filter) {
					matching++
				}
			}
			for _, child := range n.Children {
				visit(child)
			}
		}
		visit(document[0].Plan)
		if found != 1 || matching != 1 {
			t.Fatalf("indexed=%v: no unique scan and matching clause for %s: %s", indexed, step.Query, raw)
		}
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, step)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}
