package stuntgres

import (
	"context"
	"database/sql/driver"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/sqltype"
)

func TestJSONAdapterOwnedInputAndNulls(t *testing.T) {
	for _, id := range []sqltype.ID{sqltype.JSON, sqltype.JSONB} {
		t.Run(map[sqltype.ID]string{sqltype.JSON: "json", sqltype.JSONB: "jsonb"}[id], func(t *testing.T) {
			e := engine.New()
			d, ok := e.CatalogRead().LookupType(id)
			if !ok {
				t.Fatal("missing JSON descriptor")
			}
			ctx := context.Background()
			bytes := []byte(` {"k":1,"k":2} `)
			normalized, err := normalizeArguments([]driver.NamedValue{{Ordinal: 1, Value: bytes}})
			if err != nil {
				t.Fatal(err)
			}
			bytes[0] = 'x'
			v, err := importParameter(ctx, normalized[0], d.Usage(), sqltype.InputEnvironment{})
			if err != nil {
				t.Fatal(err)
			}
			got, err := exportValue(ctx, v, sqltype.OutputEnvironment{})
			want := ` {"k":1,"k":2} `
			if id == sqltype.JSONB {
				want = `{"k": 2}`
			}
			if encoded, ok := got.([]byte); err != nil || !ok || string(encoded) != want || scanType(d) != reflect.TypeFor[[]byte]() {
				t.Fatal(got, err, scanType(d))
			}
			for _, raw := range []driver.Value{nil, []byte(nil)} {
				v, err := importParameter(ctx, raw, d.Usage(), sqltype.InputEnvironment{})
				if err != nil || !v.IsNull() {
					t.Fatal(v, err)
				}
				got, err := exportValue(ctx, v, sqltype.OutputEnvironment{})
				if err != nil || got != nil {
					t.Fatal(got, err)
				}
			}
			for _, tc := range []struct {
				raw  driver.Value
				want string
			}{{"null", "null"}, {true, "true"}, {int64(42), "42"}, {1.25, "1.25"}} {
				v, err := importParameter(ctx, tc.raw, d.Usage(), sqltype.InputEnvironment{})
				if err != nil || v.IsNull() {
					t.Fatal(v, err)
				}
				got, err := exportValue(ctx, v, sqltype.OutputEnvironment{})
				if encoded, ok := got.([]byte); err != nil || !ok || string(encoded) != tc.want {
					t.Fatal(got, err)
				}
			}
			empty, err := normalizeArguments([]driver.NamedValue{{Ordinal: 1, Value: []byte{}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := importParameter(ctx, empty[0], d.Usage(), sqltype.InputEnvironment{}); err == nil {
				t.Fatal("empty nonnil JSON bytes became SQL NULL")
			}
		})
	}
}

func TestJSONAdapterOwnedExports(t *testing.T) {
	const input = ` {"z":0,"a":1,"a":2} `
	ctx := context.Background()
	e := engine.New()
	for _, tc := range []struct {
		id   sqltype.ID
		name string
		want string
	}{
		{sqltype.JSON, "json", input},
		{sqltype.JSONB, "jsonb", `{"a": 2, "z": 0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := e.CatalogRead().LookupType(tc.id)
			v, err := d.Input(ctx, input, -1)
			if err != nil {
				t.Fatal(err)
			}
			export := func() []byte {
				t.Helper()
				out, err := exportValue(ctx, v, sqltype.OutputEnvironment{})
				buf, ok := out.([]byte)
				if err != nil || !ok || string(buf) != tc.want {
					t.Fatalf("export = %T %q, %v; want bytes %q", out, out, err, tc.want)
				}
				return buf
			}
			a, b := export(), export()
			a[0] = 'x'
			if string(b) != tc.want {
				t.Fatalf("other export changed to %q after mutation", b)
			}
			export()
			if out, err := exportForeignValue(ctx, v, sqltype.OutputEnvironment{}); err != nil || out != tc.want {
				t.Fatalf("foreign export = %T %q, %v; want string %q", out, out, err, tc.want)
			}
		})
	}
}
