package reference_test

import (
	"database/sql"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

const laGiSTCommonInsert = `INSERT INTO la VALUES
	(1, '[0:2]={Top.Z,Top.A,Top.Z}'),
	(2, '{Z.Top,A.Top}'),
	(3, '{Top.Z,Z.Top}'),
	(4, '{}'),
	(5, NULL),
	(6, '{Other}'),
	(7, '[0:2]={Top.Z,Top.A,Top.Z}')`

func laGiSTIDsStep(query string, ids []int64, args ...any) fixture.Step {
	rows := make([][]any, len(ids))
	for i, id := range ids {
		rows[i] = []any{id}
	}
	return fixture.Select(query, []string{"id"}, []string{"INT4"}, rows, args...)
}

func TestReferenceLtreeArrayGiSTQueries(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION ltree", 0))
		run(fixture.Exec("CREATE TABLE la(id integer NOT NULL, v ltree[])", 0))
		run(fixture.Exec(laGiSTCommonInsert, 7))

		// Verify all predicates before index creation.
		laGiSTQueriesMatrix(t, p, b, conn, run)

		// Create siglen=1 GiST index and re-verify.
		run(fixture.Exec("CREATE INDEX la_i ON la USING gist(v gist__ltree_ops(siglen=1))", 0))
		laGiSTQueriesMatrix(t, p, b, conn, run)

		// Verify results are identical with index scans disabled.
		run(fixture.Exec("SET enable_indexscan = off", 0))
		run(fixture.Exec("SET enable_bitmapscan = off", 0))
		laGiSTQueriesMatrix(t, p, b, conn, run)
		run(fixture.Exec("RESET enable_indexscan", 0))
		run(fixture.Exec("RESET enable_bitmapscan", 0))

		// Verify projections, boolean evaluations, and complete column metadata.
		laGiSTQueriesProjections(t, p, b, conn, run)

		// Mutate row 1 to {Top.A,Top.Z,Top.Z}: first-match must return Top.A, never sorted/deduped.
		run(fixture.Exec("UPDATE la SET v = '{Top.A,Top.Z,Top.Z}' WHERE id = 1", 1))
		proj := laGiSTCustomSelect(b,
			"SELECT id, v, v ?~ 'Top.*'::lquery AS first_q, v ?<@ 'Top'::ltree AS first_d FROM la WHERE id = 1",
			[]string{"id", "v", "first_q", "first_d"},
			[]string{"INT4", "_LTREE", "LTREE", "LTREE"},
			[][]any{{int64(1), "{Top.A,Top.Z,Top.Z}", "Top.A", "Top.A"}})
		classRoutes(t, p, b, conn, proj)
	})
}

func laGiSTQueriesMatrix(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	type predCase struct {
		name, directSQL, paramSQL string
		arg                       any
		ids                       []int64
	}
	cases := []predCase{
		{"descendant_lr", "SELECT id FROM la WHERE v <@ 'Top'::ltree ORDER BY id", "SELECT id FROM la WHERE v <@ $1::ltree ORDER BY id", "Top", []int64{1, 3, 7}},
		{"descendant_rl", "SELECT id FROM la WHERE 'Top'::ltree @> v ORDER BY id", "SELECT id FROM la WHERE $1::ltree @> v ORDER BY id", "Top", []int64{1, 3, 7}},
		{"lquery_lr", "SELECT id FROM la WHERE v ~ 'Top.Z'::lquery ORDER BY id", "SELECT id FROM la WHERE v ~ $1::lquery ORDER BY id", "Top.Z", []int64{1, 3, 7}},
		{"lquery_rl", "SELECT id FROM la WHERE 'Top.Z'::lquery ~ v ORDER BY id", "SELECT id FROM la WHERE $1::lquery ~ v ORDER BY id", "Top.Z", []int64{1, 3, 7}},
		{"ltxtquery_lr", "SELECT id FROM la WHERE v @ '(Top & Z)'::ltxtquery ORDER BY id", "SELECT id FROM la WHERE v @ $1::ltxtquery ORDER BY id", "(Top & Z)", []int64{1, 2, 3, 7}},
		{"ltxtquery_rl", "SELECT id FROM la WHERE '(Top & Z)'::ltxtquery @ v ORDER BY id", "SELECT id FROM la WHERE $1::ltxtquery @ v ORDER BY id", "(Top & Z)", []int64{1, 2, 3, 7}},
		{"lquery_arr_lr", "SELECT id FROM la WHERE v ? '{Not,Top.Z}'::lquery[] ORDER BY id", "SELECT id FROM la WHERE v ? $1::lquery[] ORDER BY id", "{Not,Top.Z}", []int64{1, 3, 7}},
		{"lquery_arr_rl", "SELECT id FROM la WHERE '{Not,Top.Z}'::lquery[] ? v ORDER BY id", "SELECT id FROM la WHERE $1::lquery[] ? v ORDER BY id", "{Not,Top.Z}", []int64{1, 3, 7}},
		// Nonmember ancestor operators: exact fallback, never strategy 11.
		{"ancestor_lr", "SELECT id FROM la WHERE v @> 'Top.Z.more'::ltree ORDER BY id", "SELECT id FROM la WHERE v @> $1::ltree ORDER BY id", "Top.Z.more", []int64{1, 3, 7}},
		{"ancestor_rl", "SELECT id FROM la WHERE 'Top.Z.more'::ltree <@ v ORDER BY id", "SELECT id FROM la WHERE $1::ltree <@ v ORDER BY id", "Top.Z.more", []int64{1, 3, 7}},
		// Negation/disjunction and empty lquery[].
		{"ltxtquery_neg", "SELECT id FROM la WHERE v @ '!Top | Other'::ltxtquery ORDER BY id", "SELECT id FROM la WHERE v @ $1::ltxtquery ORDER BY id", "!Top | Other", []int64{6}},
		{"lquery_arr_empty", "SELECT id FROM la WHERE v ? '{}'::lquery[] ORDER BY id", "SELECT id FROM la WHERE v ? $1::lquery[] ORDER BY id", "{}", nil},
		// Whole SQL NULL search argument.
		{"null_search", "SELECT id FROM la WHERE v ~ NULL::lquery ORDER BY id", "SELECT id FROM la WHERE v ~ $1::lquery ORDER BY id", nil, nil},
	}
	for _, tc := range cases {
		run(laGiSTIDsStep(tc.directSQL, tc.ids))
		run(fixture.Prepared(laGiSTIDsStep(tc.paramSQL, tc.ids, tc.arg)))
		held := classHeld(t, p, conn, tc.paramSQL)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(tc.paramSQL, tc.ids, tc.arg))
	}

	// Held parameter reuse with nil, string, and []byte on the same statement.
	const q = "SELECT id FROM la WHERE v ~ $1::lquery ORDER BY id"
	held := classHeld(t, p, conn, q)
	fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(q, nil, nil))
	fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(q, []int64{1, 3, 7}, "Top.Z"))
	fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(q, []int64{1, 3, 7}, []byte("Top.Z")))
}

func laGiSTQueriesProjections(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	// Boolean evaluation for Top.Z match across all 7 rows.
	boolStep := fixture.Select("SELECT id, v ~ 'Top.Z'::lquery AS matched FROM la ORDER BY id",
		[]string{"id", "matched"}, []string{"INT4", "BOOL"},
		[][]any{
			{int64(1), true},
			{int64(2), false},
			{int64(3), true},
			{int64(4), false},
			{int64(5), nil},
			{int64(6), false},
			{int64(7), true},
		})
	classRoutes(t, p, b, conn, boolStep)

	// Stored array and first-match extractors with complete metadata check before iteration and after close.
	const projSQL = "SELECT id, v, v ?~ 'Top.*'::lquery AS first_q, v ?<@ 'Top'::ltree AS first_d FROM la ORDER BY id"
	families := []string{"INT4", "_LTREE", "LTREE", "LTREE"}
	names := []string{"id", "v", "first_q", "first_d"}
	// Native Nullable: id=(false,true), v=(true,true), computed=(false,false).
	nativeKnown := []bool{true, true, false, false}
	nativeNull := []bool{false, true, false, false}
	wantRows := [][]any{
		{int64(1), "[0:2]={Top.Z,Top.A,Top.Z}", "Top.Z", "Top.Z"},
		{int64(2), "{Z.Top,A.Top}", nil, nil},
		{int64(3), "{Top.Z,Z.Top}", "Top.Z", "Top.Z"},
		{int64(4), "{}", nil, nil},
		{int64(5), nil, nil, nil},
		{int64(6), "{Other}", nil, nil},
		{int64(7), "[0:2]={Top.Z,Top.A,Top.Z}", "Top.Z", "Top.Z"},
	}
	step := laGiSTCustomSelect(b, projSQL, names, families, wantRows)
	var retained []*sql.ColumnType
	step.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		retained = cols
		laGiSTCheckColumnMetadata(t, b, cols, names, families, nativeKnown, nativeNull)
	}
	run(step)
	laGiSTCheckColumnMetadata(t, b, retained, names, families, nativeKnown, nativeNull)
	run(fixture.Prepared(step))
	laGiSTCheckColumnMetadata(t, b, retained, names, families, nativeKnown, nativeNull)
}

func laGiSTCustomSelect(b fixture.Backend, query string, columns, families []string, rows [][]any, args ...any) fixture.Step {
	types := append([]string(nil), families...)
	if b.PG {
		for i, f := range types {
			if f == "LTREE" || f == "_LTREE" || f == "_LQUERY" {
				types[i] = ""
			}
		}
	}
	s := fixture.Select(query, columns, types, rows, args...)
	s.CheckRaw = func(t *testing.T, col, _ int, value any) bool {
		if value == nil {
			return true
		}
		switch families[col] {
		case "LTREE", "_LTREE", "_LQUERY":
			want := reflect.TypeFor[string]()
			if b.PG {
				want = reflect.TypeFor[[]byte]()
			}
			if reflect.TypeOf(value) != want {
				t.Fatalf("col %d (%s) raw type = %T, want %v", col, families[col], value, want)
			}
			return true
		}
		return false
	}
	return s
}

func laGiSTConsumeCursor(t *testing.T, b fixture.Backend, rows *sql.Rows, step fixture.Step) {
	t.Helper()
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil || !reflect.DeepEqual(names, step.Columns) {
		t.Fatalf("cursor columns = %v (%v), want %v", names, err, step.Columns)
	}
	meta, err := rows.ColumnTypes()
	if err != nil || len(meta) != len(step.Types) {
		t.Fatalf("cursor column types = %v (%v)", meta, err)
	}
	for i, m := range meta {
		if m.DatabaseTypeName() != step.Types[i] {
			t.Fatalf("cursor col %d type = %q, want %q", i, m.DatabaseTypeName(), step.Types[i])
		}
	}
	values := make([][]any, 0)
	for rows.Next() {
		row := make([]any, len(names))
		dst := make([]any, len(names))
		for i := range row {
			dst[i] = &row[i]
		}
		if err := rows.Scan(dst...); err != nil {
			t.Fatal(err)
		}
		for i, v := range row {
			if step.CheckRaw == nil || !step.CheckRaw(t, i, len(values), v) {
				fixture.AssertRawValue(t, b.PG, step.Types[i], v)
			}
			row[i] = fixture.Normalize(v)
		}
		values = append(values, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := fixture.CompareRows(values, step.Rows, step.Bag); !ok {
		t.Fatalf("cursor rows = %v, want %v", values, step.Rows)
	}
}

func laGiSTCheckColumnMetadata(t *testing.T, b fixture.Backend, cols []*sql.ColumnType, names, families []string, nativeKnown, nativeNull []bool) {
	t.Helper()
	if len(cols) != len(names) {
		t.Fatalf("column count = %d, want %d", len(cols), len(names))
	}
	for i, col := range cols {
		if col.Name() != names[i] {
			t.Fatalf("col %d name = %q, want %q", i, col.Name(), names[i])
		}
		wantType := families[i]
		var wantScan reflect.Type
		switch families[i] {
		case "INT4":
			wantScan = reflect.TypeFor[int64]()
			if b.PG {
				wantScan = reflect.TypeFor[int32]()
			}
		case "BOOL":
			wantScan = reflect.TypeFor[bool]()
		case "LTREE", "_LTREE":
			wantScan = reflect.TypeFor[string]()
			if b.PG {
				wantType = ""
				wantScan = reflect.TypeFor[any]()
			}
		default:
			wantScan = reflect.TypeFor[string]()
		}
		if col.DatabaseTypeName() != wantType || col.ScanType() != wantScan {
			t.Fatalf("col %d (%s): type=%q scan=%v, want type=%q scan=%v",
				i, col.Name(), col.DatabaseTypeName(), col.ScanType(), wantType, wantScan)
		}
		if n, ok := col.Length(); n != 0 || ok {
			t.Fatalf("col %d (%s): Length=(%d,%v), want (0,false)", i, col.Name(), n, ok)
		}
		if prec, scale, ok := col.DecimalSize(); prec != 0 || scale != 0 || ok {
			t.Fatalf("col %d (%s): DecimalSize=(%d,%d,%v), want (0,0,false)", i, col.Name(), prec, scale, ok)
		}
		wantK := !b.PG && nativeKnown[i]
		wantN := wantK && nativeNull[i]
		if n, k := col.Nullable(); n != wantN || k != wantK {
			t.Fatalf("col %d (%s): Nullable=(%v,%v), want (%v,%v)", i, col.Name(), n, k, wantN, wantK)
		}
	}
}
