package parser

import (
	"slices"
	"testing"
)

func TestParseBatchStatementSpans(t *testing.T) {
	want := []string{
		" /* 雪; */ SELECT $$a;b$$",
		"\nCREATE FUNCTION f() RETURNS integer LANGUAGE SQL BEGIN ATOMIC SELECT 1; SELECT 2; END",
		" -- ;\n SELECT 3 ",
	}
	source := ";;" + want[0] + ";;" + want[1] + ";" + want[2] + ";; -- trailing"
	options := Options{StandardConformingStrings: true}
	statements, spans, err := ParseWithSpans(source, options)
	if err != nil || len(statements) != len(want) || len(spans) != len(want) {
		t.Fatalf("got %d statements and %v spans, error %v", len(statements), spans, err)
	}
	var text []string
	for _, span := range spans {
		text = append(text, source[span.Start:span.End])
	}
	if !slices.Equal(text, want) {
		t.Fatalf("statement source = %q; want %q", text, want)
	}
	if statements, spans, err := ParseWithSpans(source+"\nSELECT )", options); err == nil || len(statements) != 0 || len(spans) != 0 {
		t.Fatalf("invalid suffix returned %d statements and %v spans, error %v", len(statements), spans, err)
	}
}
