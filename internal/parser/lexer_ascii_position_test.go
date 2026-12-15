package parser

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/internal/sqlstate"
)

func TestLexerASCIIAndUTF8Positions(t *testing.T) {
	cases := []struct {
		name  string
		sql   string
		ascii bool
	}{
		{
			name:  "ascii",
			sql:   "-- lead\nSELECT 'hello', 1 + 2 FROM t; -- tail\n",
			ascii: true,
		},
		{
			name:  "utf8",
			sql:   "-- héllo\nSELECT 'αβγ', '🎉' FROM \"t_é\"; -- ☃\n",
			ascii: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, want := countRunes(tc.sql), utf8.RuneCountInString(tc.sql); got != want {
				t.Fatalf("countRunes(%q) = %d, want %d", tc.sql, got, want)
			}
			var commentPositions []Position
			opts := Options{
				StandardConformingStrings: true,
				LineComment: func(_ string, pos Position) error {
					commentPositions = append(commentPositions, pos)
					return nil
				},
			}
			stmts, err := ParseWithOptions(tc.sql, opts)
			if err != nil {
				t.Fatalf("ParseWithOptions failed: %v", err)
			}
			if len(stmts) != 1 {
				t.Fatalf("got %d statements, want 1", len(stmts))
			}
			if len(commentPositions) != 2 {
				t.Fatalf("got %d line comments, want 2", len(commentPositions))
			}
			for _, pos := range commentPositions {
				wantChar := utf8.RuneCountInString(tc.sql[:pos.Offset]) + 1
				if pos.Character != wantChar {
					t.Fatalf("comment pos %+v: Character = %d, want %d", pos, pos.Character, wantChar)
				}
			}

			// Also check syntax-error position reporting on both ASCII and UTF-8.
			badSQL := tc.sql + "SELECT FROM;"
			_, err = ParseWithOptions(badSQL, Options{StandardConformingStrings: true})
			if err == nil {
				t.Fatal("expected syntax error")
			}
			sqlErr, ok := err.(*sqlstate.Error)
			if !ok {
				t.Fatalf("expected *sqlstate.Error, got %T: %v", err, err)
			}
			at := strings.LastIndex(badSQL, ";")
			wantPos := strconv.Itoa(utf8.RuneCountInString(badSQL[:at]) + 1)
			if sqlErr.Position != wantPos {
				t.Fatalf("error Position = %q, want %q", sqlErr.Position, wantPos)
			}
		})
	}
}
