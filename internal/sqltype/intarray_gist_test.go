package sqltype

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestIntarrayGiSTKeyValidation(t *testing.T) {
	types := testTypes()
	array := types[1007]
	input := func(text string) Value {
		t.Helper()
		v, err := array.Input(t.Context(), text, -1)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	varied := input("[0:1][-2:0]={{2147483647,-2147483648,2147483647},{0,-2147483648,0}}")
	withNull := input("{2,3,4,2,NULL}")
	domain, err := Domain(90001, "key_domain", "key_domain", array.Usage())
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := domain.Wrap(varied)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		key           Value
		limit         int
		code, message string
	}{
		{name: "typed NULL", key: Null(array), limit: 1},
		{name: "domain NULL", key: Null(domain), limit: 1},
		{name: "empty", key: input("{}"), limit: 1},
		{name: "one", key: input("{2147483647}"), limit: 1},
		{name: "repeated", key: input("{9,9,9,9}"), limit: 1},
		{name: "extremes and rank", key: varied, limit: 3},
		{name: "domain borrow", key: wrapped, limit: 3},
		{name: "unbounded", key: varied},
		{"too many distinct", wrapped, 1, "54000", "input array is too big (1 maximum allowed, 3 current), use gist__intbig_ops opclass instead"},
		{"NULL beats limit", withNull, 1, "22004", "array must not contain nulls"},
		{"NULL with no limit", withNull, 0, "22004", "array must not contain nulls"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := tc.key
			var elements []Value
			var dimensions []ArrayDimension
			if original.arrayPayload() != nil {
				elements = slices.Clone(original.arrayPayload().elements)
				dimensions = slices.Clone(original.arrayPayload().dimensions)
			}
			err := ValidateIntarrayGiSTKey(t.Context(), tc.key, tc.limit)
			var diagnostic *sqlstate.Error
			if tc.code == "" && err != nil || tc.code != "" &&
				(!errors.As(err, &diagnostic) || diagnostic.Code != tc.code || diagnostic.Message != tc.message) {
				t.Fatalf("got %v, want %s %q", err, tc.code, tc.message)
			}
			if tc.key != original || original.arrayPayload() != nil &&
				(!slices.Equal(elements, original.arrayPayload().elements) || !slices.Equal(dimensions, original.arrayPayload().dimensions)) {
				t.Fatal("validation changed the original typed key or its backing")
			}
		})
	}

	foreign := *types[Int4]
	bad := input("{1}")
	bad.arrayPayload().elements[0], err = Integer(&foreign, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateIntarrayGiSTKey(t.Context(), bad, 0); err == nil || err.Error() != "foreign intarray element generation" {
		t.Fatalf("foreign-generation element: %v", err)
	}
	if err := ValidateIntarrayGiSTKey(t.Context(), Null(types[Int4]), 1); err == nil {
		t.Fatal("admitted a non-array NULL")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := ValidateIntarrayGiSTKey(ctx, varied, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
