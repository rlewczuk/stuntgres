package parser

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"stuntgres/internal/sqlstate"
	"testing"
	"unicode/utf8"
)

func TestBtreeIndexSyntaxAndOptions(t *testing.T) {
	statements, err := Parse(`CREATE INDEX ON t(n); CREATE INDEX IF NOT EXISTS "I" ON public."T" USING btree ("N" DESC NULLS LAST,index ASC NULLS FIRST,n); CREATE TABLE index(index INT)`)
	if err != nil {
		t.Fatal(err)
	}
	if len(statements) != 3 {
		t.Fatal(statements)
	}
	omitted := statements[0].(*CreateIndex)
	if omitted.Name.Text != "" || omitted.Method != "btree" || omitted.Keys[0].Nulls != NullsDefault {
		t.Fatal(omitted)
	}
	index := statements[1].(*CreateIndex)
	if index.Name.Text != "I" || !index.IfNotExists || len(index.Table.Parts) != 2 || index.Table.Parts[1].Text != "T" || index.Method != "btree" {
		t.Fatal(index)
	}
	want := []IndexKey{
		{Column: index.Keys[0].Column, Pos: index.Keys[0].Column.Pos, Desc: true, DirectionExplicit: true, Nulls: NullsLast},
		{Column: index.Keys[1].Column, Pos: index.Keys[1].Column.Pos, DirectionExplicit: true, Nulls: NullsFirst},
		{Column: index.Keys[2].Column, Pos: index.Keys[2].Column.Pos, Nulls: NullsDefault},
	}
	if !reflect.DeepEqual(index.Keys, want) || index.Keys[0].Column.Text != "N" || index.Keys[1].Column.Text != "index" {
		t.Fatal(index.Keys, want)
	}
	if index.Pos.Character == 0 || index.Name.Pos.Character == 0 || index.Keys[0].Column.Pos.Character == 0 {
		t.Fatal("lost positions", index)
	}
}

func TestBtreeIndexOnlySyntax(t *testing.T) {
	position := func(character int) Position {
		if character == 0 { return Position{} }
		return Position{Offset: character-1, Character: character}
	}
	for _, tc := range []struct {
		query, name string
		skip bool
		namePos, schemaPos, tablePos, keyPos int
	}{
		{"CREATE INDEX ON ONLY public.t(v)", "", false, 0, 22, 29, 31},
		{"CREATE INDEX i ON ONLY public.t(v)", "i", false, 14, 24, 31, 33},
		{"CREATE INDEX IF NOT EXISTS i ON ONLY public.t(v)", "i", true, 28, 38, 45, 47},
	} {
		statements, err := Parse(tc.query)
		if err != nil || len(statements) != 1 { t.Fatal(tc.query, statements, err) }
		index, ok := statements[0].(*CreateIndex)
		if !ok { t.Fatalf("%s: unexpected statement %T", tc.query, statements[0]) }
		want := CreateIndex{
			Name: Identifier{Text: tc.name, Pos: position(tc.namePos)}, Only: true, IfNotExists: tc.skip,
			Table: ObjectName{Parts: []Identifier{{Text: "public", Pos: position(tc.schemaPos)}, {Text: "t", Pos: position(tc.tablePos)}}},
			Method: "btree", Keys: []IndexKey{{Column: Identifier{Text: "v", Pos: position(tc.keyPos)}, Pos: position(tc.keyPos), Nulls: NullsDefault}},
			Pos: position(1),
		}
		if !reflect.DeepEqual(*index, want) { t.Fatalf("%s: got %#v want %#v", tc.query, *index, want) }
	}
	for _, query := range []string{
		"CREATE INDEX ON ONLY", "CREATE INDEX i ON ONLY public.t()",
		"CREATE INDEX IF NOT EXISTS ON ONLY public.t(v)", "CREATE INDEX ON ONLY public.t(v) junk",
	} {
		statements, err := Parse(query)
		var diagnostic *sqlstate.Error
		if statements != nil || !errors.As(err, &diagnostic) || diagnostic.Code != "42601" { t.Fatal(query, statements, diagnostic, err) }
	}
}
func TestBtreeIndexSyntaxDiagnostics(t *testing.T) {
	for _, tc := range []struct{ query, message, position string }{
		{"CREATE INDEX s.i ON t(n)", `syntax error at or near "."`, "15"},
		{"CREATE INDEX i ON t ()", `syntax error at or near ")"`, "22"},
		{"/*é*/ CREATE INDEX s.i ON t(n)", `syntax error at or near "."`, "21"},
	} {
		_, err := Parse(tc.query)
		var got *sqlstate.Error
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42601", Message: tc.message, Position: tc.position}
		if !errors.As(err, &got) || !reflect.DeepEqual(*got, want) {
			t.Fatalf("%s: got %#v want %#v: %v", tc.query, got, want, err)
		}
	}
}
func TestBtreeIndexExcludedDefinitions(t *testing.T) {
	for _, tc := range []struct{ query, message, position string }{
		{"CREATE INDEX i ON t(n) TABLESPACE pg_default", "index tablespaces are unsupported", "24"},
	} {
		_, err := Parse(tc.query)
		var got *sqlstate.Error
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000", Message: tc.message, Position: tc.position}
		if !errors.As(err, &got) || !reflect.DeepEqual(*got, want) {
			t.Fatalf("%s: got %#v want %#v: %v", tc.query, got, want, err)
		}
	}
}

func TestUniqueIndexPolicySyntax(t *testing.T) {
	for _, query := range []string{
		"CREATE UNIQUE INDEX ON t(a)",
		"CREATE UNIQUE INDEX u ON t(a DESC NULLS FIRST,b) INCLUDE(p) NULLS NOT DISTINCT",
		"CREATE UNIQUE INDEX IF NOT EXISTS u ON t(a) NULLS DISTINCT",
		"CREATE INDEX u ON t(a) NULLS NOT DISTINCT",
	} {
		statements, err := Parse(query)
		if err != nil || len(statements) != 1 {
			t.Fatal(query, statements, err)
		}
		index := statements[0].(*CreateIndex)
		if index.Unique != strings.HasPrefix(query, "CREATE UNIQUE") || index.NullsNotDistinct != strings.HasSuffix(query, "NULLS NOT DISTINCT") {
			t.Fatal(query, index)
		}
	}
}

func TestHashIndexSuffixClauseOrder(t *testing.T) {
	q := "CREATE UNIQUE INDEX ix ON t USING btree(n) INCLUDE(p) NULLS NOT DISTINCT WITH(fillfactor=75)"
	statements, err := Parse(q)
	if err != nil || len(statements) != 1 {
		t.Fatal(statements, err)
	}
	index := statements[0].(*CreateIndex)
	if !index.Unique || index.UniquePos.Character != 8 || !index.NullsNotDistinct || len(index.Include) != 1 || len(index.Options) != 1 || index.Options[0].Value.Integer != 75 || index.WithPos.Character != strings.Index(q, "WITH")+1 || index.NullsPos.Character != strings.Index(q, "NULLS")+1 {
		t.Fatal("ordered suffix lost integrated UNIQUE policy or storage options", index)
	}
	for _, tc := range []struct{ query, token string }{
		{"CREATE INDEX ix ON t USING hash(n) WITH(fillfactor=75) WITH(fillfactor=80)", "WITH"},
		{"CREATE INDEX ix ON t USING hash(n) WITH(fillfactor=9) WITH(fillfactor=75)", "WITH"},
		{"CREATE INDEX ix ON t USING hash(n) TABLESPACE pg_default WITH(fillfactor=75)", "WITH"},
		{"CREATE INDEX ix ON t USING hash(n) WHERE n>0 WITH(fillfactor=75)", "WITH"},
		{"CREATE INDEX ix ON t USING hash(n) WHERE n>0 TABLESPACE pg_default", "TABLESPACE"},
		{"CREATE INDEX ix ON t USING hash(n) TABLESPACE pg_default TABLESPACE pg_default", "TABLESPACE"},
		{"CREATE INDEX ix ON t USING hash(n) WHERE n>0 WHERE n<3", "WHERE"},
	} {
		statements, err := Parse(tc.query)
		var diagnostic *sqlstate.Error
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42601", Message: `syntax error at or near "` + tc.token + `"`, Position: strconv.Itoa(strings.LastIndex(tc.query, tc.token) + 1)}
		if statements != nil || !errors.As(err, &diagnostic) || !reflect.DeepEqual(*diagnostic, want) {
			t.Fatal("malformed suffix bypassed complete syntax validation", tc.query, statements, diagnostic, want, err)
		}
	}
	for _, tc := range []struct{ query, token, message string }{
		{"CREATE INDEX ix ON t USING hash(n) WITH(fillfactor=75) TABLESPACE pg_default WHERE n>0", "TABLESPACE", "index tablespaces are unsupported"},
	} {
		_, err := Parse(tc.query)
		var diagnostic *sqlstate.Error
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000", Message: tc.message, Position: strconv.Itoa(strings.Index(tc.query, tc.token) + 1)}
		if !errors.As(err, &diagnostic) || !reflect.DeepEqual(*diagnostic, want) {
			t.Fatal("released clause order changed the existing capability boundary", tc.query, diagnostic, want, err)
		}
	}
}

func TestHashIndexSyntaxAdmission(t *testing.T) {
	for _, q := range []string{
		`CREATE UNIQUE INDEX ON t USING hash(n) WITH(fillfactor=-1,toast.fillfactor=80)`,
		`CREATE UNIQUE INDEX ix ON t USING hash(n) WITH(fillfactor=75)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS ix ON t USING hash(n) WITH(fillfactor=80.0)`,
		`CREATE INDEX ix ON t USING btree(n) WITH(fillfactor=80)`,
	} {
		statements, err := Parse(q)
		if err != nil {
			t.Fatal(q, err)
		}
		index := statements[0].(*CreateIndex)
		if len(index.Options) == 0 || index.WithPos.Character == 0 || index.Options[0].Name.Text != "fillfactor" || !index.Options[0].HasValue {
			t.Fatal("storage options lost before execution admission", q, index)
		}
		if index.Method == "hash" && (!index.Unique || index.UniquePos.Character != 8) {
			t.Fatal(q, index)
		}
		if index.Method == "btree" && index.Unique {
			t.Fatal(q, index)
		}
	}
	statements, err := Parse(`CREATE INDEX ix ON t USING hash(n) WITH(fillfactor=-1,toast.fillfactor=80)`)
	if err != nil {
		t.Fatal(err)
	}
	options := statements[0].(*CreateIndex).Options
	if options[0].Value.Kind != IntegerValue || options[0].Value.Integer != -1 || options[1].Namespace != "toast" || options[1].Name.Text != "fillfactor" {
		t.Fatal(options)
	}
}

func TestBtreeIndexPartialPredicateAST(t *testing.T) {
	for _, q := range []string{
		"CREATE INDEX ix ON t(n) WHERE active",
		"CREATE INDEX ix ON t((10/n)) INCLUDE(active) WHERE active AND n>0",
		"CREATE INDEX ix ON t(n) WHERE (SELECT TRUE)",
		"CREATE INDEX ix ON t(n) WHERE (VALUES(TRUE))",
		"CREATE INDEX ix ON t(n) WHERE count(*)>0",
		"CREATE INDEX ix ON t USING hash(n) WITH(fillfactor=75) WHERE n>0",
	} {
		statements, err := Parse(q + "; SELECT count(*) FROM t")
		if err != nil {
			t.Fatal(q, err)
		}
		index := statements[0].(*CreateIndex)
		if index.Predicate == nil || index.Predicate.SourcePosition().Character == 0 || len(statements) != 2 {
			t.Fatal("lost predicate, position or consumer reset", index)
		}
	}
}

func TestBtreeIndexPartialRepeatedWhere(t *testing.T) {
	for _, predicate := range []string{"FALSE", "(SELECT TRUE)", "(VALUES(TRUE))", "count(*)>0"} {
		for _, prefix := range []string{"", "/*é*/ ", "INSERT INTO t VALUES(99,TRUE); ", "/*é*/ INSERT INTO t VALUES(99,TRUE); "} {
			q := prefix + "CREATE INDEX ix ON t(n) WHERE " + predicate + " WHERE active"
			statements, err := Parse(q)
			var got *sqlstate.Error
			want := sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42601",
				Message:  `syntax error at or near "WHERE"`,
				Position: strconv.Itoa(utf8.RuneCountInString(q[:strings.LastIndex(q, "WHERE")]) + 1),
			}
			if !errors.As(err, &got) || !reflect.DeepEqual(*got, want) {
				t.Fatalf("%s: got %#v want %#v: %v", q, got, want, err)
			}
			if len(statements) != 0 {
				t.Fatal("malformed complete input exposed statements", statements)
			}
		}
	}
}

func TestExpressionIndexSyntax(t *testing.T) {
	for _, q := range []string{"CREATE INDEX ix ON t(lower(v))", "CREATE INDEX ix ON t(pg_catalog.lower(v))", "CREATE INDEX ix ON t(pg_catalog.random())", "CREATE INDEX ix ON t((n+1))", "CREATE INDEX ix ON t((count(*)))", "CREATE INDEX ix ON t(((SELECT n FROM t)))", "CREATE INDEX ix ON t((1+(SELECT n FROM t)))", "CREATE INDEX ix ON t(((VALUES (1))))"} {
		statements, err := Parse(q)
		if err != nil {
			t.Fatal(q, err)
		}
		key := statements[0].(*CreateIndex).Keys[0]
		if key.Expression == nil || key.Column.Text != "" {
			t.Fatal(q, key)
		}
	}
}

func TestIndexClausesAST(t *testing.T) {
	statements, err := Parse(`CREATE INDEX "é" ON public.t(s COLLATE pg_catalog."C" pg_catalog.text_pattern_ops DESC NULLS FIRST,n int4_ops(foo=-1,ASC=+1)) INCLUDE((n),lower(s),s COLLATE missing,n missing_ops,n ASC,n NULLS LAST,pg_catalog.lower(s),"pg_catalog"."lower"(missing)); CREATE TABLE include(include INT,tablespace TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	d := statements[0].(*CreateIndex)
	if len(d.Keys) != 2 || len(d.Include) != 8 || !d.Keys[0].Desc || !d.Keys[0].DirectionExplicit || d.Keys[0].Nulls != NullsFirst || d.Keys[0].Collation.Parts[1].Text != "C" || d.Keys[0].Opclass.Parts[1].Text != "text_pattern_ops" {
		t.Fatal(d)
	}
	if len(d.Keys[1].Options) != 2 || d.Keys[1].Options[0].Name.Text != "foo" || d.Keys[1].Options[0].Value != "-1" || d.Keys[1].Options[1].Name.Text != "asc" || d.Keys[1].Options[1].Value != "+1" {
		t.Fatal(d.Keys[1])
	}
	if d.Include[0].Expression == nil || d.Include[1].Expression == nil || d.Include[2].Collation == nil || d.Include[3].Opclass == nil || !d.Include[4].DirectionExplicit || d.Include[4].Desc || d.Include[5].Nulls != NullsLast || d.Include[6].Expression == nil || d.Include[7].Expression == nil {
		t.Fatal(d.Include)
	}
	if d.Keys[0].Pos.Character == 0 || d.Include[0].Pos.Character == 0 || len(statements) != 2 {
		t.Fatal("lost shape, complete input or source positions", d)
	}
}

func TestIndexClausesConditionalShape(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind ConditionalKind
	}{{"coalesce", Coalesce}, {"nullif", NullIf}, {"greatest", Greatest}, {"least", Least}} {
		q := "CREATE INDEX ix ON t(" + tc.name + "(n,n) int4_ops) INCLUDE(" + tc.name + "(missing,missing))"
		statements, err := Parse(q)
		if err != nil {
			t.Fatal(q, err)
		}
		d := statements[0].(*CreateIndex)
		for _, raw := range []IndexKey{d.Keys[0], d.Include[0]} {
			expr, ok := raw.Expression.(ConditionalExpr)
			if !ok || expr.Kind != tc.kind || len(expr.Args) != 2 || expr.Pos.Character == 0 || raw.Column.Text != "" {
				t.Fatal("SQL-special index syntax lost shared conditional AST", q, raw)
			}
		}
	}
	statements, err := Parse(`CREATE INDEX ix ON t("coalesce"(n,n)) INCLUDE(pg_catalog.coalesce(missing,missing))`)
	if err != nil {
		t.Fatal(err)
	}
	d := statements[0].(*CreateIndex)
	if _, ok := d.Keys[0].Expression.(FunctionExpr); !ok {
		t.Fatal("quoted ordinary function became SQL-special syntax", d.Keys[0])
	}
	if _, ok := d.Include[0].Expression.(FunctionExpr); !ok {
		t.Fatal("qualified ordinary function became SQL-special syntax", d.Include[0])
	}
}
