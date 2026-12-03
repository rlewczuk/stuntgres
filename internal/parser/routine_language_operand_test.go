package parser

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/internal/sqlstate"
)

func TestRoutineLanguageOperand(t *testing.T) {
	long := strings.Repeat("É", 32)
	operand := `E'Pl\x50g` + long + `''SQL'`
	wantLanguage := func(prefix string) Identifier {
		return Identifier{
			Text: "PlPg" + long + "'SQL",
			Pos:  Position{Offset: len(prefix), Character: utf8.RuneCountInString(prefix) + 1},
		}
	}

	t.Run("procedure", func(t *testing.T) {
		const prefix = "/* café 雪 */ CREATE OR REPLACE PROCEDURE p() LANGUAGE "
		got, err := Parse(prefix + operand + " BEGIN ATOMIC SELECT 1; END")
		if err != nil || len(got) != 1 {
			t.Fatalf("expected one procedure declaration: %v, %v", got, err)
		}
		proc, ok := got[0].(*CreateFunction)
		if !ok || !proc.Procedure || !proc.Replace || len(proc.Standard) != 1 || proc.StandardReturn {
			t.Fatalf("expected replacement procedure with an atomic body, got %#v", got[0])
		}
		if want := wantLanguage(prefix); proc.Language != want {
			t.Errorf("procedure language got %#v want %#v", proc.Language, want)
		}
	})

	t.Run("do", func(t *testing.T) {
		const prefix = "/* café 雪 */ DO LANGUAGE "
		got, err := Parse(prefix + operand + " $$BEGIN END$$")
		if err != nil || len(got) != 1 {
			t.Fatalf("expected one DO statement: %v, %v", got, err)
		}
		do, ok := got[0].(*Do)
		if !ok || do.Body != "BEGIN END" {
			t.Fatalf("expected DO with its dollar-quoted body, got %#v", got[0])
		}
		if want := wantLanguage(prefix); do.Language != want {
			t.Errorf("DO language got %#v want %#v", do.Language, want)
		}
	})

	for _, tc := range []struct{ name, query string }{
		{"create_language", "CREATE LANGUAGE 'plpgsql' HANDLER plpgsql_call_handler"},
		{"alter_language", "ALTER LANGUAGE 'plpgsql' RENAME TO renamed"},
		{"drop_language", "DROP LANGUAGE 'plpgsql'"},
		{"create_transform", "CREATE TRANSFORM FOR hstore LANGUAGE 'plpgsql' (FROM SQL WITH FUNCTION f(internal))"},
		{"drop_transform", "DROP TRANSFORM FOR hstore LANGUAGE 'plpgsql' RESTRICT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.query)
			var diagnostic *sqlstate.Error
			if len(got) != 0 || !errors.As(err, &diagnostic) || diagnostic.Code != "42601" {
				t.Fatalf("%q: expected syntax error 42601 and no statements, got %v, %v", tc.query, got, err)
			}
		})
	}
}
