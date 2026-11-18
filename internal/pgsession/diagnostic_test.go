package pgsession

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestPGSessionDiagnostic(t *testing.T) {
	native := &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42601", Message: "syntax", Detail: "detail", Hint: "hint", Position: "4", InternalPosition: "2", InternalQuery: "internal", Context: "context", Schema: "schema", Table: "table", Column: "column", DataType: "type", Constraint: "constraint", File: "file", Line: "1", Routine: "routine"}
	if got := Diagnostic(fmt.Errorf("wrapper: %w", native)); got != native {
		t.Fatalf("native diagnostic replaced: %+v", got)
	}
	foreign := Diagnostic(fmt.Errorf("wrapper: %w", loggingStateError{}))
	if !reflect.DeepEqual(foreign, &sqlstate.Error{Code: "22012", Message: "foreign primary"}) {
		t.Fatalf("invented foreign fields: %+v", foreign)
	}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded} {
		got := Diagnostic(fmt.Errorf("wrapper: %w", err))
		if got.Code != "57014" || got.Message != "wrapper: "+err.Error() || got.Severity != "" {
			t.Fatal(got)
		}
	}
	if got := Diagnostic(errors.New("unexpected")); !reflect.DeepEqual(got, &sqlstate.Error{Code: "XX000", Message: "unexpected"}) {
		t.Fatal(got)
	}
	if Diagnostic(nil) != nil {
		t.Fatal("nil diagnostic")
	}
}

type loggingStateError struct{}

func (loggingStateError) Error() string    { return "foreign primary" }
func (loggingStateError) SQLState() string { return "22012" }
