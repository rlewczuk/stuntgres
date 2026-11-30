package parser

import (
	"strings"
	"testing"
)

func TestFDWParser(t *testing.T) {
	for _, q := range []string{
		"CREATE FOREIGN DATA WRAPPER w NO HANDLER NO VALIDATOR OPTIONS(a '1',b '2')",
		"CREATE FOREIGN DATA WRAPPER w HANDLER public.h VALIDATOR public.v",
		"CREATE FOREIGN DATA WRAPPER w HANDLER h NO HANDLER",
		"ALTER FOREIGN DATA WRAPPER w NO HANDLER VALIDATOR v OPTIONS(SET a '2',DROP b,ADD c '3')",
		"ALTER FOREIGN DATA WRAPPER w RENAME TO other",
		"ALTER FOREIGN DATA WRAPPER w OWNER TO CURRENT_USER",
		"CREATE SERVER IF NOT EXISTS s TYPE 'sql' VERSION '' FOREIGN DATA WRAPPER w OPTIONS(a '1')",
		"ALTER SERVER s VERSION NULL OPTIONS(SET a '2',DROP b)",
		"ALTER SERVER s VERSION 'next'",
		"ALTER SERVER s OWNER TO owner_role",
		"ALTER SERVER s RENAME TO other",
		"CREATE USER MAPPING IF NOT EXISTS FOR PUBLIC SERVER s OPTIONS(a '1')",
		"CREATE USER MAPPING FOR USER SERVER s",
		"CREATE USER MAPPING FOR CURRENT_USER SERVER s OPTIONS(user 'postgres')",
		"ALTER USER MAPPING FOR CURRENT_USER SERVER s OPTIONS(SET user 'reader')",
		"ALTER USER MAPPING FOR CURRENT_USER SERVER s OPTIONS(DROP user)",
		"ALTER USER MAPPING FOR SESSION_USER SERVER s OPTIONS(SET a '2')",
		"DROP USER MAPPING IF EXISTS FOR CURRENT_ROLE SERVER s",
		"CREATE FOREIGN TABLE IF NOT EXISTS public.f(id integer OPTIONS(remote 'key') NOT NULL,label text CHECK(label<>'bad')) SERVER s OPTIONS(remote 'data')",
		"CREATE FOREIGN TABLE f() INHERITS(p) SERVER s",
		"CREATE FOREIGN TABLE f PARTITION OF p FOR VALUES FROM(0) TO(10) SERVER s",
		"CREATE FOREIGN TABLE IF NOT EXISTS f PARTITION OF p DEFAULT SERVER s",
		"CREATE FOREIGN TABLE f(id integer,CONSTRAINT named EXCLUDE USING btree(id WITH =)) SERVER s",
		"ALTER FOREIGN TABLE f ADD COLUMN key integer CONSTRAINT named PRIMARY KEY",
		"ALTER FOREIGN TABLE f ADD COLUMN key integer CONSTRAINT named REFERENCES p(id)",
		"ALTER FOREIGN TABLE f OPTIONS(SET a '2'),ALTER COLUMN id OPTIONS(DROP absent)",
		"ALTER FOREIGN TABLE f ADD COLUMN note text,ALTER COLUMN id SET NOT NULL",
		"ALTER FOREIGN TABLE f ADD COLUMN note text OPTIONS(column_name 'remote') NOT NULL",
		"ALTER FOREIGN TABLE f ADD COLUMN IF NOT EXISTS note text OPTIONS(column_name 'remote')",
		"ALTER FOREIGN TABLE f ALTER COLUMN id SET DEFAULT 1,ALTER COLUMN note DROP DEFAULT",
		"ALTER FOREIGN TABLE f RENAME COLUMN id TO key",
		"ALTER FOREIGN TABLE f RENAME TO other",
		"ALTER FOREIGN TABLE f SET SCHEMA dest",
		"ALTER FOREIGN TABLE f OWNER TO CURRENT_USER",
		"DROP FOREIGN TABLE IF EXISTS f,g CASCADE",
		"DROP FOREIGN DATA WRAPPER IF EXISTS w,x RESTRICT",
		"DROP SERVER IF EXISTS s,t CASCADE",
		"IMPORT FOREIGN SCHEMA remote LIMIT TO(a,c) FROM SERVER s INTO local_schema OPTIONS(a '1')",
		"IMPORT FOREIGN SCHEMA remote EXCEPT(b) FROM SERVER s INTO local_schema",
	} {
		statements, err := Parse(q)
		if err != nil || len(statements) != 1 {
			t.Fatalf("%s: statements=%#v err=%v", q, statements, err)
		}
		if _, ok := statements[0].(*ForeignDDL); !ok {
			t.Fatalf("%s parsed as %T", q, statements[0])
		}
	}
	statements, err := Parse("CREATE FOREIGN TABLE f(id integer OPTIONS(a 'column')) SERVER s OPTIONS(a 'table')")
	if err != nil {
		t.Fatal(err)
	}
	f := statements[0].(*ForeignDDL)
	if f.Server.Text != "s" || len(f.Table.Elements) != 1 || len(f.Options) != 1 || f.Options[0].Value != "table" || len(f.ColumnOptions["id"]) != 1 || f.ColumnOptions["id"][0].Value != "column" {
		t.Fatalf("lost foreign definition: %#v", f)
	}
	importSQL := `IMPORT FOREIGN SCHEMA remote EXCEPT (ONLY (ignored_db.ignored."Leaf"), other.parent *, ONLY named.single) FROM SERVER s INTO local_schema`
	statements, err = Parse(importSQL)
	if err != nil {
		t.Fatal(err)
	}
	f = statements[0].(*ForeignDDL)
	if !f.ImportExcept || len(f.ImportFilter) != 3 {
		t.Fatalf("lost import filter: %#v", f)
	}
	for i, want := range []struct{ name, token string }{{"Leaf", `"Leaf"`}, {"parent", "parent"}, {"single", "single"}} {
		if got := f.ImportFilter[i]; got.Text != want.name || got.Pos.Character != strings.Index(importSQL, want.token)+1 {
			t.Fatalf("import filter %d = %#v, want terminal identifier %q", i, got, want.name)
		}
	}
	for _, prefix := range []string{"CREATE", "ALTER"} {
		q := prefix + ` FOREIGN DATA WRAPPER "é" NO VALIDATOR HANDLER public.h VALIDATOR public.v NO HANDLER`
		statements, err := Parse(q)
		if err != nil {
			t.Fatal(q, err)
		}
		support := statements[0].(*ForeignDDL).Support
		if len(support) != 4 {
			t.Fatalf("lost support occurrences: %#v", support)
		}
		kinds := []ForeignSupportOptionKind{ForeignSupportOptionKindValidator, ForeignSupportOptionKindHandler, ForeignSupportOptionKindValidator, ForeignSupportOptionKindHandler}
		tokens := []string{"NO VALIDATOR", "HANDLER public.h", "VALIDATOR public.v", "NO HANDLER"}
		for i, option := range support {
			want := len([]rune(q[:strings.Index(q, tokens[i])])) + 1
			if option.Kind != kinds[i] || option.Pos.Character != want {
				t.Fatalf("support %d: %#v, want kind %s position %d", i, option, kinds[i], want)
			}
			if i == 0 || i == 3 {
				if option.Function != nil {
					t.Fatal("NO clause retained a function")
				}
			} else if option.Function == nil || len(option.Function.Parts) != 2 || option.Function.Parts[0].Text != "public" || option.Function.Parts[1].Text != []string{"", "h", "v"}[i] {
				t.Fatalf("lost owned support name: %#v", option)
			}
		}
	}
	empty, serverType, version := "", "sql", "next"
	for _, tc := range []struct {
		query      string
		serverType *string
		version    *string
		versionSet bool
	}{
		{query: "CREATE SERVER s FOREIGN DATA WRAPPER w"},
		{query: "CREATE SERVER s TYPE '' FOREIGN DATA WRAPPER w", serverType: &empty},
		{query: "CREATE SERVER s TYPE 'sql' FOREIGN DATA WRAPPER w", serverType: &serverType},
		{query: "CREATE SERVER s VERSION NULL FOREIGN DATA WRAPPER w", versionSet: true},
		{query: "CREATE SERVER s VERSION '' FOREIGN DATA WRAPPER w", version: &empty, versionSet: true},
		{query: "CREATE SERVER s VERSION 'next' FOREIGN DATA WRAPPER w", version: &version, versionSet: true},
		{query: "CREATE SERVER fdw_vs TYPE '' VERSION NULL FOREIGN DATA WRAPPER fdw_v OPTIONS(seed 'quote''=雪')", serverType: &empty, versionSet: true},
		{query: "CREATE SERVER IF NOT EXISTS s TYPE 'sql' VERSION NULL FOREIGN DATA WRAPPER w", serverType: &serverType, versionSet: true},
		{query: "CREATE SERVER s TYPE '' VERSION '' FOREIGN DATA WRAPPER w", serverType: &empty, version: &empty, versionSet: true},
		{query: "CREATE SERVER s TYPE 'sql' VERSION 'next' FOREIGN DATA WRAPPER w", serverType: &serverType, version: &version, versionSet: true},
	} {
		statements, err := Parse(tc.query)
		if err != nil || len(statements) != 1 {
			t.Fatalf("%s: statements=%#v err=%v", tc.query, statements, err)
		}
		f, ok := statements[0].(*ForeignDDL)
		if !ok {
			t.Fatalf("%s parsed as %T", tc.query, statements[0])
		}
		if f.Action != "create" || f.Kind != "server" || f.VersionSet != tc.versionSet {
			t.Fatalf("%s: lost server declaration: %#v", tc.query, f)
		}
		if (f.ServerType == nil) != (tc.serverType == nil) || f.ServerType != nil && *f.ServerType != *tc.serverType {
			t.Fatalf("%s: server type=%v, want %v", tc.query, f.ServerType, tc.serverType)
		}
		if (f.Version == nil) != (tc.version == nil) || f.Version != nil && *f.Version != *tc.version {
			t.Fatalf("%s: version=%v, want %v", tc.query, f.Version, tc.version)
		}
	}
	for _, q := range []string{
		"CREATE FOREIGN DATA WRAPPER w NO HANDLER trailing",
		"CREATE SERVER s VERSION NULL FOREIGN DATA WRAPPER w trailing",
		"CREATE SERVER s TYPE '' VERSION NULL FOREIGN DATA WRAPPER w OPTIONS(seed 'value') trailing",
		"CREATE SERVER s TYPE NULL FOREIGN DATA WRAPPER w",
		"CREATE SERVER s TYPE NULL VERSION NULL FOREIGN DATA WRAPPER w",
		"CREATE SERVER s VERSION NULL TYPE '' FOREIGN DATA WRAPPER w",
		"CREATE SERVER s VERSION NULL VERSION '' FOREIGN DATA WRAPPER w",
		"CREATE SERVER s VERSION FOREIGN DATA WRAPPER w",
		"CREATE FOREIGN TABLE f(id integer) SERVER s OPTIONS(a '1') trailing",
		"DROP USER MAPPING FOR PUBLIC SERVER s CASCADE",
		"CREATE USER MAPPING FOR SESSION_USER SERVER s",
		"ALTER FOREIGN TABLE f OPTIONS(DROP a 'value')",
		"ALTER FOREIGN TABLE f RENAME CONSTRAINT old TO renamed",
	} {
		if _, err := Parse(q); err == nil {
			t.Fatalf("invalid foreign input accepted: %s", q)
		}
	}
	// New unreserved tokens must remain ordinary identifiers, and FOREIGN KEY
	// must keep using the preexisting constraint production.
	for _, q := range []string{
		"SELECT server,mapping,handler,validator,import FROM source",
		"CREATE TABLE server(handler integer,validator text)",
		"CREATE TABLE child(id integer REFERENCES parent(id),FOREIGN KEY(id) REFERENCES parent(id))",
		"ALTER TABLE child ADD COLUMN note text",
		"ALTER TABLE child ADD COLUMN IF NOT EXISTS note text",
		"ALTER TABLE child ADD COLUMN note text OPTIONS(column_name 'remote')",
		"ALTER TABLE child ADD COLUMN IF NOT EXISTS note text OPTIONS(column_name 'remote')",
		"GRANT USAGE ON FOREIGN SERVER s TO reader",
		"GRANT USAGE ON FOREIGN DATA WRAPPER w TO reader",
	} {
		if _, err := Parse(q); err != nil {
			t.Fatalf("existing/contextual form %s: %v", q, err)
		}
	}
}

func TestFDWParserForeignTableDeclaration(t *testing.T) {
	for _, q := range []string{
		`CREATE FOREIGN TABLE "é"(id integer CONSTRAINT fk REFERENCES p(id)) SERVER s`,
		`CREATE FOREIGN TABLE "é"(id integer,CONSTRAINT fk FOREIGN KEY(id) REFERENCES p(id)) SERVER s`,
		`CREATE FOREIGN TABLE "é"(id integer,CONSTRAINT ex EXCLUDE USING btree(id WITH =)) SERVER s`,
	} {
		statements, err := Parse(q)
		if err != nil {
			t.Fatal(q, err)
		}
		table := statements[0].(*ForeignDDL).Table
		var declaration Position
		for _, element := range table.Elements {
			if element.ForeignKey != nil {
				declaration = element.ForeignKey.NamedDeclarationPos
			}
			if element.Exclusion != nil {
				declaration = element.Exclusion.NamedDeclarationPos
			}
			if element.Column != nil {
				for _, constraint := range element.Column.Constraints {
					if constraint.ForeignKey != nil {
						declaration = constraint.ForeignKey.NamedDeclarationPos
					}
				}
			}
		}
		if want := len([]rune(q[:strings.Index(q, "CONSTRAINT")])) + 1; declaration.Character != want {
			t.Fatalf("declaration=%+v want character %d", declaration, want)
		}
	}
	q := `CREATE FOREIGN TABLE "é" PARTITION OF parent FOR VALUES FROM(0) TO(10) SERVER remote`
	statements, err := Parse(q)
	if err != nil {
		t.Fatal(err)
	}
	f := statements[0].(*ForeignDDL)
	if f.Table.PartitionOf == nil || f.Table.PartitionOf.Name.Parts[0].Text != "parent" || f.Table.PartitionOf.Bound.Strategy != PartitionRange || f.Server.Text != "remote" {
		t.Fatalf("lost partition declaration: %+v", f)
	}
}
