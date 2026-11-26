package parser

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestQueryTableCreateAST(t *testing.T) {
	for _, tc := range []struct {
		sql     string
		form    QueryTableForm
		noData  bool
		columns []string
	}{
		{`CREATE TABLE "schema"."copy" (a,b) AS SELECT 1,2`, CreateTableAs, false, []string{"a", "b"}},
		{`CREATE TABLE IF NOT EXISTS copy AS VALUES(1),(2) WITH DATA`, CreateTableAs, false, nil},
		{`CREATE TABLE copy AS (SELECT 1 AS x) WITH NO DATA`, CreateTableAs, true, nil},
		{`SELECT 1 AS x INTO TABLE copy`, SelectInto, false, nil},
		{`SELECT INTO copy FROM source`, SelectInto, false, nil},
		{`SELECT 1 INTO copy UNION ALL SELECT 2`, SelectInto, false, nil},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			statements, err := Parse(tc.sql)
			if err != nil || len(statements) != 1 {
				t.Fatal(statements, err)
			}
			creation, ok := statements[0].(*CreateQueryTable)
			if !ok || creation.Form != tc.form || creation.NoData != tc.noData || creation.Name.Parts[len(creation.Name.Parts)-1].Text != "copy" || creation.Query == nil {
				t.Fatal(statements[0])
			}
			if tc.form == SelectInto && creation.Persistence != PersistenceDefault {
				t.Fatal(creation.Persistence)
			}
			if LeftmostSelect(creation.Query).Into != nil {
				t.Fatal("destination remained executable query metadata")
			}
			var names []string
			for _, name := range creation.Columns {
				names = append(names, name.Text)
			}
			if !reflect.DeepEqual(names, tc.columns) {
				t.Fatal(names, tc.columns)
			}
			if creation.Name.Parts[len(creation.Name.Parts)-1].Pos.Character <= 0 || creation.Pos.Character != 1 {
				t.Fatal(creation.Name, creation.Pos)
			}
			if strings.Contains(tc.sql, "IF NOT EXISTS") != creation.IfNotExists {
				t.Fatal(creation.IfNotExists)
			}
		})
	}
}

func TestQueryTableCreateTemporaryInto(t *testing.T) {
	assertProjection := func(t *testing.T, producer *Select, value int64) {
		t.Helper()
		if producer == nil || producer.Set != nil || producer.Into != nil || producer.intoTempSite != 0 || len(producer.Targets) != 1 || len(producer.Labels) != 1 || producer.Labels[0].Text != "x" {
			t.Fatalf("unexpected producer: %+v", producer)
		}
		literal, ok := producer.Targets[0].(LiteralExpr)
		if !ok || literal.Value.Kind != IntegerValue || literal.Value.Integer != value {
			t.Fatalf("projection = %v, want integer %d", producer.Targets[0], value)
		}
	}
	for _, tc := range []struct {
		sql       string
		parts     []string
		unionAll  bool
		noTargets bool
	}{
		{`SELECT 1 AS x INTO TEMP copy`, []string{"copy"}, false, false},
		{`SELECT 1 AS x INTO TEMP TABLE copy`, []string{"copy"}, false, false},
		{`/* é */ SELECT 1 AS x INTO TEMPORARY "Schéma"."copié"`, []string{`"Schéma"`, `"copié"`}, false, false},
		{`SELECT 1 AS x INTO TEMPORARY TABLE copy UNION ALL SELECT 2 AS x`, []string{"copy"}, true, false},
		{`SELECT INTO TEMP copy FROM source`, []string{"copy"}, false, true},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			position := func(token string) Position {
				offset := strings.Index(tc.sql, token)
				return Position{Offset: offset, Character: len([]rune(tc.sql[:offset])) + 1}
			}
			statements, err := Parse(tc.sql)
			if err != nil || len(statements) != 1 {
				t.Fatal(statements, err)
			}
			creation, ok := statements[0].(*CreateQueryTable)
			selectPos := position("SELECT")
			if !ok || creation.Form != SelectInto || creation.Persistence != PersistenceTemporary || creation.OnCommit != OnCommitUnspecified || creation.OnCommitPos != (Position{}) || creation.Pos != selectPos || creation.Query == nil {
				t.Fatalf("unexpected statement: %+v", statements[0])
			}
			if len(creation.Name.Parts) != len(tc.parts) {
				t.Fatalf("unexpected destination: %+v", creation.Name)
			}
			for i, raw := range tc.parts {
				want := Identifier{Text: strings.Trim(raw, `"`), Pos: position(raw)}
				if got := creation.Name.Parts[i]; got != want {
					t.Fatalf("destination part %d = %+v, want %+v", i, got, want)
				}
			}
			producer := creation.Query
			if producer.Pos != selectPos || producer.Into != nil || producer.intoTempSite != 0 {
				t.Fatalf("unexpected query: %+v", producer)
			}
			if tc.unionAll {
				set := producer.Set
				if set == nil || set.Operator != "union" || !set.All {
					t.Fatalf("expected UNION ALL, got %+v", set)
				}
				assertProjection(t, set.Right, 2)
				producer = set.Left
			}
			if tc.noTargets {
				if len(producer.Targets) != 0 || len(producer.Labels) != 0 || producer.From == nil {
					t.Fatalf("unexpected targetless producer: %+v", producer)
				}
			} else {
				assertProjection(t, producer, 1)
			}
		})
	}
}

func TestQueryTableCreateSourceWalk(t *testing.T) {
	const noRowLockClauseMode RowLockClauseMode = ""
	statements, err := Parse("CREATE TABLE copy AS SELECT (SELECT x FROM nested_src),(SELECT x FROM mark_src FOR UPDATE),(SELECT x FROM mark_src) FROM outer_src,(SELECT x FROM derived_src) d")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	var modes []RowLockClauseMode
	err = VisitQuerySources(statements[0], nil, func(table *TableReference, query *Select) error {
		names = append(names, table.Name.Parts[0].Text)
		mode := noRowLockClauseMode
		if len(query.Locking) != 0 {
			mode = query.Locking[0].Mode
		}
		modes = append(modes, mode)
		return nil
	})
	if err != nil || !reflect.DeepEqual(names, []string{"outer_src", "derived_src", "nested_src", "mark_src", "mark_src"}) || !reflect.DeepEqual(modes, []RowLockClauseMode{noRowLockClauseMode, noRowLockClauseMode, noRowLockClauseMode, RowLockClauseModeUpdate, noRowLockClauseMode}) {
		t.Fatal(names, modes, err)
	}
	stop := errors.New("stop acquired occurrence")
	calls := 0
	err = VisitQuerySources(statements[0], nil, func(*TableReference, *Select) error {
		calls++
		if calls == 3 {
			return stop
		}
		return nil
	})
	if err != stop || calls != 3 {
		t.Fatal(calls, err)
	}
}

func TestQueryTableCreateNestedInto(t *testing.T) {
	const nested = "SELECT ... INTO is not allowed here"
	const setArm = "INTO is only allowed on first SELECT of UNION/INTERSECT/EXCEPT"
	const unlogged = "unlogged tables are unsupported"
	for _, tc := range []struct{ sql, code, message, token string }{
		{"CREATE TABLE copy AS SELECT 1 INTO inner_copy", "42601", nested, "inner_copy"},
		{"CREATE TABLE copy AS SELECT 1 INTO inner_copy UNION ALL SELECT 2", "42601", nested, "inner_copy"},
		{"SELECT * FROM (SELECT 1 INTO inner_copy) d", "42601", nested, "inner_copy"},
		{"SELECT (SELECT 1 INTO inner_copy)", "42601", nested, "inner_copy"},
		{"INSERT INTO copy SELECT 1 INTO inner_copy", "42601", nested, "inner_copy"},
		{"SELECT 1 UNION ALL SELECT 2 INTO inner_copy", "42601", setArm, "inner_copy"},
		{`SELECT * FROM (SELECT 1 INTO TEMPORARY "schéma".inner_copy) d`, "42601", nested, `"schéma"`},
		{"CREATE TABLE copy AS SELECT 1 INTO TEMP TABLE inner_copy", "42601", nested, "inner_copy"},
		{"SELECT 1 UNION ALL SELECT 2 INTO TEMP scoped.inner_copy", "42601", setArm, "scoped"},
		{"SELECT 42; SELECT 1 AS x INTO TEMP copy WITH NO DATA", "42601", `syntax error at or near "WITH"`, "WITH"},
		{"SELECT 1 INTO UNLOGGED copy", "0A000", unlogged, "UNLOGGED"},
		{"SELECT 1 INTO UNLOGGED TABLE copy", "0A000", unlogged, "UNLOGGED"},
	} {
		statements, err := Parse(tc.sql)
		var diagnostic *sqlstate.Error
		offset := strings.Index(tc.sql, tc.token)
		position := strconv.Itoa(len([]rune(tc.sql[:offset])) + 1)
		if statements != nil || !errors.As(err, &diagnostic) || diagnostic.Code != tc.code || diagnostic.Message != tc.message || diagnostic.Position != position {
			t.Fatal(tc.sql, statements, err)
		}
	}
	statements, err := Parse("CREATE VIEW copy AS SELECT 1 INTO inner_copy UNION ALL SELECT 2")
	if err != nil || LeftmostSelect(statements[0].(*CreateView).Query).Into == nil {
		t.Fatal(statements, err)
	}
}

func TestQueryTableCreateDeferredOptions(t *testing.T) {
	for _, persistence := range []struct {
		sql   string
		value Persistence
	}{{"", PersistencePermanent}, {"TEMP ", PersistenceTemporary}, {"TEMPORARY ", PersistenceTemporary}, {"UNLOGGED ", PersistenceUnlogged}} {
		for _, option := range []struct {
			sql    string
			action OnCommitAction
		}{{"", OnCommitUnspecified}, {"ON COMMIT PRESERVE ROWS ", OnCommitPreserve}, {"ON COMMIT DELETE ROWS ", OnCommitDelete}, {"ON COMMIT DROP ", OnCommitDrop}} {
			for _, guard := range []string{"", "IF NOT EXISTS "} {
				for _, names := range []string{"", "(renamed)"} {
					for _, data := range []string{"", " WITH DATA", " WITH NO DATA"} {
						query := "CREATE " + persistence.sql + "TABLE " + guard + `"copié"` + names + " " + option.sql + "AS SELECT 1 AS x" + data
						statements, err := Parse(query)
						if err != nil || len(statements) != 1 {
							t.Fatal(query, statements, err)
						}
						creation, ok := statements[0].(*CreateQueryTable)
						if !ok || creation.Form != CreateTableAs || creation.Persistence != persistence.value || creation.OnCommit != option.action || creation.IfNotExists != (guard != "") || creation.NoData != (data == " WITH NO DATA") || creation.Query == nil {
							t.Fatal(query, statements)
						}
						wantPos := Position{}
						if option.sql != "" {
							offset := strings.Index(query, "ON COMMIT")
							wantPos = Position{Offset: offset, Character: len([]rune(query[:offset])) + 1}
						}
						if creation.OnCommitPos.Offset != wantPos.Offset || creation.OnCommitPos.Character != wantPos.Character || creation.Pos.Character != 1 || creation.Name.Parts[0].Text != "copié" {
							t.Fatal(query, creation.OnCommitPos, wantPos, creation.Name)
						}
						if names == "" && len(creation.Columns) != 0 || names != "" && (len(creation.Columns) != 1 || creation.Columns[0].Text != "renamed") {
							t.Fatal(query, creation.Columns)
						}
					}
				}
			}
		}
	}
	query := "CREATE TABLE copy ON COMMIT DROP TABLESPACE pg_default AS SELECT 1"
	statements, err := Parse(query)
	var diagnostic *sqlstate.Error
	if statements != nil || !errors.As(err, &diagnostic) || diagnostic.Code != "0A000" || diagnostic.Message != "table tablespaces are unsupported" || diagnostic.Position != strconv.Itoa(strings.Index(query, "TABLESPACE")+1) {
		t.Fatal(query, statements, err)
	}
	for _, tc := range []struct{ query, token string }{
		{"CREATE TABLE copy AS SELECT 1 WITH NO", ""},
		{"CREATE TABLE copy AS SELECT 1 WITH DATA trailing", "trailing"},
		{"CREATE TABLE copy ON COMMIT PRESERVE frog AS SELECT 1", "frog"},
		{"CREATE TEMP TABLE copy ON COMMIT DROP ON COMMIT DROP AS SELECT 1", "ON COMMIT DROP AS"},
		{"CREATE TEMP TABLE copy ON COMMIT DELETE AS SELECT 1", "AS"},
		{"CREATE TEMP TABLE copy ON COMMIT BANANA ROWS AS SELECT 1", "BANANA"},
		{"CREATE TEMP TABLE copy AS SELECT 1 ON COMMIT DROP", "ON"},
		{"CREATE TEMP TABLE copy ON COMMIT DROP USING heap AS SELECT 1", "USING"},
		{"CREATE TEMP TABLE copy ON COMMIT DROP WITH (fillfactor=70) AS SELECT 1", "WITH"},
		{"CREATE TEMP TABLE copy TABLESPACE pg_default ON COMMIT DROP AS SELECT 1", "ON"},
		{"CREATE MATERIALIZED VIEW copy ON COMMIT DROP AS SELECT 1", "ON"},
		{"CREATE TEMP MATERIALIZED VIEW copy AS SELECT 1", "MATERIALIZED"},
	} {
		statements, err := Parse(tc.query)
		var diagnostic *sqlstate.Error
		position := len([]rune(tc.query)) + 1
		if tc.token != "" {
			position = len([]rune(tc.query[:strings.Index(tc.query, tc.token)])) + 1
		}
		if statements != nil || !errors.As(err, &diagnostic) || diagnostic.Code != "42601" || diagnostic.Position != strconv.Itoa(position) {
			t.Fatal(tc.query, statements, err, position)
		}
	}
	statements, err = Parse("CREATE TEMP TABLE preserve(rows) ON COMMIT PRESERVE ROWS AS SELECT 1")
	if err != nil || statements[0].(*CreateQueryTable).Name.Parts[0].Text != "preserve" || statements[0].(*CreateQueryTable).Columns[0].Text != "rows" {
		t.Fatal("ON COMMIT words lost identifier eligibility", statements, err)
	}
}
