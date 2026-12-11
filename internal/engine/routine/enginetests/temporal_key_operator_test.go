package enginetests_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestBindTemporalKeyOperator(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	stmts, err := parser.Parse("CREATE EXTENSION btree_gist")
	if err != nil || len(stmts) != 1 {
		t.Fatalf("parse: %v", err)
	}
	if _, err := enginetest.Execute(e, ctx, stmts[0], nil); err != nil {
		t.Fatalf("exec CREATE EXTENSION btree_gist: %v", err)
	}
	view := e.CatalogRead()

	mustType := func(id sqltype.ID) *sqltype.Descriptor {
		t.Helper()
		d, ok := view.LookupType(id)
		if !ok {
			t.Fatalf("missing type %d", id)
		}
		return d
	}
	mustClass := func(d *sqltype.Descriptor) sqltype.IndexClass {
		t.Helper()
		class, ok := view.UniqueDefaultIndexClass(783, d)
		if !ok {
			t.Fatalf("missing default gist class for %s", d.Name())
		}
		return class
	}

	// Positive cases: btree_gist scalars (eq), range_ops (eq & overlap), multirange_ops (eq & overlap).
	for _, tc := range []struct {
		name     string
		typeID   sqltype.ID
		overlap  bool
		wantName string
	}{
		{"int4_eq", sqltype.Int4, false, "="},
		{"numeric_eq", sqltype.Numeric, false, "="},
		{"bool_eq", sqltype.Bool, false, "="},
		{"int4range_eq", sqltype.Int4Range, false, "="},
		{"int4range_overlap", sqltype.Int4Range, true, "&&"},
		{"int4multirange_eq", sqltype.Int4Multirange, false, "="},
		{"int4multirange_overlap", sqltype.Int4Multirange, true, "&&"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := mustType(tc.typeID)
			op, err := routine.BindTemporalKeyOperator(view, d.Usage(), mustClass(d), tc.overlap)
			if err != nil {
				t.Fatalf("BindTemporalKeyOperator(%s): %v", tc.name, err)
			}
			if op.Name != tc.wantName {
				t.Fatalf("BindTemporalKeyOperator(%s) op=%q want %q", tc.name, op.Name, tc.wantName)
			}
		})
	}

	// Negative cases: missing support 12 (point_ops, tsvector_ops), missing strategy 18 (box_ops), and btree_gist overlap (InvalidStrategy).
	for _, tc := range []struct {
		name        string
		typeID      sqltype.ID
		overlap     bool
		wantMessage string
		wantDetail  string
	}{
		{
			name:        "point_no_support12",
			typeID:      sqltype.Point,
			overlap:     false,
			wantMessage: "could not identify an equality operator for type point",
			wantDetail:  `Could not translate compare type 3 for operator family "point_ops" of access method "gist".`,
		},
		{
			name:        "tsvector_no_support12",
			typeID:      sqltype.TSVector,
			overlap:     false,
			wantMessage: "could not identify an equality operator for type tsvector",
			wantDetail:  `Could not translate compare type 3 for operator family "tsvector_ops" of access method "gist".`,
		},
		{
			name:        "box_no_strategy18",
			typeID:      sqltype.Box,
			overlap:     false,
			wantMessage: "could not identify an equality operator for type box",
			wantDetail:  `There is no suitable operator in operator family "box_ops" for access method "gist".`,
		},
		{
			name:        "int4_no_overlap",
			typeID:      sqltype.Int4,
			overlap:     true,
			wantMessage: "could not identify an overlaps operator for type integer",
			wantDetail:  `Could not translate compare type 7 for operator family "gist_int4_ops" of access method "gist".`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := mustType(tc.typeID)
			_, err := routine.BindTemporalKeyOperator(view, d.Usage(), mustClass(d), tc.overlap)
			var diag *sqlstate.Error
			if !errors.As(err, &diag) || diag.Code != "42704" || diag.Message != tc.wantMessage || diag.Detail != tc.wantDetail {
				t.Fatalf("BindTemporalKeyOperator(%s) got err=%#v, want 42704 message=%q detail=%q", tc.name, err, tc.wantMessage, tc.wantDetail)
			}
		})
	}
}
