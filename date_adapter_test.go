package stuntgres

import (
	"context"
	"reflect"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/sqltype"
)

func TestDateAdapterResultCarriers(t *testing.T) {
	ctx := context.Background()
	d, _ := engine.New().CatalogRead().LookupType(sqltype.Date)
	if got := scanType(d); got != reflect.TypeFor[time.Time]() {
		t.Fatalf("DATE ScanType = %v; want time.Time", got)
	}
	output := sqltype.OutputEnvironment{DateStyle: sqltype.DateStyle{Style: sqltype.DateGerman, Order: sqltype.DateDMY}}
	for _, tc := range []struct {
		input string
		want  time.Time
	}{
		{"2024-02-29", time.Date(2024, time.February, 29, 0, 0, 0, 0, time.UTC)},
		{"0001-02-29 BC", time.Date(0, time.February, 29, 0, 0, 0, 0, time.UTC)},
		{"4714-11-24 BC", time.Date(-4713, time.November, 24, 0, 0, 0, 0, time.UTC)},
		{"5874897-12-31", time.Date(5874897, time.December, 31, 0, 0, 0, 0, time.UTC)},
	} {
		v, err := d.Input(ctx, tc.input, -1)
		if err != nil {
			t.Fatal(err)
		}
		out, err := exportValue(ctx, v, output)
		if got, ok := out.(time.Time); err != nil || !ok || got != tc.want {
			t.Fatalf("%s export = %T %v, %v; want %v", tc.input, out, out, err, tc.want)
		}
	}
	for _, spelling := range []string{"-infinity", "infinity"} {
		v, err := d.Input(ctx, spelling, -1)
		if err != nil {
			t.Fatal(err)
		}
		export := func() []byte {
			t.Helper()
			out, err := exportValue(ctx, v, output)
			buf, ok := out.([]byte)
			if err != nil || !ok || string(buf) != spelling {
				t.Fatalf("%s export = %T %v, %v; want the spelling in bytes", spelling, out, out, err)
			}
			return buf
		}
		export()[0] = 'x'
		export()
	}
	v, err := importParameter(ctx, nil, d.Usage(), sqltype.InputEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := exportValue(ctx, v, output); err != nil || got != nil {
		t.Fatalf("DATE NULL = %T %v, %v; want nil", got, got, err)
	}
	if got, err := exportForeignValue(ctx, v, output); err != nil || got != nil {
		t.Fatalf("foreign DATE NULL = %T %v, %v; want nil", got, got, err)
	}
	leap, err := d.Input(ctx, "2024-02-29", -1)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := exportForeignValue(ctx, leap, output); err != nil || got != "29.02.2024" {
		t.Fatalf("foreign DATE = %T %v, %v; want German DATE text", got, got, err)
	}
}
