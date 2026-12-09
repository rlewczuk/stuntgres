package core_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestIdentifierArrayAnnotationAdmission(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	inputs := []string{"NULL", "'{}'", "$1"}
	for _, typ := range []string{"xid", "cid"} {
		for _, input := range inputs {
			parsed, err := parser.Parse("SELECT " + input + "::pg_catalog." + typ + "[]")
			if err != nil {
				t.Fatal(err)
			}
			b := enginetest.ExpressionBinder(t, ctx, e, sqltype.InputEnvironment{}, nil)
			_, err = b.Bind(parsed[0].(*parser.Select).Targets[0], analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || diagnostic.Code != "0A000" || diagnostic.Message != "unsupported column type" {
				t.Fatal("identifier array annotation must reject before datum/NULL construction", typ, input, err)
			}
		}
	}
	for _, tc := range []struct {
		name    string
		arrayID sqltype.ID
		elemID  sqltype.ID
	}{
		{name: "xid8", arrayID: sqltype.ID(271), elemID: sqltype.Xid8},
		{name: "tid", arrayID: sqltype.ID(1010), elemID: sqltype.Tid},
	} {
		for _, input := range inputs {
			parsed, err := parser.Parse("SELECT " + input + "::pg_catalog." + tc.name + "[]")
			if err != nil {
				t.Fatal(err)
			}
			b := enginetest.ExpressionBinder(t, ctx, e, sqltype.InputEnvironment{}, nil)
			bound, err := b.Bind(parsed[0].(*parser.Select).Targets[0], analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
			if err != nil {
				t.Fatal("admitted identifier array annotation failed", tc.name, input, err)
			}
			got := bound.ResultUsage().Type
			if got == nil || got.ID() != tc.arrayID || !got.IsArray() || got.Element() == nil || got.Element().ID() != tc.elemID {
				t.Fatal("unexpected identifier array annotation type", tc.name, input, got)
			}
		}
	}
}
