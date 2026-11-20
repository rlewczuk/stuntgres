package parser

import "testing"

func TestCheckSelectedScalarContext(t *testing.T) {
	for _, query := range []string{
		"CREATE TABLE t(a INT CHECK(abs(a)=1))",
		"CREATE TABLE t(a INT CHECK(pg_catalog.abs(a)=1))",
		"CREATE TABLE t(a INT CHECK(COALESCE(abs(a),1)=1))",
		"CREATE TABLE t(a INT CHECK(CASE WHEN a IS NULL THEN TRUE ELSE abs(CAST(a AS BIGINT))=1 END))",
		"CREATE TABLE t(a INT CHECK(num_nonnulls(a)=1 AND current_schemas(false) IS NOT NULL))",
		"CREATE TABLE t(a INT CHECK(random()>=0 AND random()<1))",
		"CREATE TABLE t(a INT CHECK(abs /* ) CHECK ( */ (a)=1) DEFAULT 1 NOT NULL,CHECK(a>0) NO INHERIT)",
		"CREATE TABLE t(a TEXT CHECK(a='CHECK ( abs( )'),b INT CHECK(abs(b)=1))",
		`CREATE TABLE "check"("abs" INT CHECK("abs"=1),"random" INT CHECK(random>0))`,
		"CREATE TABLE t(a INT CHECK((abs(a))=1));CREATE TABLE u(b INT DEFAULT 1 NOT NULL)",
	} {
		query := query
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			statements, err := Parse(query)
			if err != nil || len(statements) == 0 {
				t.Fatal(query, statements, err)
			}
		})
	}
}

func TestCheckSelectedScalarContextDoesNotLeak(t *testing.T) {
	for _, suffix := range []string{
		"CREATE TABLE u(a INT DEFAULT abs(1))",
	} {
		query := "CREATE TABLE t(a INT CHECK(abs(a)=1));" + suffix
		t.Run(suffix, func(t *testing.T) {
			t.Parallel()
			statements, err := Parse(query)
			if err != nil || len(statements) != 2 {
				t.Fatal("DEFAULT call lost after CHECK", statements, err)
			}
			checkDefaultCallAST(t, statements[1], "abs", 1)
		})
	}
	// Selected calls share operands independently of CHECK lexer state.
	// Compare their ASTs with and without a preceding CHECK.
	for _, suffix := range []string{
		"SELECT abs(a)=1 FROM t",
		"SELECT a FROM t WHERE abs(a)=1",
	} {
		t.Run(suffix, func(t *testing.T) {
			t.Parallel()
			standalone, err := Parse(suffix)
			if err != nil || len(standalone) != 1 {
				t.Fatal("selected comparison rejected without CHECK", standalone, err)
			}
			statements, err := Parse("CREATE TABLE t(a INT CHECK(abs(a)=1));" + suffix)
			if err != nil || len(statements) != 2 {
				t.Fatal("selected comparison rejected after CHECK", statements, err)
			}
			for _, stmt := range []Statement{standalone[0], statements[1]} {
				selectStmt := stmt.(*Select)
				expr := selectStmt.Targets[0]
				if selectStmt.Where != nil {
					expr = selectStmt.Where
				}
				comparison, ok := expr.(OperatorExpr)
				if !ok || comparison.Name.Parts[0].Text != "=" || len(comparison.Args) != 2 {
					t.Fatal("lost selected comparison AST", expr)
				}
				call, ok := comparison.Args[0].(FunctionExpr)
				if !ok || call.Name.Parts[0].Text != "abs" || len(call.Args) != 1 {
					t.Fatal("lost selected comparison call", comparison.Args[0])
				}
			}
		})
	}
	for _, query := range []string{
		`CREATE TABLE "check"(a INT DEFAULT abs(1))`,
		"CREATE TABLE t(a INT CHECK(abs(a)=1) DEFAULT abs(1))",
		"CREATE TABLE t(a INT CHECK(abs(a)=1) NO INHERIT CHECK(abs(a)=2) DEFAULT abs(1))",
	} {
		statements, err := Parse(query)
		if err != nil || len(statements) != 1 {
			t.Fatal("DEFAULT call lost beside CHECK syntax", query, statements, err)
		}
		checkDefaultCallAST(t, statements[0], "abs", 1)
	}
}

func TestDefaultSelectedFunctionAST(t *testing.T) {
	for _, name := range []string{
		"pg_table_is_visible", "pg_type_is_visible", "pg_collation_is_visible", "pg_conversion_is_visible", "pg_ts_config_is_visible", "pg_ts_dict_is_visible", "pg_ts_parser_is_visible", "pg_ts_template_is_visible", "pg_statistics_obj_is_visible",
		"abs", "num_nulls", "random",
	} {
		for _, prefix := range []string{"", "pg_catalog."} {
			for _, grouped := range []bool{false, true} {
				call := prefix + name + "(23)"
				if grouped {
					call = "(" + call + ")"
				}
				statements, err := Parse("CREATE TABLE default_syntax(id BOOL DEFAULT " + call + ")")
				if err != nil || len(statements) != 1 {
					t.Fatal(call, statements, err)
				}
				checkDefaultCallAST(t, statements[0], name, 1)
			}
		}
	}
	for _, query := range []string{
		"CREATE TABLE t(v TEXT DEFAULT btrim(' x '))",
		"CREATE TABLE t(v TEXT DEFAULT normalize('é',NFC))",
		"CREATE TABLE t(v TEXT DEFAULT 'x'||42)",
	} {
		statements, err := Parse(query)
		if err != nil || len(statements) != 1 {
			t.Fatal(query, statements, err)
		}
	}
}

func checkDefaultCallAST(t *testing.T, statement Statement, name string, argc int) {
	t.Helper()
	column := statement.(*CreateTable).Elements[0].Column
	for _, constraint := range column.Constraints {
		if constraint.Default == nil {
			continue
		}
		call, ok := constraint.Default.(FunctionExpr)
		if !ok || call.Name.Parts[len(call.Name.Parts)-1].Text != name || len(call.Args) != argc || call.Pos.Character == 0 {
			t.Fatal("lost DEFAULT call syntax", constraint.Default)
		}
		return
	}
	t.Fatal("lost DEFAULT constraint", column)
}

func TestCheckASTIdentityAndModifiers(t *testing.T) {
	statements, err := Parse("CREATE TABLE t(a INT CONSTRAINT c CHECK(a=1) NO INHERIT NOT NULL,CONSTRAINT d CHECK(a>0))")
	if err != nil {
		t.Fatal(err)
	}
	table := statements[0].(*CreateTable)
	column := table.Elements[0].Column
	if len(column.Constraints) != 2 || column.Constraints[0].Check == nil || column.Constraints[0].NotNull || column.Constraints[0].Check.Name.Text != "c" || !column.Constraints[0].Check.NoInherit || !column.Constraints[1].NotNull {
		t.Fatal(column)
	}
	if table.Elements[1].Check == nil || table.Elements[1].NotNull != nil || table.Elements[1].Check.Name.Text != "d" || table.Elements[1].Check.NoInherit {
		t.Fatal(table.Elements[1])
	}
}

func TestCheckQualifiedColumnAST(t *testing.T) {
	statements, err := Parse("CREATE TABLE t(CONSTRAINT c CHECK(public.t.a<t.b),a INT DEFAULT 1,b INT)")
	if err != nil {
		t.Fatal(err)
	}
	check := statements[0].(*CreateTable).Elements[0].Check
	comparison, ok := check.Expression.(OperatorExpr)
	if !ok || len(comparison.Args) != 2 {
		t.Fatal(check.Expression)
	}
	for i, want := range [][]string{{"public", "t", "a"}, {"t", "b"}} {
		column, ok := comparison.Args[i].(ColumnExpr)
		if !ok || len(column.Name.Parts) != len(want) {
			t.Fatal(comparison.Args[i])
		}
		for j, part := range want {
			if column.Name.Parts[j].Text != part || column.Name.Parts[j].Pos.Character == 0 {
				t.Fatal(column)
			}
		}
	}
}

func TestCheckSearchVisibilityContext(t *testing.T) {
	for _, name := range []string{"pg_ts_config_is_visible", "pg_ts_dict_is_visible", "pg_ts_parser_is_visible", "pg_ts_template_is_visible", "pg_statistics_obj_is_visible"} {
		for _, prefix := range []string{"", "pg_catalog."} {
			query := "CREATE TABLE t(id oid CHECK(" + prefix + name + "(id)))"
			statements, err := Parse(query)
			if err != nil || len(statements) != 1 {
				t.Fatal(query, statements, err)
			}
			check := statements[0].(*CreateTable).Elements[0].Column.Constraints[0].Check
			call, ok := check.Expression.(FunctionExpr)
			if !ok || call.Name.Parts[len(call.Name.Parts)-1].Text != name || len(call.Args) != 1 || call.Pos.Character == 0 {
				t.Fatal("lost stored inquiry authority", check.Expression)
			}
			if _, ok := call.Args[0].(ColumnExpr); !ok {
				t.Fatal("lost dynamic CHECK operand", call.Args)
			}
		}
	}
}
