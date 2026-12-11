package enginetests_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestIsEmptyRangeOrMultirange(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	for _, sql := range []string{
		"CREATE DOMAIN dom_int4range AS int4range",
		"CREATE DOMAIN dom_int4multirange AS int4multirange",
	} {
		stmts, err := parser.Parse(sql)
		if err != nil || len(stmts) != 1 {
			t.Fatalf("parse %q: %v", sql, err)
		}
		if _, err := enginetest.Execute(e, ctx, stmts[0], nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	view := e.CatalogRead()

	int4Range, ok := view.LookupType(sqltype.Int4Range)
	if !ok {
		t.Fatal("missing int4range")
	}
	int4Multi, ok := view.LookupType(sqltype.Int4Multirange)
	if !ok {
		t.Fatal("missing int4multirange")
	}
	int4Type, ok := view.LookupType(sqltype.Int4)
	if !ok {
		t.Fatal("missing int4")
	}
	var domRange, domMulti *sqltype.Descriptor
	for _, typ := range catalog.OfKind[*catalog.Type](view.Descriptors()) {
		switch typ.Name() {
		case "dom_int4range":
			domRange = typ.SQLType
		case "dom_int4multirange":
			domMulti = typ.SQLType
		}
	}
	if domRange == nil || domMulti == nil {
		t.Fatalf("missing domain types: domRange=%v domMulti=%v", domRange, domMulti)
	}

	for _, tc := range []struct {
		name      string
		desc      *sqltype.Descriptor
		literal   string
		null      bool
		wantEmpty bool
	}{
		{"range_empty", int4Range, "empty", false, true},
		{"range_collapsed_empty", int4Range, "[5,5)", false, true},
		{"range_nonempty", int4Range, "[1,3)", false, false},
		{"range_null", int4Range, "", true, false},
		{"multirange_empty", int4Multi, "{}", false, true},
		{"multirange_nonempty", int4Multi, "{[1,3)}", false, false},
		{"multirange_null", int4Multi, "", true, false},
		{"domain_range_empty", domRange, "empty", false, true},
		{"domain_range_nonempty", domRange, "[1,3)", false, false},
		{"domain_multirange_empty", domMulti, "{}", false, true},
		{"domain_multirange_nonempty", domMulti, "{[1,3)}", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v sqltype.Value
			if tc.null {
				v = sqltype.Null(tc.desc)
			} else {
				var err error
				v, err = tc.desc.Input(ctx, tc.literal, -1)
				if err != nil {
					t.Fatal(err)
				}
			}
			got, err := sqltype.IsEmptyRangeOrMultirange(v)
			if err != nil || got != tc.wantEmpty {
				t.Fatalf("IsEmptyRangeOrMultirange(%s) = (%t, %v), want (%t, nil)", tc.name, got, err, tc.wantEmpty)
			}
		})
	}

	nonRange, err := int4Type.Input(ctx, "42", -1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqltype.IsEmptyRangeOrMultirange(nonRange); err == nil {
		t.Fatal("expected error for non-range type")
	}
}
