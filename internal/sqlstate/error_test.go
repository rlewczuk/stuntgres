package sqlstate

import "testing"

func TestNew(t *testing.T) {
	got := New("22023", "invalid parameter")
	want := Error{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22023", Message: "invalid parameter",
		Detail: "", Hint: "", Position: "", InternalPosition: "", InternalQuery: "", Context: "",
		Schema: "", Table: "", Column: "", DataType: "", Constraint: "", File: "", Line: "", Routine: "",
	}
	if *got != want {
		t.Fatalf("diagnostic = %#v, want %#v", *got, want)
	}
	if got.Error() != "stuntgres: invalid parameter" {
		t.Errorf("Error() = %q", got.Error())
	}
	if got.SQLState() != "22023" {
		t.Errorf("SQLState() = %q", got.SQLState())
	}
}

func TestNewAt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		character int
		position  string
	}{
		{"positive", 14, "14"},
		{"zero", 0, "0"},
		{"negative", -7, "-7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := NewAt("42601", "syntax error", tc.character)
			want := Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42601", Message: "syntax error",
				Detail: "", Hint: "", Position: tc.position, InternalPosition: "", InternalQuery: "", Context: "",
				Schema: "", Table: "", Column: "", DataType: "", Constraint: "", File: "", Line: "", Routine: "",
			}
			if *got != want {
				t.Fatalf("diagnostic = %#v, want %#v", *got, want)
			}
			if got.Error() != "stuntgres: syntax error" {
				t.Errorf("Error() = %q", got.Error())
			}
			if got.SQLState() != "42601" {
				t.Errorf("SQLState() = %q", got.SQLState())
			}
		})
	}
}
