package stuntgres

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Adapter-only descriptor/normalization coverage; public SQL witnesses remain in
// reference/extension_vector.
func TestVectorAdapter(t *testing.T) {
	vector, err := sqltype.Vector(65010, "vector", "public.vector")
	if err != nil {
		t.Fatal(err)
	}
	halfvec, err := sqltype.Halfvec(65011, "halfvec", "public.halfvec")
	if err != nil {
		t.Fatal(err)
	}
	sparsevec, err := sqltype.Sparsevec(65012, "sparsevec", "public.sparsevec")
	if err != nil {
		t.Fatal(err)
	}
	array, err := sqltype.Array(65013, "_vector", vector)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		d    *sqltype.Descriptor
		in   string
		want string
	}{
		{vector, "[1,2,3]", "[1,2,3]"},
		{halfvec, "[1,2,3]", "[1,2,3]"},
		{sparsevec, "{1:1,3:2}/3", "{1:1,3:2}/3"},
		{array, `{"[1,2]"}`, `{"[1,2]"}`},
	} {
		if got := scanType(tc.d); got != reflect.TypeFor[string]() {
			t.Fatalf("%s scan type %v", tc.d.Name(), got)
		}
		for _, raw := range []driver.Value{nil, []byte(nil)} {
			value, err := importParameter(t.Context(), raw, tc.d.Usage(), sqltype.InputEnvironment{})
			if err != nil || value.Type() != tc.d || !value.IsNull() {
				t.Fatal("shared NULL import", tc.d.Name(), value, err)
			}
			if result, err := exportValue(t.Context(), value, sqltype.OutputEnvironment{}); err != nil || result != nil {
				t.Fatal("shared NULL export", tc.d.Name(), result, err)
			}
		}
		value, err := importParameter(t.Context(), tc.in, tc.d.Usage(), sqltype.InputEnvironment{})
		if err != nil {
			t.Fatal(tc.d.Name(), err)
		}
		if result, err := exportValue(t.Context(), value, sqltype.OutputEnvironment{}); err != nil || result != tc.want {
			t.Fatal("text transport", tc.d.Name(), result, err)
		}
	}
	value, err := importParameter(t.Context(), "[1,2]", vector.Usage(), sqltype.InputEnvironment{})
	if err != nil || value.Type() != vector {
		t.Fatal("untyped vector import", value, err)
	}
	_, err = importParameter(t.Context(), "[.]", vector.Usage(), sqltype.InputEnvironment{})
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "22P02" {
		t.Fatal("adapter bypassed genuine input", diagnostic, err)
	}
}
