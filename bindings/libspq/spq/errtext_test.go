package spq

import "testing"

func TestSPQErrTextExamples(t *testing.T) {
	syntax := []ErrorField{{'S', "ERROR"}, {'V', "ERROR"}, {'C', "42601"}, {'M', "syntax error at or near \"FORM\""}, {'P', "10"}, {'F', "scan.l"}, {'L', "1244"}, {'R', "scanner_yyerror"}}
	unique := []ErrorField{{'S', "ERROR"}, {'C', "23505"}, {'M', "duplicate key value violates unique constraint \"t_pkey\""}, {'D', "Key (id)=(1) already exists."}, {'s', "public"}, {'t', "t"}, {'n', "t_pkey"}}
	notice := []ErrorField{{'S', "NOTICE"}, {'C', "00000"}, {'M', "hello"}, {'W', "PL/pgSQL function f() line 3 at RAISE"}}
	errorFields := []ErrorField{{'S', "ERROR"}, {'C', "00000"}, {'M', "hello"}, {'W', "PL/pgSQL function f() line 3 at RAISE"}}
	for _, tt := range []struct {
		name    string
		fields  []ErrorField
		query   string
		isError bool
		v       Verbosity
		cv      ContextVisibility
		want    string
	}{
		{"syntax/default", syntax, "SELECT * FORM t", true, ErrorsDefault, ShowContextErrors, "ERROR:  syntax error at or near \"FORM\"\nLINE 1: SELECT * FORM t\n                 ^\n"},
		{"syntax/terse", syntax, "SELECT * FORM t", true, ErrorsTerse, ShowContextErrors, "ERROR:  syntax error at or near \"FORM\" at character 10\n"},
		{"syntax/verbose", syntax, "SELECT * FORM t", true, ErrorsVerbose, ShowContextErrors, "ERROR:  42601: syntax error at or near \"FORM\"\nLINE 1: SELECT * FORM t\n                 ^\nLOCATION:  scanner_yyerror, scan.l:1244\n"},
		{"syntax/sqlstate", syntax, "SELECT * FORM t", true, ErrorsSQLState, ShowContextErrors, "ERROR:  42601\n"},
		{"second-line", []ErrorField{{'S', "ERROR"}, {'C', "42703"}, {'M', "column \"nope\" does not exist"}, {'P', "13"}}, "SELECT 1,\n  nope\nFROM t", true, ErrorsDefault, ShowContextErrors, "ERROR:  column \"nope\" does not exist\nLINE 2:   nope\n          ^\n"},
		{"unique/default", unique, "", true, ErrorsDefault, ShowContextErrors, "ERROR:  duplicate key value violates unique constraint \"t_pkey\"\nDETAIL:  Key (id)=(1) already exists.\n"},
		{"unique/verbose", unique, "", true, ErrorsVerbose, ShowContextErrors, "ERROR:  23505: duplicate key value violates unique constraint \"t_pkey\"\nDETAIL:  Key (id)=(1) already exists.\nSCHEMA NAME:  public\nTABLE NAME:  t\nCONSTRAINT NAME:  t_pkey\n"},
		{"notice/never", notice, "", false, ErrorsDefault, ShowContextNever, "NOTICE:  hello\n"},
		{"notice/errors", notice, "", false, ErrorsDefault, ShowContextErrors, "NOTICE:  hello\n"},
		{"notice/always", notice, "", false, ErrorsDefault, ShowContextAlways, "NOTICE:  hello\nCONTEXT:  PL/pgSQL function f() line 3 at RAISE\n"},
		{"error/errors", errorFields, "", true, ErrorsDefault, ShowContextErrors, "ERROR:  hello\nCONTEXT:  PL/pgSQL function f() line 3 at RAISE\n"},
		{"error/never", errorFields, "", true, ErrorsDefault, ShowContextNever, "ERROR:  hello\n"},
		{"internal-query", []ErrorField{{'S', "ERROR"}, {'C', "42703"}, {'M', "column \"nope\" does not exist"}, {'p', "8"}, {'q', "SELECT nope"}, {'W', "PL/pgSQL function f() line 3 at SQL statement"}}, "", true, ErrorsDefault, ShowContextErrors, "ERROR:  column \"nope\" does not exist\nLINE 1: SELECT nope\n               ^\nQUERY:  SELECT nope\nCONTEXT:  PL/pgSQL function f() line 3 at SQL statement\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := FormatError(tt.fields, tt.query, 6, tt.isError, tt.v, tt.cv); got != tt.want {
				t.Fatalf("FormatError = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSPQErrTextPosition(t *testing.T) {
	for _, tt := range []struct {
		name, text    string
		pos, encoding int
		want          string
	}{
		{"long/start", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 5, 6, "LINE 1: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa...\n            ^\n"},
		{"long/middle", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 52, 6, "LINE 1: ...aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa...\n                                                             ^\n"},
		{"long/end", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 95, 6, "LINE 1: ...aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n                                                                 ^\n"},
		{"tab", "a\tb", 3, 6, "LINE 1: a b\n          ^\n"},
		{"crlf", "a\r\nb", 4, 6, "LINE 2: b\n        ^\n"},
		{"cr", "a\rb", 3, 6, "LINE 2: b\n        ^\n"},
		{"lf", "a\nb", 3, 6, "LINE 2: b\n        ^\n"},
		{"two-digit-line", "\n\n\n\n\n\n\n\n\nx", 10, 6, "LINE 10: x\n         ^\n"},
		{"zero", "abc", 0, 6, ""},
		{"negative", "abc", -1, 6, ""},
		{"past-eof", "abc", 5, 6, ""},
		{"eof", "abc", 4, 6, "LINE 1: abc\n           ^\n"},
		{"empty", "", 1, 6, "LINE 1: \n        ^\n"},
		{"combining", "a\u0301x", 3, 6, "LINE 1: a\u0301x\n          ^\n"},
		{"han", "漢x", 2, 6, "LINE 1: 漢x\n          ^\n"},
		{"latin1", "\xe9x", 2, 8, "LINE 1: \xe9x\n         ^\n"},
		{"invalid-utf8", "\xffx", 2, 6, "LINE 1: \xffx\n         ^\n"},
		{"multibyte", "\x81\x40x", 2, 35, "LINE 1: \x81\x40x\n         ^\n"},
		{"truncated-multibyte", "\x81", 2, 35, "LINE 1: \x81\n         ^\n"},
		{"wide-window", "漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢", 1, 6, "LINE 1: 漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢漢...\n        ^\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := positionDisplay(tt.text, tt.pos, tt.encoding); got != tt.want {
				t.Fatalf("positionDisplay = %q, want %q", got, tt.want)
			}
		})
	}
	for _, tt := range []struct {
		name   string
		fields []ErrorField
		query  string
		v      Verbosity
		want   string
	}{
		{"external-zero", []ErrorField{{'M', "bad"}, {'P', "0"}}, "abc", ErrorsDefault, "bad\n"},
		{"external-past-eof", []ErrorField{{'M', "bad"}, {'P', "5"}}, "abc", ErrorsDefault, "bad\n"},
		{"external-eof", []ErrorField{{'M', "bad"}, {'P', "4"}}, "abc", ErrorsDefault, "bad\nLINE 1: abc\n           ^\n"},
		{"terse", []ErrorField{{'M', "bad"}, {'P', "2"}}, "abc", ErrorsTerse, "bad at character 2\n"},
		{"missing-query", []ErrorField{{'M', "bad"}, {'P', "2"}}, "", ErrorsDefault, "bad at character 2\n"},
		{"original-position-suffix", []ErrorField{{'M', "bad"}, {'P', "002tail"}}, "", ErrorsDefault, "bad at character 002tail\n"},
		{"leading-digits", []ErrorField{{'M', "bad"}, {'P', "002tail"}}, "abc", ErrorsDefault, "bad\nLINE 1: abc\n         ^\n"},
		{"plus", []ErrorField{{'M', "bad"}, {'P', "+2"}}, "abc", ErrorsDefault, "bad\n"},
		{"space", []ErrorField{{'M', "bad"}, {'P', " 2"}}, "abc", ErrorsDefault, "bad\n"},
		{"nondigit", []ErrorField{{'M', "bad"}, {'P', "x2"}}, "abc", ErrorsDefault, "bad\n"},
		{"empty-position", []ErrorField{{'M', "bad"}, {'P', ""}}, "abc", ErrorsDefault, "bad\n"},
		{"internal-empty-query", []ErrorField{{'M', "bad"}, {'p', "1"}, {'q', ""}}, "", ErrorsDefault, "bad\nLINE 1: \n        ^\nQUERY:  \n"},
		{"internal-absent-query", []ErrorField{{'M', "bad"}, {'p', "1"}}, "", ErrorsDefault, "bad at character 1\n"},
		{"internal-terse", []ErrorField{{'M', "bad"}, {'p', "2"}, {'q', "xyz"}}, "", ErrorsTerse, "bad at character 2\n"},
		{"external-precedence", []ErrorField{{'M', "bad"}, {'P', "2"}, {'p', "3"}, {'q', "xyz"}}, "abc", ErrorsDefault, "bad\nLINE 1: abc\n         ^\nQUERY:  xyz\n"},
		{"external-zero-precedence", []ErrorField{{'M', "bad"}, {'P', "0"}, {'p', "3"}, {'q', "xyz"}}, "abc", ErrorsDefault, "bad\nQUERY:  xyz\n"},
		{"external-empty-precedence", []ErrorField{{'M', "bad"}, {'P', ""}, {'p', "3"}, {'q', "xyz"}}, "abc", ErrorsDefault, "bad\nQUERY:  xyz\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := FormatError(tt.fields, tt.query, 6, true, tt.v, ShowContextErrors); got != tt.want {
				t.Fatalf("FormatError = %q, want %q", got, tt.want)
			}
		})
	}
	for _, tt := range []struct {
		r    rune
		want int
	}{
		{'a', 1}, {'\u0301', 1}, {'\u20dd', 1}, {'漢', 2}, {'한', 2}, {'あ', 2}, {'ア', 2},
		{'\uff00', 2}, {'\uff60', 2}, {'\uffe0', 2}, {'\uffe6', 2},
		{'\ufeff', 1}, {'\uff61', 1}, {'\uffdf', 1}, {'\uffe7', 1},
	} {
		if got := charWidth(tt.r); got != tt.want {
			t.Errorf("charWidth(%U) = %d, want %d", tt.r, got, tt.want)
		}
	}
}

func TestSPQErrTextNoFields(t *testing.T) {
	for _, tt := range []struct {
		name   string
		fields []ErrorField
		query  string
		v      Verbosity
		want   string
	}{
		{"nil", nil, "", ErrorsDefault, "\n"},
		{"message-only", []ErrorField{{'M', "hello"}}, "", ErrorsDefault, "hello\n"},
		{"nonlocalized-only", []ErrorField{{'V', "ERROR"}}, "", ErrorsDefault, "\n"},
		{"empty-severity-message", []ErrorField{{'S', ""}, {'M', ""}}, "", ErrorsDefault, ":  \n"},
		{"sqlstate-missing", []ErrorField{{'S', "ERROR"}, {'M', "bad"}, {'P', "2"}, {'D', "d"}, {'H', "h"}, {'q', "q"}, {'W', "w"}, {'s', "s"}, {'t', "t"}, {'c', "c"}, {'d', "y"}, {'n', "n"}, {'R', "f"}, {'F', "f.c"}, {'L', "7"}}, "abc", ErrorsSQLState, "ERROR:  bad at character 2\n"},
		{"sqlstate-empty", []ErrorField{{'S', "ERROR"}, {'C', ""}, {'M', "bad"}, {'P', "2"}}, "abc", ErrorsSQLState, "ERROR:  \n"},
		{"location-r", []ErrorField{{'M', "bad"}, {'R', "f"}}, "", ErrorsVerbose, "bad\nLOCATION:  f, \n"},
		{"location-fl", []ErrorField{{'M', "bad"}, {'F', "f.c"}, {'L', "7"}}, "", ErrorsVerbose, "bad\nLOCATION:  f.c:7\n"},
		{"location-rfl", []ErrorField{{'M', "bad"}, {'R', "f"}, {'F', "f.c"}, {'L', "7"}}, "", ErrorsVerbose, "bad\nLOCATION:  f, f.c:7\n"},
		{"location-f", []ErrorField{{'M', "bad"}, {'F', "f.c"}}, "", ErrorsVerbose, "bad\nLOCATION:  \n"},
		{"location-l", []ErrorField{{'M', "bad"}, {'L', "7"}}, "", ErrorsVerbose, "bad\nLOCATION:  \n"},
		{"complete-order", []ErrorField{{'S', "ERROR"}, {'C', "XX000"}, {'M', "bad"}, {'D', "d"}, {'H', "h"}, {'q', "q"}, {'W', "w"}, {'s', "s"}, {'t', "t"}, {'c', "c"}, {'d', "y"}, {'n', "n"}, {'R', "f"}, {'F', "f.c"}, {'L', "7"}}, "", ErrorsVerbose, "ERROR:  XX000: bad\nDETAIL:  d\nHINT:  h\nQUERY:  q\nCONTEXT:  w\nSCHEMA NAME:  s\nTABLE NAME:  t\nCOLUMN NAME:  c\nDATATYPE NAME:  y\nCONSTRAINT NAME:  n\nLOCATION:  f, f.c:7\n"},
		{"duplicate-last", []ErrorField{{'M', "first"}, {'M', "last"}}, "", ErrorsDefault, "last\n"},
		{"duplicate-empty-last", []ErrorField{{'M', "first"}, {'M', ""}}, "", ErrorsDefault, "\n"},
		{"unknown", []ErrorField{{'?', "ignored"}, {'M', "hello"}, {'!', "ignored"}}, "", ErrorsDefault, "hello\n"},
		{"empty-labels", []ErrorField{{'D', ""}, {'H', ""}, {'q', ""}, {'W', ""}, {'s', ""}, {'t', ""}, {'c', ""}, {'d', ""}, {'n', ""}, {'R', ""}, {'F', ""}, {'L', ""}}, "", ErrorsVerbose, "\nDETAIL:  \nHINT:  \nQUERY:  \nCONTEXT:  \nSCHEMA NAME:  \nTABLE NAME:  \nCOLUMN NAME:  \nDATATYPE NAME:  \nCONSTRAINT NAME:  \nLOCATION:  , :\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := FormatError(tt.fields, tt.query, 6, true, tt.v, ShowContextErrors); got != tt.want {
				t.Fatalf("FormatError = %q, want %q", got, tt.want)
			}
		})
	}
	for _, tt := range []struct {
		name    string
		fields  []ErrorField
		code    byte
		want    string
		present bool
	}{
		{"missing", nil, 'M', "", false},
		{"other-code", []ErrorField{{'S', "ERROR"}}, 'M', "", false},
		{"last", []ErrorField{{'M', "first"}, {'M', "last"}}, 'M', "last", true},
		{"last-empty", []ErrorField{{'M', "first"}, {'M', ""}}, 'M', "", true},
	} {
		t.Run("field/"+tt.name, func(t *testing.T) {
			got, present := field(tt.fields, tt.code)
			if got != tt.want || present != tt.present {
				t.Fatalf("field = (%q, %t), want (%q, %t)", got, present, tt.want, tt.present)
			}
		})
	}
	for _, tt := range []struct {
		text string
		want int
	}{
		{"", 0}, {"x12", 0}, {" 12", 0}, {"-12", 0}, {"+12", 0}, {"0012tail", 12}, {"0", 0}, {"123", 123},
	} {
		if got := leadingInt(tt.text); got != tt.want {
			t.Errorf("leadingInt(%q) = %d, want %d", tt.text, got, tt.want)
		}
	}
	// A bounded result must not wrap negative or turn an oversized position
	// into an in-range caret; returning normally also witnesses no panic.
	oversized := "9999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999999"
	if got := leadingInt(oversized); got <= 3 {
		t.Errorf("oversized leadingInt = %d, want a positive out-of-range position", got)
	}
	if got := FormatError([]ErrorField{{'M', "bad"}, {'P', oversized}}, "abc", 6, true, ErrorsDefault, ShowContextErrors); got != "bad\n" {
		t.Errorf("oversized FormatError = %q, want %q", got, "bad\n")
	}
}
