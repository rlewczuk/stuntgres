package sqltype

import (
	"bytes"
	"testing"
)

func TestPLpgSQLCursorCodec(t *testing.T) {
	types := testTypes()
	d := types[Refcursor]
	if d == nil || !d.Concrete() || d.ID() != 1790 || d.AssociatedArray() != 2201 || d.DatabaseName() != "REFCURSOR" || d.Usage().Collation.ID != 0 || IsCharacter(d.ID()) {
		t.Fatal("refcursor scalar identity", d)
	}
	array := types[2201]
	if !array.IsBuiltinRefcursorCompanion() || !array.Concrete() || !array.Usage().Valid() ||
		array.Element() != d || array.Name() != "_refcursor" || array.DatabaseName() != "_REFCURSOR" {
		t.Fatal("refcursor array identity", array)
	}
	fresh := testTypes()
	if a := fresh[2201]; !a.IsBuiltinRefcursorCompanion() || a == array || fresh[Refcursor] == d || a.Element() != fresh[Refcursor] {
		t.Fatal("refcursor array did not capture its own element generation", a)
	}
	facts, ok := d.PGTypeMetadata()
	if !ok || facts.Category != "U" || facts.Collation != 0 || facts.Input != 46 || facts.Output != 47 || facts.Receive != 2414 || facts.Send != 2415 {
		t.Fatal("refcursor catalog facts", facts, ok)
	}
	for _, name := range []string{"", "portal", "quoted'portal", "游标"} {
		value, err := d.Input(t.Context(), name, -1)
		if err != nil {
			t.Fatal(err)
		}
		text, err := value.Text()
		if err != nil || text != name || value.Type() != d {
			t.Fatal("typed input", value, err)
		}
		output, err := d.Output(t.Context(), value)
		if err != nil || output != name {
			t.Fatal("text codec", output, err)
		}
		encoded, err := d.AppendBinaryWithEnvironment(t.Context(), nil, value, OutputEnvironment{})
		if err != nil || !bytes.Equal(encoded, []byte(name)) {
			t.Fatal("binary output", encoded, err)
		}
		decoded, err := d.BinaryInputWithEnvironment(t.Context(), encoded, -1, InputEnvironment{})
		if err != nil || decoded != value {
			t.Fatal("binary round trip", decoded, err)
		}
		if !SameDatum(value, decoded) || SameDatum(value, String(d, name+"!")) || SameDatum(value, Null(d)) || SameDatum(value, String(types[Text], name)) {
			t.Fatal("physical cursor datum identity", name)
		}
		literal, err := d.SQLLiteral(t.Context(), value)
		if err != nil || len(literal) < 2 || literal[0] != '\'' || literal[len(literal)-1] != '\'' {
			t.Fatal("stored literal", literal, err)
		}
	}
	for _, bad := range []string{"a\x00b", string([]byte{0xff})} {
		if _, err := d.Input(t.Context(), bad, -1); err == nil {
			t.Fatal("invalid text accepted")
		}
		if _, err := d.BinaryInputWithEnvironment(t.Context(), []byte(bad), -1, InputEnvironment{}); err == nil {
			t.Fatal("invalid binary text accepted")
		}
	}
	if !Null(d).IsNull() || Null(d).Type() != d {
		t.Fatal("typed NULL")
	}
	if !SameDatum(Null(d), Null(d)) || SameDatum(Null(d), Null(types[Text])) {
		t.Fatal("cursor NULL datum identity")
	}
	for _, pair := range [][2]*Descriptor{{d, types[Text]}, {types[Text], d}} {
		if _, err := PlanCoercion(pair[0].Usage(), pair[1].Usage(), Explicit); err != nil {
			t.Fatal("explicit I/O cast", err)
		}
		if _, err := PlanCoercion(pair[0].Usage(), pair[1].Usage(), Implicit); err == nil {
			t.Fatal("broad implicit text cast")
		}
	}
	if err := d.CheckBinaryInput(); err != nil {
		t.Fatal(err)
	}
	if err := d.CheckBinaryOutput(); err != nil {
		t.Fatal(err)
	}

	const names = `{"name,with comma",NULL,"NULL",""}`
	value, err := array.Input(t.Context(), names, -1)
	want := [...]Value{String(d, "name,with comma"), Null(d), String(d, "NULL"), String(d, "")}
	if err != nil || value.Type() != array || value.ArrayLen() != len(want) {
		t.Fatal("typed array input", value, err)
	}
	for i, element := range want {
		if got := value.ArrayElement(i); !SameDatum(got, element) {
			t.Fatal("typed array element", i, got, element)
		}
	}
	if got, err := array.Output(t.Context(), value); err != nil || got != names {
		t.Fatal("array output", got, err)
	}
	empty, err := array.Input(t.Context(), "{}", -1)
	if err != nil || empty.Type() != array || empty.IsNull() || empty.ArrayRank() != 0 || empty.ArrayLen() != 0 {
		t.Fatal("typed empty array", empty, err)
	}
	if got, err := array.Output(t.Context(), empty); err != nil || got != "{}" {
		t.Fatal("empty array output", got, err)
	}
	if null := Null(array); null.Type() != array || !null.IsNull() {
		t.Fatal("typed array NULL", null)
	}
}
