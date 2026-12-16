package contrib

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestDblinkExecResult(t *testing.T) {
	var text *sqltype.Descriptor
	for _, typ := range sqltype.Builtins() {
		if typ.ID() == sqltype.Text {
			text = typ
			break
		}
	}
	if text == nil {
		t.Fatal("missing TEXT descriptor")
	}
	checkText := func(t *testing.T, value sqltype.Value, err error, want string) {
		t.Helper()
		got, valueErr := value.Text()
		if err != nil || valueErr != nil || got != want || value.Type() != text {
			t.Fatalf("got %q (%v; %v), want TEXT %q", got, err, valueErr, want)
		}
	}
	checkDiagnostic := func(t *testing.T, err error, want sqlstate.Error) {
		t.Helper()
		var got *sqlstate.Error
		if !errors.As(err, &got) || *got != want {
			t.Fatalf("diagnostic = %#v (%v), want %#v", got, err, want)
		}
	}
	const unnamed = "while executing command on unnamed dblink connection"
	const name = `full "original" spelling`
	const namedContext = `while executing command on dblink connection named "full "original" spelling"`
	const fallback = "could not obtain message string for remote error"
	tuple := catalog.ExternalSQLResult{Tuple: true, CommandTag: "SELECT 0"}
	ctas := catalog.ExternalSQLResult{CommandTag: "SELECT 1", RowsAffected: 1}
	remote := sqlstate.Error{
		Severity: "FATAL", SeverityUnlocalized: "PANIC", Code: "22012", Message: "failure",
		Detail: "detail", Hint: "hint", Context: "remote context", Position: "1",
		InternalPosition: "2", InternalQuery: "query", Schema: "schema", Table: "table",
		Column: "column", DataType: "type", Constraint: "constraint", File: "file", Line: "3", Routine: "routine",
	}
	original := remote
	for _, failOnError := range []bool{true, false} {
		t.Run(fmt.Sprintf("fail_on_error=%t", failOnError), func(t *testing.T) {
			op := new(session.Operation)
			value, err := dblinkExecResult(op, text, []catalog.ExternalSQLResult{tuple, ctas}, nil, "", false, failOnError)
			checkText(t, value, err, "SELECT 1")
			for _, final := range []catalog.ExternalSQLResult{tuple, {Tuple: true, RowCount: 1, CommandTag: "SELECT 1"}} {
				_, err := dblinkExecResult(op, text, []catalog.ExternalSQLResult{ctas, final}, nil, "", false, failOnError)
				checkDiagnostic(t, err, sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "2F003", Message: "statement returning results not allowed"})
			}
			for _, originalErr := range []error{
				errors.New("driver contract violation"), &catalog.ExternalSQLUnavailableError{Capability: "ordinary provider failure"},
				fmt.Errorf("provider canceled: %w", context.Canceled), context.DeadlineExceeded,
			} {
				_, err := dblinkExecResult(op, text, nil, originalErr, "", false, failOnError)
				if err != originalErr {
					t.Fatalf("ordinary error = %v, want original %v", err, originalErr)
				}
			}
			if len(op.Notices) != 0 {
				t.Fatalf("command or local error emitted notices: %v", op.Notices)
			}

			for _, tc := range []struct {
				label   string
				results []catalog.ExternalSQLResult
				remote  error
				name    string
				named   bool
				want    sqlstate.Error
			}{
				{label: "absent result", want: sqlstate.Error{Code: "08006", Message: fallback, Context: unnamed}},
				{label: "empty final tag", results: []catalog.ExternalSQLResult{ctas, {}}, want: sqlstate.Error{Code: "08006", Message: fallback, Context: unnamed}},
				{label: "missing code", remote: &sqlstate.Error{Message: "primary"}, want: sqlstate.Error{Code: "08006", Message: "primary", Context: unnamed}},
				{label: "missing primary", remote: &sqlstate.Error{Code: "42601"}, want: sqlstate.Error{Code: "42601", Message: fallback, Context: unnamed}},
				{label: "named diagnostic", remote: fmt.Errorf("wrapped: %w", &remote), name: name, named: true, want: sqlstate.Error{
					Code: "22012", Message: "failure", Detail: "detail", Hint: "hint", Context: "remote context\n" + namedContext,
				}},
			} {
				t.Run(tc.label, func(t *testing.T) {
					value, err := dblinkExecResult(op, text, tc.results, tc.remote, tc.name, tc.named, failOnError)
					notices := op.DetachNotices()
					if failOnError {
						tc.want.Severity, tc.want.SeverityUnlocalized = "ERROR", "ERROR"
						checkDiagnostic(t, err, tc.want)
						if len(notices) != 0 {
							t.Fatalf("error emitted notices: %v", notices)
						}
					} else {
						checkText(t, value, err, "ERROR")
						tc.want.Severity, tc.want.SeverityUnlocalized = "NOTICE", "NOTICE"
						if len(notices) != 1 || notices[0] != tc.want {
							t.Fatalf("notices = %#v, want exactly %#v", notices, tc.want)
						}
					}
				})
			}
			if remote != original {
				t.Fatalf("provider diagnostic mutated: %#v", remote)
			}
		})
	}
}
