package enginetests_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/sqltype"
)

func TestHashTextInt4(t *testing.T) {
	var text, integer *sqltype.Descriptor
	for _, d := range sqltype.Builtins() {
		switch d.ID() {
		case sqltype.Text:
			text = d
		case sqltype.Int4:
			integer = d
		}
	}
	ctx := context.Background()
	collation := text.Usage().Collation
	// PostgreSQL 18.6 UTF8/C, including both sides of the 12-byte block.
	for _, tc := range []struct {
		name, text string
		want       int64
	}{
		{"empty", "", -1477818771},
		{"11 bytes", "abcdefghijk", -1483803693},
		{"12 bytes", "abcdefghijkl", -1586087212},
		{"13 bytes", "abcdefghijklm", 405849808},
		{"combining", "ZITADEL/e\u0301/🧪", 1243804939},
		{"composed", "ZITADEL/é/🧪", -1106439370},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sqltype.HashTextInt4(ctx, integer, sqltype.String(text, tc.text), collation, false)
			if err != nil {
				t.Fatal(err)
			}
			n, err := got.Integer()
			if err != nil || n != tc.want || got.Type() != integer {
				t.Fatalf("hashtext(%q) = %d (%v, %v), want %d as INT4", tc.text, n, got.Type(), err, tc.want)
			}
		})
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	got, err := sqltype.HashTextInt4(canceled, integer, sqltype.String(text, ""), collation, false)
	if !errors.Is(err, context.Canceled) || got.Type() != nil {
		t.Fatalf("canceled hashtext returned %v, %v", got, err)
	}
}
