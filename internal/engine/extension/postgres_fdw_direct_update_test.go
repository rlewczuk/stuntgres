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

type postgresFDWDirectTestEndpoint struct {
	catalog.PostgresFDWLease
	results []catalog.ExternalSQLResult
	err     error
	calls   int
	query   string
	params  []catalog.ExternalSQLCell
}

func (e *postgresFDWDirectTestEndpoint) ParameterizedConnection() catalog.ExternalSQLParameterizedConnection {
	return e
}

func (e *postgresFDWDirectTestEndpoint) ExecuteParams(_ context.Context, query string, params []catalog.ExternalSQLCell) ([]catalog.ExternalSQLResult, error) {
	e.calls++
	e.query, e.params = query, slices.Clone(params)
	return e.results, e.err
}

func TestPostgresFDWDirectUpdate(t *testing.T) {
	expr := func(kind string, id sqltype.ID, args ...catalog.ForeignQueryExpression) catalog.ForeignQueryExpression {
		return catalog.ForeignQueryExpression{Kind: kind, Type: catalog.ForeignQuerySlot{TypeOID: uint32(id), TypeModifier: -1}, Arguments: args}
	}
	request := catalog.ForeignRequest{
		Schema: "local", Table: "target", ExternalSQL: postgresFDWModifyTestSession{},
		TableOptions: []catalog.ForeignOption{{Name: "schema_name", Value: `remote "schema`}, {Name: "table_name", Value: "select"}},
		Columns: []catalog.ForeignColumn{
			{Attribute: 1, Name: "local_v", TypeOID: uint32(sqltype.Text), TypeModifier: -1, Options: []catalog.ForeignOption{{Name: "column_name", Value: `v "quoted`}}},
			{Attribute: 3, Name: "flag", TypeOID: uint32(sqltype.Bool), TypeModifier: -1},
			{Attribute: 4, Name: "id", TypeOID: uint32(sqltype.Int4), TypeModifier: -1},
		},
	}
	target := expr("parameter", sqltype.Text)
	target.Parameter = 2
	id := expr("slot", sqltype.Int4)
	id.Slot = 2
	arg := expr("parameter", sqltype.Int2)
	arg.Parameter = 1
	key := expr("comparison", sqltype.Bool, id, expr("cast", sqltype.Int4, arg))
	key.Operator, key.Namespace, key.RoutineOID, key.RoutineName = "=", "pg_catalog", 65, "int4eq"
	column := expr("slot", sqltype.Text)
	collated := expr("collate", sqltype.Text, column)
	collated.Type.CollationOID = 950
	literal := expr("literal", sqltype.Text)
	const private = `won't interpolate'); SELECT 1; --`
	literal.Literal, literal.Type.CollationOID = private, 950
	cmp := expr("comparison", sqltype.Bool, collated, literal)
	cmp.Operator, cmp.Namespace, cmp.RoutineOID, cmp.RoutineName = "<>", "pg_catalog", 157, "textne"
	where := expr("and", sqltype.Bool, key, expr("or", sqltype.Bool, expr("isnull", sqltype.Bool, column), cmp))
	spec := catalog.PostgresFDWModifySpec{
		Operation:    catalog.ForeignUpdate,
		WriteColumns: []catalog.PostgresFDWModifyColumn{{Attribute: 1, Slot: 0}, {Attribute: 3, Slot: 1}},
		Direct: &catalog.PostgresFDWDirectModify{
			Assignments: []catalog.ForeignQueryExpression{target, expr("literal", sqltype.Bool)},
			Predicate:   &where,
		},
	}
	const query = `UPDATE "remote ""schema"."select" SET "v ""quoted" = $1::pg_catalog.text, flag = $2::pg_catalog.bool` +
		` WHERE ((id OPERATOR(pg_catalog.=) ($3::pg_catalog.int2::pg_catalog.int4)) AND` +
		` (("v ""quoted" IS NULL) OR (("v ""quoted" COLLATE pg_catalog."C") OPERATOR(pg_catalog.<>) $4::pg_catalog.text)))`
	var text, int2 *sqltype.Descriptor
	for _, typ := range sqltype.Builtins() {
		switch typ.ID() {
		case sqltype.Text:
			text = typ
		case sqltype.Int2:
			int2 = typ
		}
	}
	input := catalog.PostgresFDWModifyInput{DirectParameters: []sqltype.Value{sqltype.Null(int2), sqltype.String(text, "")}}
	params := []catalog.ExternalSQLCell{{Text: ""}, {Null: true}, {Null: true}, {Text: private}}
	command := catalog.ExternalSQLResult{CommandTag: "UPDATE 4294967296", RowsAffected: 1 << 32}
	for _, test := range []struct {
		name    string
		results []catalog.ExternalSQLResult
		remote  error
		want    int64
		invalid bool
	}{
		{name: "zero", results: []catalog.ExternalSQLResult{{CommandTag: "UPDATE 0"}}},
		{name: "many", results: []catalog.ExternalSQLResult{command}, want: 1 << 32},
		{name: "negative", results: []catalog.ExternalSQLResult{{CommandTag: "UPDATE -1", RowsAffected: -1}}, invalid: true},
		{name: "mismatched tag count", results: []catalog.ExternalSQLResult{{CommandTag: "UPDATE 0", RowsAffected: 1}}, invalid: true},
		{name: "mismatched verb", results: []catalog.ExternalSQLResult{{CommandTag: "DELETE 0"}}, invalid: true},
		{name: "tuple", results: []catalog.ExternalSQLResult{{CommandTag: "UPDATE 0", Tuple: true}}, invalid: true},
		{name: "no result", invalid: true},
		{name: "extra result", results: []catalog.ExternalSQLResult{command, command}, invalid: true},
		{name: "endpoint error", remote: sqlstate.New("23514", "check rejected update")},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint := &postgresFDWDirectTestEndpoint{results: test.results, err: test.remote}
			r := request
			r.Transaction = &postgresFDWTransaction{lease: endpoint}
			m, err := StockPostgresFDW.BeginPostgresFDWModify(t.Context(), r, spec)
			if err != nil {
				t.Fatal(err)
			}
			got, err := m.ExecPostgresFDWModify(t.Context(), input, sqltype.OutputEnvironment{})
			if endpoint.calls != 1 || endpoint.query != query || !slices.Equal(endpoint.params, params) {
				t.Fatalf("endpoint got %d calls, SQL %q, parameters %#v; want one %q with %#v", endpoint.calls, endpoint.query, endpoint.params, query, params)
			}
			switch {
			case test.remote != nil:
				var diag *sqlstate.Error
				if !errors.As(err, &diag) || diag.Code != "23514" || diag.Message != "check rejected update" || diag.Context != "remote SQL command: "+query {
					t.Fatalf("remote error = %#v, %v", diag, err)
				}
			case test.invalid:
				if !errors.Is(err, errPostgresFDWModifyResult) {
					t.Fatalf("incoherent endpoint result: %v", err)
				}
			case err != nil:
				t.Fatal(err)
			}
			if got.Affected != test.want || got.Values != nil {
				t.Fatalf("direct result = %#v, want count %d only", got, test.want)
			}
		})
	}

	endpoint := &postgresFDWDirectTestEndpoint{}
	request.Transaction = &postgresFDWTransaction{lease: endpoint}
	m, err := StockPostgresFDW.BeginPostgresFDWModify(t.Context(), request, spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []catalog.PostgresFDWModifyInput{
		{},
		{DirectParameters: []sqltype.Value{sqltype.Null(text), sqltype.Null(text)}},
		{DirectParameters: input.DirectParameters, Identity: catalog.ForeignRowIdentity{"(1,1)"}},
	} {
		if _, err := m.ExecPostgresFDWModify(t.Context(), input, sqltype.OutputEnvironment{}); !errors.Is(err, errPostgresFDWDirectModify) || endpoint.calls != 0 {
			t.Fatalf("invalid input reached endpoint: %v, %d calls", err, endpoint.calls)
		}
	}
	for _, bad := range []catalog.ForeignQueryExpression{
		{Kind: "function", Type: key.Type},
		{Kind: "comparison", Type: key.Type, Operator: "=", Namespace: "pg_catalog", RoutineOID: 157, RoutineName: "textne", Arguments: key.Arguments},
		{Kind: "comparison", Type: key.Type, Operator: "=) OR true --", Namespace: "pg_catalog", RoutineOID: 65, RoutineName: "int4eq", Arguments: key.Arguments},
		expr("literal", sqltype.Int4),
	} {
		spec.Direct.Predicate = &bad
		if _, err := StockPostgresFDW.BeginPostgresFDWModify(t.Context(), request, spec); !errors.Is(err, errPostgresFDWDirectModify) || endpoint.calls != 0 {
			t.Fatalf("invalid predicate was admitted: %v, %d calls", err, endpoint.calls)
		}
	}

	// Direct DELETE SQL generation and result handling.
	delSpec := catalog.PostgresFDWModifySpec{
		Operation: catalog.ForeignDelete,
		Direct:    &catalog.PostgresFDWDirectModify{Predicate: &key},
	}
	delEndpoint := &postgresFDWDirectTestEndpoint{results: []catalog.ExternalSQLResult{{CommandTag: "DELETE 3", RowsAffected: 3}}}
	delReq := request
	delReq.Transaction = &postgresFDWTransaction{lease: delEndpoint}
	delMod, err := StockPostgresFDW.BeginPostgresFDWModify(t.Context(), delReq, delSpec)
	if err != nil {
		t.Fatal(err)
	}
	delGot, err := delMod.ExecPostgresFDWModify(t.Context(), input, sqltype.OutputEnvironment{})
	const wantDelSQL = `DELETE FROM "remote ""schema"."select" WHERE (id OPERATOR(pg_catalog.=) ($1::pg_catalog.int2::pg_catalog.int4))`
	if err != nil || delGot.Affected != 3 || delEndpoint.calls != 1 || delEndpoint.query != wantDelSQL {
		t.Fatalf("direct delete got affected=%d err=%v sql=%q", delGot.Affected, err, delEndpoint.query)
	}

	// ReturnCTID SQL generation and decoding.
	ctidSpec := catalog.PostgresFDWModifySpec{
		Operation:    catalog.ForeignInsert,
		WriteColumns: []catalog.PostgresFDWModifyColumn{{Attribute: 4, Slot: 2}},
		HasReturning: true,
		ReturnCTID:   true,
		RowByRow:     true,
	}
	ctidEndpoint := &postgresFDWDirectTestEndpoint{results: []catalog.ExternalSQLResult{{
		CommandTag: "INSERT 0 1", RowsAffected: 1, Tuple: true,
		Columns: []catalog.ExternalSQLColumn{{Name: "ctid"}},
		RowCount: 1, Cells: []catalog.ExternalSQLCell{{Text: "(0,5)"}},
	}}}
	ctidReq := request
	ctidReq.Transaction = &postgresFDWTransaction{lease: ctidEndpoint}
	ctidMod, err := StockPostgresFDW.BeginPostgresFDWModify(t.Context(), ctidReq, ctidSpec)
	if err != nil {
		t.Fatal(err)
	}
	var int4Type *sqltype.Descriptor
	for _, typ := range sqltype.Builtins() {
		if typ.ID() == sqltype.Int4 {
			int4Type = typ
		}
	}
	v1, _ := sqltype.Integer(int4Type, 1)
	ctidGot, err := ctidMod.ExecPostgresFDWModify(t.Context(), catalog.PostgresFDWModifyInput{
		InsertRows: [][]sqltype.Value{{sqltype.Null(text), sqltype.Null(text), v1}},
	}, sqltype.OutputEnvironment{})
	const wantCTIDSQL = `INSERT INTO "remote ""schema"."select"(id) VALUES ($1) RETURNING ctid`
	if err != nil || ctidGot.Affected != 1 || ctidGot.CTID != "(0,5)" || ctidEndpoint.query != wantCTIDSQL {
		t.Fatalf("return ctid got %+v err=%v sql=%q", ctidGot, err, ctidEndpoint.query)
	}
	ctidEndpoint.results[0].Cells[0] = catalog.ExternalSQLCell{Null: true}
	if _, err := ctidMod.ExecPostgresFDWModify(t.Context(), catalog.PostgresFDWModifyInput{
		InsertRows: [][]sqltype.Value{{sqltype.Null(text), sqltype.Null(text), v1}},
	}, sqltype.OutputEnvironment{}); !errors.Is(err, errPostgresFDWModifyResult) {
		t.Fatalf("null ctid was accepted: %v", err)
	}
}
