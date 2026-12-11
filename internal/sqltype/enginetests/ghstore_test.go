package enginetests

import (
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestGhstoreType(t *testing.T) {
	makeType := func(id sqltype.ID, name string) *sqltype.Descriptor {
		t.Helper()
		d, err := sqltype.Ghstore(id, name, "ext."+name)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := makeType(65000, "ghstore")
	if !d.IsGhstore() || !d.Concrete() || !d.IsUserDefined() || !d.IsInstalledScalar() || d.IsHstore() || d.IsIntbigGkey() || d.IsBuiltin() || d.DatabaseName() != "GHSTORE" {
		t.Fatal("ghstore must be a distinct installed storage type")
	}
	want := sqltype.PGTypeMetadata{
		PostgreSQLAttributeFacts: sqltype.PostgreSQLAttributeFacts{Length: -1, Alignment: "i", Storage: "p"},
		Kind:                     "b", Category: "U", Modifier: -1,
	}
	if metadata, ok := d.PGTypeMetadata(); !ok || metadata != want {
		t.Fatalf("ghstore metadata = %+v, want %+v", metadata, want)
	}
	if equality, order := sqltype.ComparisonCapabilities(d); equality || order {
		t.Fatal("storage metadata granted a logical key comparator")
	}

	renamed, imported := makeType(d.ID(), "relabeled"), makeType(65001, "relabeled")
	array, err := sqltype.Array(65002, "_ghstore", d)
	if err != nil || !array.Concrete() || array.Element() != d {
		t.Fatalf("missing genuine ghstore array: %v", err)
	}
	diagnostic := sqlstate.New("0A000", "cannot accept a value of type ghstore")
	for _, probe := range []struct {
		typ  *sqltype.Descriptor
		text string
	}{{d, ""}, {d, "a=>b"}, {renamed, "NULL"}, {array, `{"NULL"}`}} {
		value, err := probe.typ.Input(t.Context(), probe.text, -1)
		var got *sqlstate.Error
		if value.Type() != nil || !errors.As(err, &got) || !reflect.DeepEqual(got, diagnostic) {
			t.Fatalf("input %q: value=%v diagnostic=%#v error=%v", probe.text, value, got, err)
		}
	}
	original := sqltype.Null(d)
	if literal, err := d.SQLLiteral(t.Context(), original); err != nil || literal != "NULL" {
		t.Fatalf("typed NULL literal = %q, %v", literal, err)
	}
	if value, err := original.Retag(renamed); err != nil || value.Type() != renamed || !value.IsNull() {
		t.Fatalf("same-OID NULL remint: %v, %v", value, err)
	}
	if _, err := original.Retag(imported); err == nil {
		t.Fatal("ordinary remint accepted another OID")
	}
	foreign, err := sqltype.Hstore(d.ID(), d.Name(), d.SQLName())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := original.Retag(foreign); err == nil {
		t.Fatal("ordinary remint accepted a foreign family with the same OID and name")
	}
	if _, err := original.RemapGhstore(foreign); err == nil {
		t.Fatal("import accepted a foreign family with the same OID and name")
	}

	importedArray, err := sqltype.Array(65003, "_relabeled", imported)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"{}", "{NULL}", "[0:1]={NULL,NULL}"} {
		value, err := array.Input(t.Context(), text, -1)
		if err != nil {
			t.Fatal(err)
		}
		if data, err := array.AppendBinaryWithEnvironment(t.Context(), nil, value, sqltype.OutputEnvironment{}); data != nil || !reflect.DeepEqual(err, sqlstate.New("42883", "no binary output function available for type ghstore")) {
			t.Fatalf("binary array output of %q = %x, %v", text, data, err)
		}
		copied, err := value.MapArray(importedArray, func(v sqltype.Value, target *sqltype.Descriptor) (sqltype.Value, error) {
			return v.RemapGhstore(target)
		})
		if err != nil || copied.Type() != importedArray || value.Type() != array {
			t.Fatalf("array import of %q did not preserve real generations: %v", text, err)
		}
		if output, err := importedArray.Output(t.Context(), copied); err != nil || output != text {
			t.Fatalf("imported array output = %q, %v, want %q", output, err, text)
		}
	}
	for _, words := range [][]uint32{
		{0, 0, uint32(d.ID())},
		{1, 1, uint32(d.ID()), 1, 1, ^uint32(0)},
	} {
		var data []byte
		for _, word := range words {
			data = binary.BigEndian.AppendUint32(data, word)
		}
		if value, err := array.BinaryInputWithEnvironment(t.Context(), data, -1, sqltype.InputEnvironment{}); value.Type() != nil || !reflect.DeepEqual(err, sqlstate.New("42883", "no binary input function available for type ghstore")) {
			t.Fatalf("binary array input of %x = %v, %v", data, value, err)
		}
	}
}
