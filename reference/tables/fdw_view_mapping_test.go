package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// A foreign table uses the user mapping of the role that checks it: the
// current user directly, behind an owner-rights view its owner, behind a
// security_invoker view the current user, also inside a rule action, a policy
// or another view. A rule action itself uses the rule's owner.

const (
	fdwMappingUser = "fdw_reader" // runs every statement
	fdwMappingRule = "fdw_owner"  // owns the tables and their rules
	fdwMappingView = "fdw_other"  // owns the views
)

type fdwMappingSource struct {
	name string
	// The role in a statement of the user, and in a rule action. "" is the
	// role that runs the command itself: the user or the rule's owner.
	role string
}

func (s fdwMappingSource) in(command string) string {
	if s.role != "" {
		return s.role
	}
	return command
}

// Each view kind over the foreign table and over a table with a foreign partition.
var fdwMappingSources = []fdwMappingSource{
	{"fdw_data", ""},
	{"fi", fdwMappingUser}, // security_invoker
	{"fo", fdwMappingView}, // owner rights
	{"fio", fdwMappingView},
	{"foi", fdwMappingUser},
	{"fp", ""},
	{"fpi", fdwMappingUser},
	{"fpo", fdwMappingView},
}

type fdwMappingCase struct {
	setup     string // rule or policy, created before the case and replaced by the next
	statement string
	affected  int64
	role      string
	logged    int64 // rows in lg afterwards
}

func fdwMappingReadCases() []fdwMappingCase {
	var cases []fdwMappingCase
	for _, s := range fdwMappingSources {
		from := func(format string) string { return strings.ReplaceAll(format, "%s", s.name) }
		user, rule := s.in(fdwMappingUser), s.in(fdwMappingRule)
		// The policy of pt is checked by the owner of its view pv.
		policy := s.in(fdwMappingView)
		cases = append(
			cases,
			fdwMappingCase{"", from("INSERT INTO lg SELECT id FROM %s"), 3, user, 3},
			fdwMappingCase{"", from("INSERT INTO lg SELECT 1 WHERE 3 = (SELECT count(*) FROM %s)"), 1, user, 1},
			fdwMappingCase{"", from("UPDATE u SET a = x.id FROM %s x WHERE x.id = u.a"), 2, user, 0},
			// The statement's own sources, on tables whose rules replace it.
			fdwMappingCase{"", from("INSERT INTO ti SELECT id FROM %s"), 3, user, 3},
			fdwMappingCase{"", from("UPDATE ti SET a = x.id FROM %s x WHERE x.id = ti.a"), 0, user, 2},
			fdwMappingCase{"", from("DELETE FROM ti USING %s x WHERE x.id = ti.a"), 0, user, 2},
			// The sources of an action, of its subquery and of its condition.
			fdwMappingCase{from("CREATE OR REPLACE RULE r AS ON INSERT TO t DO ALSO INSERT INTO lg SELECT id FROM %s"), "INSERT INTO t VALUES (1)", 1, rule, 3},
			fdwMappingCase{from("CREATE OR REPLACE RULE r AS ON INSERT TO t WHERE new.a IN (SELECT id FROM %s) DO ALSO INSERT INTO lg VALUES (new.a)"), "INSERT INTO t VALUES (1)", 1, rule, 1},
			fdwMappingCase{from("CREATE OR REPLACE RULE r AS ON INSERT TO t DO ALSO INSERT INTO lg WITH c AS (SELECT id FROM %s) SELECT id FROM c"), "INSERT INTO t VALUES (1)", 1, rule, 3},
			fdwMappingCase{from("ALTER POLICY p ON pt USING (a IN (SELECT id FROM %s))"), "INSERT INTO lg SELECT a FROM pv", 2, policy, 2},
		)
	}
	return cases
}

func fdwMappingWriteCases() []fdwMappingCase {
	var cases []fdwMappingCase
	for _, s := range fdwMappingSources {
		for _, w := range []struct {
			statement string
			affected  int64
		}{
			{"INSERT INTO %s VALUES (9,'nine',true)", 1},
			{"UPDATE %s SET label = 'one' WHERE id = 1", 1},
			{"DELETE FROM %s WHERE id = 99", 0},
		} {
			// Of the writes that reach a foreign partition through its parent,
			// stuntgres supports a direct INSERT only.
			if strings.HasPrefix(s.name, "fp") && (s.name != "fp" || !strings.HasPrefix(w.statement, "INSERT")) {
				continue
			}
			q := strings.ReplaceAll(w.statement, "%s", s.name)
			cases = append(
				cases,
				fdwMappingCase{"", q, w.affected, s.in(fdwMappingUser), 0},
				fdwMappingCase{"CREATE OR REPLACE RULE r AS ON INSERT TO t DO ALSO " + q, "INSERT INTO t VALUES (1)", 1, s.in(fdwMappingRule), 0},
			)
		}
	}
	return cases
}

func fdwMappingSetup(run func(fixture.Step)) {
	for _, role := range []string{fdwMappingUser, fdwMappingRule, fdwMappingView} {
		run(fixture.Exec("CREATE ROLE "+role, 0))
	}
	all := strings.Join([]string{fdwMappingUser, fdwMappingRule, fdwMappingView}, ",")
	for _, q := range []string{
		"GRANT USAGE,CREATE ON SCHEMA public TO " + all,
		"CREATE TABLE fp(id integer,label text,flag boolean) PARTITION BY RANGE (id)",
		"CREATE FOREIGN TABLE fp1 PARTITION OF fp FOR VALUES FROM (0) TO (100) SERVER fdw_live OPTIONS(schema_name 'fdw_source',table_name 'data')",
		"CREATE VIEW fi WITH (security_invoker) AS SELECT id,label,flag FROM fdw_data",
		"CREATE VIEW fo AS SELECT id,label,flag FROM fdw_data",
		"CREATE VIEW fio WITH (security_invoker) AS SELECT id,label,flag FROM fo",
		"CREATE VIEW foi AS SELECT id,label,flag FROM fi",
		"CREATE VIEW fpi WITH (security_invoker) AS SELECT id,label,flag FROM fp",
		"CREATE VIEW fpo AS SELECT id,label,flag FROM fp",
		"CREATE TABLE lg(a integer)",
		"CREATE TABLE u(a integer)",
		"CREATE TABLE t(a integer)",
		"CREATE TABLE ti(a integer)",
		"CREATE TABLE pt(a integer)",
		"DO $$ BEGIN INSERT INTO u VALUES (1),(2); INSERT INTO ti VALUES (1),(2); INSERT INTO pt VALUES (1),(2); END $$",
		"CREATE VIEW pv AS SELECT a FROM pt",
		"CREATE RULE ri AS ON INSERT TO ti DO INSTEAD INSERT INTO lg VALUES (new.a)",
		"CREATE RULE ru AS ON UPDATE TO ti DO INSTEAD INSERT INTO lg VALUES (new.a)",
		"CREATE RULE rd AS ON DELETE TO ti DO INSTEAD INSERT INTO lg VALUES (old.a)",
		"ALTER TABLE pt ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY p ON pt USING (true)",
		"GRANT ALL ON fdw_data,fp,fi,fo,fio,foi,fpi,fpo,lg,u,t,ti,pt,pv TO " + all,
	} {
		run(fixture.Exec(q, 0))
	}
	for _, name := range []string{"t", "ti", "pt"} {
		run(fixture.Exec("ALTER TABLE "+name+" OWNER TO "+fdwMappingRule, 0))
	}
	for _, name := range []string{"fi", "fo", "fio", "foi", "fpi", "fpo", "pv"} {
		run(fixture.Exec("ALTER VIEW "+name+" OWNER TO "+fdwMappingView, 0))
	}
}

// fdwMappingCases runs every case as the user, with a user mapping for one of
// the three roles at a time: only the cases of that role reach the server.
func fdwMappingCases(t *testing.T, writes bool, cases []fdwMappingCase) {
	scenario := fdwScenario
	if writes {
		scenario = fdwWriteScenario
	}
	scenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, _ *sql.Conn, r *fdwSQLReader, run func(fixture.Step)) {
		fdwLive(t, p, b, r, run)
		fdwMappingSetup(run)
		options := "user 'postgres'"
		if b.PG {
			options = "user 'stuntgres',password 'stuntgres',password_required 'false'"
		}
		for _, mapped := range []string{fdwMappingUser, fdwMappingRule, fdwMappingView} {
			run(fixture.Exec("CREATE USER MAPPING FOR "+mapped+" SERVER fdw_live OPTIONS("+options+")", 0))
			for i, c := range cases {
				fdwMappingRun(t, b, r, run, c, mapped, i%2 == 1)
			}
			run(fixture.Exec("DROP USER MAPPING FOR "+mapped+" SERVER fdw_live", 0))
		}
	})
}

func fdwMappingRun(t *testing.T, b fixture.Backend, r *fdwSQLReader, run func(fixture.Step), c fdwMappingCase, mapped string, prepared bool) {
	t.Helper()
	defer func() {
		if t.Failed() {
			t.Logf("mapping for %s, setup %q, statement %q", mapped, c.setup, c.statement)
		}
	}()
	if c.setup != "" {
		run(fixture.Exec(c.setup, 0))
	}
	step := fixture.Exec(c.statement, c.affected)
	if c.role != mapped {
		step = fixture.ErrorDiagnostic(c.statement, fdwDiagnostic("42704", `user mapping not found for user "`+c.role+`", server "fdw_live"`))
	}
	step.Prepared = prepared
	before := r.snapshot()
	run(fixture.Exec("BEGIN", 0))
	run(fixture.Exec("SET LOCAL ROLE "+fdwMappingUser, 0))
	run(step)
	if c.role == mapped {
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Select("SELECT count(*) FROM lg", []string{"count"}, []string{"INT8"}, [][]any{{c.logged}}))
	} else if !b.PG && r.snapshot() != before {
		t.Error("a missing mapping entered the provider")
	}
	run(fixture.Exec("ROLLBACK", 0))
}

func TestReferenceFDWViewMappingReads(t *testing.T) {
	fdwMappingCases(t, false, fdwMappingReadCases())
}

func TestReferenceFDWViewMappingWrites(t *testing.T) {
	fdwMappingCases(t, true, fdwMappingWriteCases())
}
