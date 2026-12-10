package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/lib/pq"

	"stuntgres/reference/fixture"
)

func TestReferenceByteaEmptyParameters(t *testing.T) {
	type InsertOAuth2ProviderAppCodeParams struct{ SecretPrefix, HashedSecret []byte }
	type InsertOAuth2ProviderAppSecretParams struct{ SecretPrefix, HashedSecret []byte }
	type InsertOAuth2ProviderAppTokenParams struct{ HashPrefix, RefreshHash []byte }
	type UpsertTailnetPeerParams struct{ Node []byte }

	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
			const codeInsert = "INSERT INTO oauth2_provider_app_codes VALUES ($1,$2)"
			codeReject := fixture.ImplicitError(codeInsert, fixture.Diagnostic{
				Code:    "23502",
				Message: `null value in column "secret_prefix" of relation "oauth2_provider_app_codes" violates not-null constraint`,
				Detail:  `Failing row contains (null, \x).`,
				Schema:  "public", Table: "oauth2_provider_app_codes", Column: "secret_prefix",
			}, nil, []byte{})
			codeReject.ErrorStage = "execute"
			tables := []referenceByteaEmptyTable{
				{
					name:   "oauth2",
					create: "CREATE TABLE oauth2_provider_app_codes (secret_prefix bytea NOT NULL, hashed_secret bytea NOT NULL)",
					insert: codeInsert,
					stored: `SELECT secret_prefix, hashed_secret, length(secret_prefix), length(hashed_secret),
					         secret_prefix IS NULL, hashed_secret IS NULL FROM oauth2_provider_app_codes`,
					cols:   []string{"secret_prefix", "hashed_secret"},
					reject: &codeReject,
					shapes: []referenceByteaEmptyShape{
						{"code", func(v []byte) []any {
							arg := InsertOAuth2ProviderAppCodeParams{SecretPrefix: v, HashedSecret: v}
							return []any{arg.SecretPrefix, arg.HashedSecret}
						}},
						{"secret", func(v []byte) []any {
							arg := InsertOAuth2ProviderAppSecretParams{SecretPrefix: v, HashedSecret: v}
							return []any{arg.SecretPrefix, arg.HashedSecret}
						}},
						{"token", func(v []byte) []any {
							arg := InsertOAuth2ProviderAppTokenParams{HashPrefix: v, RefreshHash: v}
							return []any{arg.HashPrefix, arg.RefreshHash}
						}},
					},
				},
				{
					name:   "tailnet",
					create: "CREATE TABLE tailnet_peers (node bytea NOT NULL)",
					insert: "INSERT INTO tailnet_peers VALUES ($1)",
					stored: "SELECT node, length(node), node IS NULL FROM tailnet_peers",
					cols:   []string{"node"},
					shapes: []referenceByteaEmptyShape{{"peer", func(v []byte) []any {
						arg := UpsertTailnetPeerParams{Node: v}
						return []any{arg.Node}
					}}},
				},
			}
			for _, q := range []string{
				tables[0].create, tables[1].create,
				"CREATE DOMAIN bytea_required AS bytea NOT NULL",
				"CREATE DOMAIN bytea_nonempty AS bytea CONSTRAINT bytea_nonempty_check CHECK (length(VALUE)>0)",
			} {
				fixture.RunStep(t, ctx, b.DB, b.Recorder, fixture.Exec(q, 0))
			}
			for _, route := range []struct {
				name string
				held  bool
			}{{"direct", false}, {"held", true}} {
				t.Run(route.name, func(t *testing.T) {
					for i := range tables {
						table := &tables[i]
						t.Run(table.name, func(t *testing.T) { table.exercise(t, ctx, b, route.held) })
					}
					t.Run("domains", func(t *testing.T) { referenceByteaEmptyDomains(t, ctx, b, route.held) })
					t.Run("array", func(t *testing.T) { referenceByteaEmptyArray(t, ctx, b, route.held) })
				})
			}
		})
	}
}

type referenceByteaEmptyShape struct {
	name string
	args func([]byte) []any
}

type referenceByteaEmptyTable struct {
	name, create, insert, stored string
	cols                         []string
	shapes                       []referenceByteaEmptyShape
	reject                       *fixture.Step
	count                        int
}

func referenceByteaEmptyExecutor(t *testing.T, ctx context.Context, b fixture.Backend, held bool, q string) fixture.Executor {
	t.Helper()
	if !held {
		return b.DB
	}
	stmt, err := b.DB.PrepareContext(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stmt.Close(); err != nil {
			t.Error(err)
		}
	})
	return fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
}

func (table *referenceByteaEmptyTable) exercise(t *testing.T, ctx context.Context, b fixture.Backend, held bool) {
	x := referenceByteaEmptyExecutor(t, ctx, b, held, table.insert)
	insert := func(t *testing.T, args ...any) {
		t.Helper()
		fixture.RunStep(t, ctx, x, b.Recorder, fixture.Exec(table.insert, 1, args...))
		table.count++
	}
	for _, shape := range table.shapes {
		t.Run(shape.name, func(t *testing.T) {
			if !b.PG { // The fixture's lib/pq sends typed-nil bytes as SQL NULL.
				insert(t, shape.args([]byte(nil))...)
			}
			insert(t, shape.args([]byte{})...)
		})
	}
	if table.reject != nil {
		fixture.RunStep(t, ctx, x, b.Recorder, *table.reject)
		table.checkStored(t, ctx, b)

		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if result, err := x.ExecContext(canceled, table.insert, []byte{}, []byte{}); result != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-canceled insert: result %v, error %v", result, err)
		}
		table.checkStored(t, ctx, b)
	}

	emptyStrings := make([]any, len(table.cols))
	emptyRow := make([]any, len(table.cols))
	for i := range table.cols {
		emptyStrings[i], emptyRow[i] = "", []byte{}
	}
	insert(t, emptyStrings...) // Also reuse the INSERT after its failed and canceled uses.

	q := table.insert + " RETURNING " + strings.Join(table.cols, ", ")
	returning := referenceByteaEmptyExecutor(t, ctx, b, held, q)
	checkReturning := func(v []byte) {
		// The executor already routes through the held statement when requested.
		referenceByteaRaw(t, ctx, returning, b, q, false, table.cols, make([]int, len(table.cols)), [][]any{emptyRow}, false, table.shapes[0].args(v)...)
		table.count++
	}
	if !b.PG {
		checkReturning([]byte(nil))
	}
	checkReturning([]byte{})
	table.checkStored(t, ctx, b)
}

func (table *referenceByteaEmptyTable) checkStored(t *testing.T, ctx context.Context, b fixture.Backend) {
	t.Helper()
	rows, err := b.DB.QueryContext(ctx, table.stored)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.ColumnTypes()
	n := len(table.cols)
	if err != nil || len(columns) != 3*n {
		t.Fatalf("stored column types: %v, %v", columns, err)
	}
	referenceByteaMetadata(t, b.PG, columns[:n], table.cols, make([]int, n))
	values := make([]struct {
		bytes  []byte
		length sql.NullInt64
		isNull bool
	}, n)
	dest := make([]any, 3*n)
	for i := range values {
		dest[i], dest[i+n], dest[i+2*n] = &values[i].bytes, &values[i].length, &values[i].isNull
	}
	count := 0
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		for i, v := range values {
			if v.bytes == nil || len(v.bytes) != 0 || !v.length.Valid || v.length.Int64 != 0 || v.isNull {
				t.Fatalf("stored row %d column %s: bytes %#v, length %v, IS NULL %v", count, table.cols[i], v.bytes, v.length, v.isNull)
			}
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count != table.count {
		t.Fatalf("stored rows = %d, want %d", count, table.count)
	}
}

func referenceByteaEmptyDomains(t *testing.T, ctx context.Context, b fixture.Backend, held bool) {
	const portal = "unnamed portal parameter $1"
	reject := func(t *testing.T, x fixture.Executor, q string, diag fixture.Diagnostic, arg any) {
		t.Helper()
		s := fixture.ImplicitError(q, diag, arg)
		s.SelectRows, s.ErrorStage = true, "execute"
		fixture.RunStep(t, ctx, x, b.Recorder, s)
	}
	t.Run("not_null", func(t *testing.T) {
		const q = "SELECT $1::bytea_required AS v"
		x := referenceByteaEmptyExecutor(t, ctx, b, held, q)
		reject(t, x, q, fixture.Diagnostic{
			Code: "23502", Message: "domain bytea_required does not allow null values",
			Schema: "public", DataType: "bytea_required", Context: portal,
		}, nil)
		want := [][]any{{[]byte{}}}
		referenceByteaRaw(t, ctx, x, b, q, false, []string{"v"}, []int{-1}, want, false, []byte{})
		if !b.PG {
			referenceByteaRaw(t, ctx, x, b, q, false, []string{"v"}, []int{-1}, want, false, []byte(nil))
		}
	})
	t.Run("check", func(t *testing.T) {
		const q = "SELECT $1::bytea_nonempty AS v"
		x := referenceByteaEmptyExecutor(t, ctx, b, held, q)
		diag := fixture.Diagnostic{
			Code: "23514", Message: `value for domain bytea_nonempty violates check constraint "bytea_nonempty_check"`,
			Schema: "public", DataType: "bytea_nonempty", Constraint: "bytea_nonempty_check", Context: portal + " = ''",
		}
		reject(t, x, q, diag, []byte{})
		if !b.PG {
			diag.Context = portal + " = '...'"
			reject(t, x, q, diag, []byte(nil))
		}
	})
}

func referenceByteaEmptyArray(t *testing.T, ctx context.Context, b fixture.Backend, held bool) {
	const q = "SELECT $1::bytea[] AS v"
	x := referenceByteaEmptyExecutor(t, ctx, b, held, q)
	calls := 0
	for _, tc := range []struct {
		name string
		arg  any
		want pq.ByteaArray
	}{
		{"nil_array", pq.Array([][]byte(nil)), nil},
		{"nil_bytea_array", pq.ByteaArray(nil), nil},
		{"empty_array", pq.ByteaArray{}, pq.ByteaArray{}},
		{"empty_element", pq.Array([][]byte{{}}), pq.ByteaArray{{}}},
		{"byte_backed_literal", referenceByteaValuer{raw: []byte(`{"\\x"}`), calls: &calls}, pq.ByteaArray{{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := x.QueryContext(ctx, q, tc.arg)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			if !rows.Next() {
				t.Fatalf("missing bytea[] row: %v", rows.Err())
			}
			var got pq.ByteaArray
			if err := rows.Scan(&got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("bytea[] = %#v, want %#v", got, tc.want)
			}
			if rows.Next() || rows.Err() != nil {
				t.Fatalf("expected one bytea[] row: %v", rows.Err())
			}
		})
	}
}
