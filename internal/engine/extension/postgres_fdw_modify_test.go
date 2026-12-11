package extension

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type postgresFDWModifyTestSession struct {
	catalog.PostgresFDWSession
	byteaAttribute int32
}

func (s postgresFDWModifyTestSession) LocalColumnBaseType(attribute int32) (sqltype.ID, error) {
	if attribute == s.byteaAttribute {
		return sqltype.Bytea, nil
	}
	return sqltype.Text, nil
}

type postgresFDWModifyTestLease struct {
	catalog.PostgresFDWLease
	bytea *sqltype.Descriptor
}

func (postgresFDWModifyTestLease) ParameterizedConnection() catalog.ExternalSQLParameterizedConnection {
	return nil
}
func (l postgresFDWModifyTestLease) ByteaDescriptor() *sqltype.Descriptor { return l.bytea }

func TestPostgresFDWModify(t *testing.T) {
	request := catalog.ForeignRequest{
		Schema: "local_schema", Table: "local_table",
		TableOptions:  []catalog.ForeignOption{{Name: "schema_name", Value: `remote "schema`}, {Name: "table_name", Value: "select"}},
		ServerOptions: []catalog.ForeignOption{{Name: "batch_size", Value: "5"}},
		Columns: []catalog.ForeignColumn{
			{Attribute: 1, Name: "local_v", Options: []catalog.ForeignOption{{Name: "column_name", Value: `v "quoted`}}},
			{Attribute: 3, Name: "g"}, // attnum 2 is dropped; the layout is compact.
			{Attribute: 4, Name: "k", Options: []catalog.ForeignOption{{Name: "column_name", Value: "id"}}},
		},
	}
	columns := []catalog.PostgresFDWModifyColumn{{Attribute: 1, Slot: 0}, {Attribute: 3, Slot: 1, Default: true}, {Attribute: 4, Slot: 2}}
	t.Run("deparse", func(t *testing.T) {
		spec := catalog.PostgresFDWModifySpec{Operation: catalog.ForeignInsert, WriteColumns: slices.Clone(columns), DoNothing: true}
		m, err := newPostgresFDWModify(request, nil, spec)
		if err != nil {
			t.Fatal(err)
		}
		spec.WriteColumns[0] = catalog.PostgresFDWModifyColumn{Attribute: 3, Slot: 1, Default: true}
		if got, want := m.queryForRows(2), `INSERT INTO "remote ""schema"."select"("v ""quoted", g, id) VALUES ($1, DEFAULT, $2), ($3, DEFAULT, $4) ON CONFLICT DO NOTHING`; got != want {
			t.Fatalf("batch SQL = %q; want %q", got, want)
		}
		if _, err := newPostgresFDWModify(request, nil, spec); err == nil {
			t.Fatal("duplicate write slot accepted")
		}
		spec = catalog.PostgresFDWModifySpec{Operation: catalog.ForeignUpdate, WriteColumns: columns, ReturnColumns: []catalog.PostgresFDWModifyColumn{columns[2], columns[0]}}
		m, err = newPostgresFDWModify(request, postgresFDWModifyTestSession{}, spec)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := m.singleSQL, `UPDATE "remote ""schema"."select" SET "v ""quoted" = $2, g = DEFAULT, id = $3 WHERE ctid = $1 RETURNING id, "v ""quoted"`; got != want {
			t.Fatalf("UPDATE SQL = %q; want %q", got, want)
		}
		spec = catalog.PostgresFDWModifySpec{Operation: catalog.ForeignDelete, ReturnColumns: []catalog.PostgresFDWModifyColumn{columns[0]}}
		m, err = newPostgresFDWModify(request, postgresFDWModifyTestSession{}, spec)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := m.singleSQL, `DELETE FROM "remote ""schema"."select" WHERE ctid = $1 RETURNING "v ""quoted"`; got != want {
			t.Fatalf("DELETE SQL = %q; want %q", got, want)
		}
		if got := postgresFDWScanSQL(request, []string{postgresFDWColumnName(request.Columns[2])}, true); got != `SELECT id, ctid FROM "remote ""schema"."select" FOR UPDATE` {
			t.Fatalf("target scan SQL = %q", got)
		}
		if got := postgresFDWScanSQL(request, nil, true); got != `SELECT ctid FROM "remote ""schema"."select" FOR UPDATE` {
			t.Fatalf("identity-only SQL = %q", got)
		}
	})

	t.Run("batch", func(t *testing.T) {
		for _, test := range []struct {
			name, table, server string
			flags               catalog.PostgresFDWModifySpec
			want                int
		}{
			{name: "server", server: "7", flags: catalog.PostgresFDWModifySpec{WriteColumns: columns}, want: 7},
			{name: "table", server: "7", table: "3", flags: catalog.PostgresFDWModifySpec{WriteColumns: columns}, want: 3},
			{name: "default", flags: catalog.PostgresFDWModifySpec{WriteColumns: columns}, want: 1},
			{name: "wire cap without generated parameter", server: "50000", flags: catalog.PostgresFDWModifySpec{WriteColumns: columns}, want: 32767},
			{name: "constant returning", server: "5", flags: catalog.PostgresFDWModifySpec{WriteColumns: columns, HasReturning: true}, want: 1},
			{name: "row by row", server: "5", flags: catalog.PostgresFDWModifySpec{WriteColumns: columns, RowByRow: true}, want: 1},
			{name: "all generated", server: "70000", flags: catalog.PostgresFDWModifySpec{WriteColumns: columns[1:2]}, want: 70000},
			{name: "zero target columns", server: "5", want: 1},
		} {
			t.Run(test.name, func(t *testing.T) {
				r := request
				r.ServerOptions = nil
				if test.server != "" {
					r.ServerOptions = []catalog.ForeignOption{{Name: "batch_size", Value: test.server}}
				}
				if test.table != "" {
					r.TableOptions = append(slices.Clone(r.TableOptions), catalog.ForeignOption{Name: "batch_size", Value: test.table})
				}
				m, err := newPostgresFDWModify(r, nil, test.flags)
				if err != nil {
					t.Fatal(err)
				}
				if got := m.InsertBatchSize(); got != test.want {
					t.Fatalf("insert batch size = %d; want %d", got, test.want)
				}
				if len(test.flags.WriteColumns) == 0 {
					if got, want := m.singleSQL, `INSERT INTO "remote ""schema"."select" DEFAULT VALUES`; got != want {
						t.Fatalf("DEFAULT VALUES SQL = %q; want %q", got, want)
					}
					if params, n, err := m.bind(t.Context(), catalog.PostgresFDWModifyInput{InsertRows: [][]sqltype.Value{nil}}, sqltype.OutputEnvironment{}); err != nil || len(params) != 0 || n != 1 {
						t.Fatalf("DEFAULT VALUES parameters = %v, %d, %v", params, n, err)
					}
				}
			})
		}
	})

	t.Run("identity and typed transmission", func(t *testing.T) {
		ctx := t.Context()
		targets, err := StockPostgresFDW.AddForeignUpdateTargets(ctx, request, catalog.ForeignUpdate)
		if err != nil || !postgresFDWValidUpdateTargets(&targets) || !slices.Equal(targets.Names, []string{"ctid"}) {
			t.Fatalf("identity descriptor = %#v, %v", targets, err)
		}
		if postgresFDWValidUpdateTargets(&catalog.ForeignUpdateTargets{Names: targets.Names}) {
			t.Fatal("unsealed identity descriptor accepted")
		}
		scan := &postgresFDWScan{tx: &postgresFDWTransaction{}, row: make(catalog.ForeignRow, 1), identity: make(catalog.ForeignRowIdentity, 1)}
		if err := scan.decodeRow(ctx, []catalog.ExternalSQLCell{{Text: "value"}, {Text: "(12,4)"}}); err != nil || scan.row[0] != "value" || scan.identity[0] != "(12,4)" {
			t.Fatalf("identity decode = %v, %v, %v", scan.row, scan.identity, err)
		}
		identity := slices.Clone(scan.identity)
		if err := scan.decodeRow(ctx, []catalog.ExternalSQLCell{{Text: "value"}, {Null: true}}); !errors.Is(err, errPostgresFDWIdentity) || !scan.failed {
			t.Fatalf("NULL identity = %v, failed %v", err, scan.failed)
		}

		m := &postgresFDWModify{operation: catalog.ForeignUpdate, writeSlots: []int{0, 1, -1, 2, 3, 4, 5}, rowParams: 6}
		typ := func(id sqltype.ID) *sqltype.Descriptor {
			for _, d := range sqltype.Builtins() {
				if d.ID() == id {
					return d
				}
			}
			t.Fatalf("missing builtin %v", id)
			return nil
		}
		parse := func(id sqltype.ID, text string) sqltype.Value {
			value, err := typ(id).Input(ctx, text, -1)
			if err != nil {
				t.Fatal(err)
			}
			return value
		}
		text := typ(sqltype.Text)
		input := catalog.PostgresFDWModifyInput{
			Identity: identity,
			UpdateRow: []sqltype.Value{
				sqltype.Null(text), sqltype.String(text, ""), parse(sqltype.Bytea, `\x00ff`),
				parse(sqltype.Date, "2024-09-30"), parse(sqltype.Interval, "2 days 03:04:00"), parse(sqltype.Float8, "1.23456789"),
			},
		}
		env := sqltype.OutputEnvironment{DateStyle: sqltype.DateStyle{Style: sqltype.DateSQL}, IntervalStyle: sqltype.ParseIntervalStyle("iso_8601"), ExtraFloatDigits: -3, FloatPrecisionSet: true, ByteaOutput: sqltype.ByteaEscape}
		params, n, err := m.bind(ctx, input, env)
		want := []catalog.ExternalSQLCell{{Text: "(12,4)"}, {Null: true}, {Text: ""}, {Text: `\x00ff`}, {Text: "2024-09-30"}, {Text: "2 days 03:04:00"}, {Text: "1.23456789"}}
		if err != nil || n != 1 || !slices.Equal(params, want) {
			t.Fatalf("parameters = %#v, %d, %v; want %#v", params, n, err, want)
		}
		input.UpdateRow = input.UpdateRow[:5]
		if _, _, err := m.bind(ctx, input, env); err == nil {
			t.Fatal("missing typed parameter accepted")
		}
		for _, id := range []catalog.ForeignRowIdentity{nil, {nil}, {""}, {"a", "b"}, {[]byte("(12,4)")}} {
			if _, err := postgresFDWIdentityText(id); !errors.Is(err, errPostgresFDWIdentity) {
				t.Fatalf("bad identity %#v: %v", id, err)
			}
		}
	})

	t.Run("count and actual rows", func(t *testing.T) {
		ctx := t.Context()
		m := &postgresFDWModify{tagPrefix: "INSERT 0 "}
		command := catalog.ExternalSQLResult{CommandTag: "INSERT 0 2", RowsAffected: 2}
		if got, err := m.decodeResult(ctx, []catalog.ExternalSQLResult{command}, 3); err != nil || got.Affected != 2 || got.Values != nil {
			t.Fatalf("count-only result = %#v, %v", got, err)
		}
		for _, result := range []catalog.ExternalSQLResult{
			{CommandTag: "INSERT 0 4", RowsAffected: 4},
			{CommandTag: "INSERT 0 1", RowsAffected: 0},
			{CommandTag: "UPDATE 1", RowsAffected: 1},
			{CommandTag: "INSERT 0 0", Tuple: true},
			{CommandTag: "INSERT 0 0", RowCount: 1},
		} {
			if _, err := m.decodeResult(ctx, []catalog.ExternalSQLResult{result}, 3); !errors.Is(err, errPostgresFDWModifyResult) {
				t.Fatalf("incoherent result %#v: %v", result, err)
			}
		}
		for _, results := range [][]catalog.ExternalSQLResult{nil, {command, command}} {
			if _, err := m.decodeResult(ctx, results, 3); !errors.Is(err, errPostgresFDWModifyResult) {
				t.Fatalf("incoherent result series %#v: %v", results, err)
			}
		}

		m, err := newPostgresFDWModify(request, postgresFDWModifyTestSession{byteaAttribute: 1}, catalog.PostgresFDWModifySpec{
			Operation: catalog.ForeignDelete, ReturnColumns: []catalog.PostgresFDWModifyColumn{columns[0]},
		})
		if err != nil {
			t.Fatal(err)
		}
		var lease postgresFDWModifyTestLease
		for _, d := range sqltype.Builtins() {
			if d.ID() == sqltype.Bytea {
				lease.bytea = d
				break
			}
		}
		m.tx = &postgresFDWTransaction{lease: lease}
		returned := catalog.ExternalSQLResult{CommandTag: "DELETE 0", Tuple: true, Columns: []catalog.ExternalSQLColumn{{TypeOID: uint32(sqltype.Bytea)}}}
		if got, err := m.decodeResult(ctx, []catalog.ExternalSQLResult{returned}, 1); err != nil || got.Affected != 0 || got.Values != nil {
			t.Fatalf("zero effect result = %#v, %v", got, err)
		}
		returned.CommandTag, returned.RowCount, returned.RowsAffected = "DELETE 1", 1, 1
		if _, err := m.decodeResult(ctx, []catalog.ExternalSQLResult{returned}, 1); !errors.Is(err, errPostgresFDWModifyResult) {
			t.Fatalf("missing returned cell = %v", err)
		}
		returned.Cells = []catalog.ExternalSQLCell{{Text: `\x0027ff`}}
		if got, err := m.decodeResult(ctx, []catalog.ExternalSQLResult{returned}, 1); err != nil || got.Affected != 1 || len(got.Values) != 1 || got.Values[0] != "\x00'\xff" {
			t.Fatalf("actual BYTEA result = %#v, %v", got, err)
		}
		returned.Cells[0].Text = `\xzz`
		_, err = m.decodeResult(ctx, []catalog.ExternalSQLResult{returned}, 1)
		var local *catalog.ForeignColumnInputError
		if !errors.As(err, &local) || local.Attribute != 1 {
			t.Fatalf("local input error = %v", err)
		}
	})

	t.Run("startup gate and diagnostics", func(t *testing.T) {
		r := request
		r.Transaction = &postgresFDWTransaction{lease: postgresFDWModifyTestLease{}}
		_, err := StockPostgresFDW.BeginPostgresFDWModify(t.Context(), r, catalog.PostgresFDWModifySpec{Operation: catalog.ForeignInsert})
		var absent *catalog.ExternalSQLUnavailableError
		if !errors.As(err, &absent) || absent.Capability != "postgres_fdw parameterized remote execution" {
			t.Fatalf("scan-only startup error = %v", err)
		}
		if got := postgresRemoteError(context.Canceled, "query"); got != context.Canceled {
			t.Fatalf("cancellation rewritten = %v", got)
		}
		remote := sqlstate.New("23514", "remote check failed")
		remote.Detail, remote.Hint, remote.Context, remote.Constraint = "detail", "hint", "remote function", "remote name"
		query := `INSERT INTO remote_table(id) VALUES ($1), ($2)`
		var diag *sqlstate.Error
		if err := postgresRemoteError(remote, query); !errors.As(err, &diag) || diag.Code != "23514" || diag.Message != "remote check failed" ||
			diag.Detail != "detail" || diag.Hint != "hint" || diag.Context != "remote function\nremote SQL command: "+query || diag.Constraint != "" {
			t.Fatalf("projected diagnostic = %#v, %v", diag, err)
		}
	})
}
