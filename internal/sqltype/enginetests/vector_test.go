package enginetests

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func vectorDescriptors(t *testing.T) (vector, halfvec, sparsevec *sqltype.Descriptor) {
	t.Helper()
	var err error
	if vector, err = sqltype.Vector(70001, "vector", "public.vector"); err != nil {
		t.Fatal(err)
	}
	if halfvec, err = sqltype.Halfvec(70002, "halfvec", "public.halfvec"); err != nil {
		t.Fatal(err)
	}
	if sparsevec, err = sqltype.Sparsevec(70003, "sparsevec", "public.sparsevec"); err != nil {
		t.Fatal(err)
	}
	return vector, halfvec, sparsevec
}

func vectorDiagnostic(t *testing.T, err error) *sqlstate.Error {
	t.Helper()
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) {
		t.Fatalf("missing SQL diagnostic: %v", err)
	}
	return diagnostic
}

func vectorInput(t *testing.T, d *sqltype.Descriptor, text string, typmod int32) (sqltype.Value, error) {
	t.Helper()
	return d.Input(context.Background(), text, typmod)
}

func vectorOutput(t *testing.T, d *sqltype.Descriptor, v sqltype.Value) string {
	t.Helper()
	text, err := d.Output(context.Background(), v)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestVectorDescriptors(t *testing.T) {
	vector, halfvec, sparsevec := vectorDescriptors(t)
	for _, tc := range []struct {
		d      *sqltype.Descriptor
		is     func(*sqltype.Descriptor) bool
		name   string
		dbname string
	}{
		{vector, (*sqltype.Descriptor).IsVector, "VECTOR", "VECTOR"},
		{halfvec, (*sqltype.Descriptor).IsHalfvec, "HALFVEC", "HALFVEC"},
		{sparsevec, (*sqltype.Descriptor).IsSparsevec, "SPARSEVEC", "SPARSEVEC"},
	} {
		if !tc.is(tc.d) || !tc.d.IsInstalledScalar() || !tc.d.IsUserDefined() || tc.d.IsBuiltin() || !tc.d.Concrete() {
			t.Fatal("descriptor identity", tc.name)
		}
		if tc.d.DatabaseName() != tc.dbname || tc.d.PostgreSQLTypeLength() != -1 {
			t.Fatal("descriptor name/length", tc.name, tc.d.DatabaseName())
		}
		facts := tc.d.AttributeFacts()
		if facts.Length != -1 || facts.ByValue || facts.Alignment != "i" || facts.Storage != "e" {
			t.Fatal("attribute facts", tc.name, facts)
		}
		metadata, ok := tc.d.PGTypeMetadata()
		if !ok || metadata.Kind != "b" || metadata.Category != "U" || metadata.Modifier != -1 || metadata.Length != -1 || metadata.Storage != "e" {
			t.Fatal("pg type metadata", tc.name, metadata)
		}
		if !tc.d.Usage().Valid() {
			t.Fatal("unmodified usage", tc.name)
		}
		identity, err := tc.d.WithIdentity(sqltype.ID(71000+len(tc.name)), tc.name, "public."+tc.name)
		if err != nil || !tc.is(identity) {
			t.Fatal("identity replacement", tc.name, err)
		}
	}
	if _, err := sqltype.Vector(0, "vector", "public.vector"); err == nil {
		t.Fatal("missing identity admitted")
	}
	if _, err := sqltype.Halfvec(sqltype.Unknown, "halfvec", "public.halfvec"); err == nil {
		t.Fatal("unknown identity admitted")
	}
	if _, err := sqltype.Sparsevec(70003, "", "public.sparsevec"); err == nil {
		t.Fatal("empty name admitted")
	}
	array, err := sqltype.Array(70010, "_vector", vector)
	if err != nil {
		t.Fatal(err)
	}
	if !array.IsArray() || array.Element() != vector || !array.Concrete() {
		t.Fatal("array companion")
	}
}

func TestVectorText(t *testing.T) {
	vector, halfvec, sparsevec := vectorDescriptors(t)
	for _, tc := range []struct {
		in, out string
	}{
		{"[1,2,3]", "[1,2,3]"},
		{"[ 1 , 2 ]", "[1,2]"},
		{"[+1,-2,3.5]", "[1,-2,3.5]"},
		{"[.5,5.]", "[0.5,5]"},
		{"[0.1]", "[0.1]"},
		{"[1.23456789]", "[1.2345679]"},
		{"[3.4028235e38]", "[3.4028235e+38]"},
		{"[-0]", "[-0]"},
		{"[1e6,1e15,1e14,123456]", "[1e+06,1e+15,1e+14,123456]"},
		{"[0.0001,0.00001,1e-7,1234567]", "[0.0001,1e-05,1e-07,1.234567e+06]"},
		{"[1e-45]", "[1e-45]"},
		{"[1e-46]", "[0]"},
		{"[0x1p1,0x10]", "[2,16]"},
		{"[33554448]", "[3.3554448e+07]"},
	} {
		v, err := vectorInput(t, vector, tc.in, -1)
		if err != nil {
			t.Fatal(tc.in, err)
		}
		if got := vectorOutput(t, vector, v); got != tc.out {
			t.Fatalf("%s -> %s want %s", tc.in, got, tc.out)
		}
	}
	for _, tc := range []struct {
		in, out string
	}{
		{"[1,2,3]", "[1,2,3]"},
		{"[0.099975586,0.33325195,65504]", "[0.099975586,0.33325195,65504]"},
		{"[6.1035156e-05,5.9604645e-08]", "[6.1035156e-05,5.9604645e-08]"},
		{"[1.0001,1.0004,0.00000001]", "[1,1,0]"},
		{"[65519,65505]", "[65504,65504]"},
		{"[-0]", "[-0]"},
	} {
		v, err := vectorInput(t, halfvec, tc.in, -1)
		if err != nil {
			t.Fatal(tc.in, err)
		}
		if got := vectorOutput(t, halfvec, v); got != tc.out {
			t.Fatalf("%s -> %s want %s", tc.in, got, tc.out)
		}
	}
	for _, tc := range []struct {
		in, out string
	}{
		{"{1:1,3:2}/3", "{1:1,3:2}/3"},
		{"{3:2,1:1}/3", "{1:1,3:2}/3"},
		{"{1:0}/3", "{}/3"},
		{"{1:1,2:0}/3", "{1:1}/3"},
		{"{ 1 : 1 , 3 : 2 } / 3", "{1:1,3:2}/3"},
		{"{01:001}/3", "{1:1}/3"},
		{"{}/3", "{}/3"},
		{"{1:-0}/3", "{}/3"},
		{"{1:0.1,3:0.3333333}/7", "{1:0.1,3:0.3333333}/7"},
		{"{1:1e-45}/3", "{1:1e-45}/3"},
		{"{1:33554448}/3", "{1:3.3554448e+07}/3"},
	} {
		v, err := vectorInput(t, sparsevec, tc.in, -1)
		if err != nil {
			t.Fatal(tc.in, err)
		}
		if got := vectorOutput(t, sparsevec, v); got != tc.out {
			t.Fatalf("%s -> %s want %s", tc.in, got, tc.out)
		}
	}
}

func TestVectorDiagnostics(t *testing.T) {
	vector, halfvec, sparsevec := vectorDescriptors(t)
	for _, tc := range []struct {
		d       *sqltype.Descriptor
		in      string
		code    string
		message string
		detail  string
	}{
		{vector, "", "22P02", `invalid input syntax for type vector: ""`, `Vector contents must start with "[".`},
		{vector, "1,2", "22P02", `invalid input syntax for type vector: "1,2"`, `Vector contents must start with "[".`},
		{vector, "[", "22P02", `invalid input syntax for type vector: "["`, ""},
		{vector, "[1,2,]", "22P02", `invalid input syntax for type vector: "[1,2,]"`, ""},
		{vector, "[1 2,3]", "22P02", `invalid input syntax for type vector: "[1 2,3]"`, ""},
		{vector, "[1,2,3", "22P02", `invalid input syntax for type vector: "[1,2,3"`, ""},
		{vector, "[1,2,3]x", "22P02", `invalid input syntax for type vector: "[1,2,3]x"`, "Junk after closing right brace."},
		{vector, "[]", "22000", "vector must have at least 1 dimension", ""},
		{vector, "[NaN]", "22000", "NaN not allowed in vector", ""},
		{vector, "[Infinity]", "22000", "infinite value not allowed in vector", ""},
		{vector, "[-Infinity]", "22000", "infinite value not allowed in vector", ""},
		{vector, "[1e999]", "22003", `"1e999" is out of range for type vector`, ""},
		{vector, "[.]", "22P02", `invalid input syntax for type vector: "[.]"`, ""},
		{vector, "[-.]", "22P02", `invalid input syntax for type vector: "[-.]"`, ""},
		{vector, "[.e5]", "22P02", `invalid input syntax for type vector: "[.e5]"`, ""},
		{vector, "[+.]", "22P02", `invalid input syntax for type vector: "[+.]"`, ""},
		{halfvec, "", "22P02", `invalid input syntax for type halfvec: ""`, `Vector contents must start with "[".`},
		{halfvec, "[]", "22000", "halfvec must have at least 1 dimension", ""},
		{halfvec, "[NaN]", "22000", "NaN not allowed in halfvec", ""},
		{halfvec, "[Infinity]", "22000", "infinite value not allowed in halfvec", ""},
		{halfvec, "[1e999]", "22003", `"1e999" is out of range for type halfvec`, ""},
		{halfvec, "[65520]", "22003", `"65520" is out of range for type halfvec`, ""},
		{halfvec, "[.]", "22P02", `invalid input syntax for type halfvec: "[.]"`, ""},
		{halfvec, "[70000]", "22003", `"70000" is out of range for type halfvec`, ""},
		{sparsevec, "", "22P02", `invalid input syntax for type sparsevec: ""`, `Vector contents must start with "{".`},
		{sparsevec, "{}", "22P02", `invalid input syntax for type sparsevec: "{}"`, "Unexpected end of input."},
		{sparsevec, "{1:1", "22P02", `invalid input syntax for type sparsevec: "{1:1"`, ""},
		{sparsevec, "{1:1,}/3", "22P02", `invalid input syntax for type sparsevec: "{1:1,}/3"`, ""},
		{sparsevec, "{1.5:1}/3", "22P02", `invalid input syntax for type sparsevec: "{1.5:1}/3"`, ""},
		{sparsevec, "{1:1}/3x", "22P02", `invalid input syntax for type sparsevec: "{1:1}/3x"`, "Junk after closing."},
		{sparsevec, "{1:1}/0", "22000", "sparsevec must have at least 1 dimension", ""},
		{sparsevec, "{1:1}/-3", "22000", "sparsevec must have at least 1 dimension", ""},
		{sparsevec, "{1:1}/1000000001", "54000", "sparsevec cannot have more than 1000000000 dimensions", ""},
		{sparsevec, "{0:1}/3", "22000", "sparsevec index out of bounds", ""},
		{sparsevec, "{4:1}/3", "22000", "sparsevec index out of bounds", ""},
		{sparsevec, "{1:1,1:2}/3", "22000", "sparsevec indices must not contain duplicates", ""},
		{sparsevec, "{1:NaN}/3", "22000", "NaN not allowed in sparsevec", ""},
		{sparsevec, "{1:Infinity}/3", "22000", "infinite value not allowed in sparsevec", ""},
		{sparsevec, "{1:1e999}/3", "22003", `"1e999" is out of range for type sparsevec`, ""},
		{sparsevec, "{1:1e-999}/3", "22003", `"1e-999" is out of range for type sparsevec`, ""},
		{sparsevec, "{1:.}/3", "22P02", `invalid input syntax for type sparsevec: "{1:.}/3"`, ""},
	} {
		_, err := vectorInput(t, tc.d, tc.in, -1)
		if err == nil {
			t.Fatalf("%s accepted %q", tc.d.Name(), tc.in)
		}
		diagnostic := vectorDiagnostic(t, err)
		if diagnostic.Code != tc.code || diagnostic.Message != tc.message || diagnostic.Detail != tc.detail {
			t.Fatalf("%s %q = %s %q detail %q; want %s %q detail %q", tc.d.Name(), tc.in, diagnostic.Code, diagnostic.Message, diagnostic.Detail, tc.code, tc.message, tc.detail)
		}
	}
	max := "[" + strings.Repeat("0,", 15999) + "0]"
	over := "[" + strings.Repeat("0,", 16000) + "0]"
	if _, err := vectorInput(t, vector, max, -1); err != nil {
		t.Fatal("16000 vector dimensions refused", err)
	}
	if _, err := vectorInput(t, vector, over, -1); err == nil {
		t.Fatal("16001 vector dimensions admitted")
	}
	diagnostic := vectorDiagnostic(t, func() error {
		_, err := vectorInput(t, vector, over, -1)
		return err
	}())
	if diagnostic.Code != "54000" || diagnostic.Message != "vector cannot have more than 16000 dimensions" {
		t.Fatal(diagnostic)
	}
	diagnostic = vectorDiagnostic(t, func() error {
		_, err := vectorInput(t, halfvec, over, -1)
		return err
	}())
	if diagnostic.Code != "54000" || diagnostic.Message != "halfvec cannot have more than 16000 dimensions" {
		t.Fatal(diagnostic)
	}
}

func TestVectorTypmod(t *testing.T) {
	vector, halfvec, sparsevec := vectorDescriptors(t)
	for _, tc := range []struct {
		d    *sqltype.Descriptor
		mods []int32
		want int32
		code string
		msg  string
	}{
		{vector, []int32{3}, 3, "", ""},
		{halfvec, []int32{16000}, 16000, "", ""},
		{sparsevec, []int32{1000000000}, 1000000000, "", ""},
		{vector, []int32{0}, 0, "22023", "dimensions for type vector must be at least 1"},
		{vector, []int32{-1}, 0, "22023", "dimensions for type vector must be at least 1"},
		{vector, []int32{16001}, 0, "22023", "dimensions for type vector cannot exceed 16000"},
		{vector, []int32{1, 2}, 0, "22023", "invalid type modifier"},
		{halfvec, []int32{0}, 0, "22023", "dimensions for type halfvec must be at least 1"},
		{halfvec, []int32{16001}, 0, "22023", "dimensions for type halfvec cannot exceed 16000"},
		{sparsevec, []int32{0}, 0, "22023", "dimensions for type sparsevec must be at least 1"},
		{sparsevec, []int32{1000000001}, 0, "22023", "dimensions for type sparsevec cannot exceed 1000000000"},
	} {
		usage, _, err := tc.d.ResolveModifiers(tc.mods...)
		if tc.code == "" {
			if err != nil || usage.Typmod != tc.want || !usage.Valid() {
				t.Fatalf("%s %v = %d, %v", tc.d.Name(), tc.mods, usage.Typmod, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("%s %v accepted", tc.d.Name(), tc.mods)
		}
		diagnostic := vectorDiagnostic(t, err)
		if diagnostic.Code != tc.code || diagnostic.Message != tc.msg {
			t.Fatalf("%s %v = %s %q", tc.d.Name(), tc.mods, diagnostic.Code, diagnostic.Message)
		}
	}
	if err := vector.CheckModifierSupport(); err != nil {
		t.Fatal(err)
	}
	if !vector.Usage().Valid() {
		t.Fatal("unmodified usage invalid")
	}
	if _, err := vectorInput(t, vector, "[1,2]", 3); err == nil {
		t.Fatal("wrong dimension accepted")
	} else if diagnostic := vectorDiagnostic(t, err); diagnostic.Code != "22000" || diagnostic.Message != "expected 3 dimensions, not 2" {
		t.Fatal(diagnostic)
	}
	for _, tc := range []struct {
		d    *sqltype.Descriptor
		in   string
		mod  int32
		want string
	}{
		{vector, "[1,2,3]", 3, "[1,2,3]"},
		{halfvec, "[1,2,3]", 3, "[1,2,3]"},
		{sparsevec, "{1:1,3:2}/3", 3, "{1:1,3:2}/3"},
	} {
		if _, err := vectorInput(t, tc.d, tc.in, tc.mod); err != nil {
			t.Fatal(tc.d.Name(), err)
		}
	}
	usage, _, err := vector.ResolveModifiers(3)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := sqltype.PlanCoercion(vector.Usage(), usage, sqltype.Assignment)
	if err != nil {
		t.Fatal(err)
	}
	untyped, err := vectorInput(t, vector, "[1,2,3]", -1)
	if err != nil {
		t.Fatal(err)
	}
	if coerced, err := plan.Apply(context.Background(), untyped, sqltype.InputEnvironment{}, sqltype.OutputEnvironment{}); err != nil || vectorOutput(t, vector, coerced) != "[1,2,3]" {
		t.Fatal("assignment coercion", err)
	}
	short, err := vectorInput(t, vector, "[1,2]", -1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.Apply(context.Background(), short, sqltype.InputEnvironment{}, sqltype.OutputEnvironment{}); err == nil {
		t.Fatal("assignment coercion admitted wrong dimension")
	} else if diagnostic := vectorDiagnostic(t, err); diagnostic.Code != "22000" || diagnostic.Message != "expected 3 dimensions, not 2" {
		t.Fatal(diagnostic)
	}
}

func TestVectorDatum(t *testing.T) {
	vector, halfvec, sparsevec := vectorDescriptors(t)
	for _, tc := range []struct {
		d    *sqltype.Descriptor
		in   string
		size int32
	}{
		{vector, "[1,2,3]", 20},
		{halfvec, "[1,2,3]", 14},
		{sparsevec, "{1:1,3:2}/3", 32},
	} {
		v, err := vectorInput(t, tc.d, tc.in, -1)
		if err != nil {
			t.Fatal(err)
		}
		size, err := sqltype.DatumSize(context.Background(), v)
		if err != nil || size != tc.size {
			t.Fatalf("%s %s size = %d, %v; want %d", tc.d.Name(), tc.in, size, err, tc.size)
		}
		same, err := vectorInput(t, tc.d, tc.in, -1)
		if err != nil {
			t.Fatal(err)
		}
		if !sqltype.SameDatum(v, same) {
			t.Fatal("same value differs", tc.d.Name())
		}
	}
	negZero, err := vectorInput(t, vector, "[-0]", -1)
	if err != nil {
		t.Fatal(err)
	}
	zero, err := vectorInput(t, vector, "[0]", -1)
	if err != nil {
		t.Fatal(err)
	}
	if sqltype.SameDatum(negZero, zero) {
		t.Fatal("signed zero identity admitted")
	}
	if bits, err := negZero.VectorDatum(); err != nil || math.Float32bits(bits.Elements[0]) != 0x80000000 {
		t.Fatal("signed zero payload", bits, err)
	}
	packed, err := sqltype.PackDatum(context.Background(), func() sqltype.Value {
		v, _ := vectorInput(t, vector, "[1,2,3]", -1)
		return v
	}(), vector.AttributeFacts().Storage)
	if err != nil {
		t.Fatal(err)
	}
	if size, err := sqltype.DatumSize(context.Background(), packed); err != nil || size != 17 {
		t.Fatal("packed size", size, err)
	}
}

func TestVectorArrays(t *testing.T) {
	vector, halfvec, sparsevec := vectorDescriptors(t)
	array, err := sqltype.Array(70011, "_vector", vector)
	if err != nil {
		t.Fatal(err)
	}
	v, err := array.Input(context.Background(), `{"[1,2]","[3,4]"}`, -1)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := array.Output(context.Background(), v); err != nil || got != `{"[1,2]","[3,4]"}` {
		t.Fatal(got, err)
	}
	if _, err := array.Input(context.Background(), `{"[1,2]","[3]"}`, 3); err == nil {
		t.Fatal("array typmod admitted wrong dimension")
	}
	halfArray, err := sqltype.Array(70012, "_halfvec", halfvec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := halfArray.Input(context.Background(), `{"[1,2]"}`, -1); err != nil {
		t.Fatal(err)
	}
	sparseArray, err := sqltype.Array(70013, "_sparsevec", sparsevec)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := sparseArray.Input(context.Background(), `{"{1:1}/3","{2:2}/3"}`, -1); err != nil {
		t.Fatal(err)
	} else if got, err := sparseArray.Output(context.Background(), v); err != nil || got != `{"{1:1}/3","{2:2}/3"}` {
		t.Fatal(got, err)
	}
}
