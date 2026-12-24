package reference_test

import (
	"database/sql"
	"testing"
)

const roleRollbackDeclare = "DECLARE rrb_cursor CURSOR FOR SELECT rrb_f()"

// queries makes rrb_f, the function a cursor or a parameter check runs, do c.
func (s *roleRollbackScenario) queries(c roleRollbackChange) {
	s.t.Helper()
	s.function("plpgsql", "BEGIN "+c.routine()+"; RETURN 1; END")
}

// changed checks the outcome of c in both sessions after its transaction. A
// change of rrb_b's membership also takes effect: SET ROLE follows it.
func (s *roleRollbackScenario) changed(c roleRollbackChange) {
	s.t.Helper()
	s.actorSees(c.state(), c.wantIdentity())
	s.peerSees(c.state())
	if c.name != "revoke" {
		return
	}
	for _, conn := range []*sql.Conn{s.actor, s.peer} {
		s.exec(conn, "SET SESSION AUTHORIZATION rrb_b")
		s.fails(conn, "SET ROLE rrb_a", "42501")
		s.exec(conn, "RESET SESSION AUTHORIZATION")
	}
}

// inTransaction runs commands in a transaction of the acting session, which
// alone sees c until COMMIT.
func (s *roleRollbackScenario) inTransaction(c roleRollbackChange, commands ...string) {
	s.t.Helper()
	s.exec(s.actor, "BEGIN")
	for _, q := range commands {
		s.exec(s.actor, q)
	}
	s.actorSees(c.state(), c.wantIdentity())
	s.peerSees(roleRollbackBase)
	s.exec(s.actor, "COMMIT")
}

// A role change stays when a function that a cursor runs makes it.
func TestReferenceRoleRollbackCursorKeeps(t *testing.T) {
	for _, route := range []roleRollbackRoute{
		{"fetch", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.inTransaction(c, roleRollbackDeclare, "FETCH rrb_cursor")
		}},
		{"fetch_all", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.inTransaction(c, roleRollbackDeclare, "FETCH ALL rrb_cursor")
		}},
		{"move", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.inTransaction(c, roleRollbackDeclare, "MOVE rrb_cursor")
		}},
		{"refcursor", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.exec(s.actor, "CREATE OR REPLACE FUNCTION rrb_open() RETURNS refcursor LANGUAGE plpgsql AS $f$DECLARE c refcursor := 'rrb_ref'; BEGIN OPEN c FOR SELECT rrb_f(); RETURN c; END$f$")
			s.inTransaction(c, "SELECT rrb_open()", "FETCH ALL rrb_ref")
		}},
		{"query_string", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.exec(s.actor, roleRollbackDeclare+"; FETCH rrb_cursor")
		}},
		{"query_string_move", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.exec(s.actor, roleRollbackDeclare+"; MOVE rrb_cursor")
		}},
		{"with_hold", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.exec(s.actor, "DECLARE rrb_cursor CURSOR WITH HOLD FOR SELECT rrb_f()")
			s.exec(s.actor, "FETCH rrb_cursor")
			s.exec(s.actor, "CLOSE rrb_cursor")
		}},
	} {
		t.Run(route.name, func(t *testing.T) {
			roleRollbackCases(t, func(s *roleRollbackScenario) {
				for _, c := range roleRollbackChanges {
					s.run(c.name, func() {
						s.queries(c)
						route.run(s, c)
						s.changed(c)
					})
				}
			})
		})
	}
}

// The same change goes when the savepoint, block or transaction around the
// cursor command is rolled back.
func TestReferenceRoleRollbackCursorUndone(t *testing.T) {
	const fetch = "FETCH rrb_cursor"
	roleRollbackMatrix(t, []roleRollbackRoute{
		{"savepoint", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.queries(c)
			s.exec(s.actor, "BEGIN")
			s.exec(s.actor, roleRollbackDeclare)
			s.exec(s.actor, "SAVEPOINT mark")
			s.exec(s.actor, fetch)
			s.actorSees(c.state(), c.wantIdentity())
			s.exec(s.actor, "ROLLBACK TO mark")
			s.actorSees(roleRollbackBase, roleRollbackIdentity)
			s.exec(s.actor, "COMMIT")
		}},
		{"caught", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.queries(c)
			s.exec(s.actor, "BEGIN")
			s.exec(s.actor, roleRollbackDeclare)
			s.exec(s.actor, "DO $do$DECLARE r refcursor := 'rrb_cursor'; i int; BEGIN "+roleRollbackCaught("FETCH r INTO i")+"; END$do$")
			s.actorSees(roleRollbackBase, roleRollbackIdentity)
			s.exec(s.actor, "COMMIT")
		}},
		{"rollback", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.queries(c)
			s.exec(s.actor, "BEGIN")
			s.exec(s.actor, roleRollbackDeclare)
			s.exec(s.actor, fetch)
			s.exec(s.actor, "ROLLBACK")
		}},
		{"failed_transaction", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.queries(c)
			s.exec(s.actor, "BEGIN")
			s.exec(s.actor, roleRollbackDeclare)
			s.exec(s.actor, fetch)
			s.fails(s.actor, "SELECT 1/0", "22012")
			// COMMIT of a failed transaction rolls back; lib/pq reports that.
			s.actor.ExecContext(s.p.Ctx, "COMMIT")
		}},
		{"failed_query_string", func(s *roleRollbackScenario, c roleRollbackChange) {
			s.queries(c)
			s.fails(s.actor, roleRollbackDeclare+"; "+fetch+"; SELECT 1/0", "22012")
		}},
	}, func(string) []roleRollbackChange { return roleRollbackChanges })
}

// The check of a domain runs when Bind reads a parameter of that type.
func TestReferenceRoleRollbackBind(t *testing.T) {
	roleRollbackWireCases(t, func(s *roleRollbackScenario) {
		s.queries(roleRollbackChanges[0])
		// PostgreSQL analyzes the query again as the role that the check sets.
		s.exec(s.actor, "GRANT USAGE ON SCHEMA public TO PUBLIC")
		s.exec(s.actor, "CREATE DOMAIN rrb_dom AS int CHECK (VALUE = rrb_f())")
		bind := func() {
			s.t.Helper()
			var got int
			if err := s.actor.QueryRowContext(s.p.Ctx, "SELECT 7 WHERE $1::rrb_dom IS NOT NULL", "1").Scan(&got); err != nil || got != 7 {
				s.t.Fatalf("got %d, %v; want 7", got, err)
			}
		}
		for _, c := range roleRollbackChanges {
			s.run("transaction/"+c.name, func() {
				s.queries(c)
				s.exec(s.actor, "BEGIN")
				bind()
				s.actorSees(c.state(), c.wantIdentity())
				s.peerSees(roleRollbackBase)
				s.exec(s.actor, "COMMIT")
				s.changed(c)
			})
			s.run("autocommit/"+c.name, func() {
				s.queries(c)
				bind()
				s.changed(c)
			})
			s.run("savepoint/"+c.name, func() {
				s.queries(c)
				s.exec(s.actor, "BEGIN")
				s.exec(s.actor, "SAVEPOINT mark")
				bind()
				s.exec(s.actor, "ROLLBACK TO mark")
				s.actorSees(roleRollbackBase, roleRollbackIdentity)
				s.exec(s.actor, "COMMIT")
				s.unchanged()
			})
		}
	})
}

// A role change, a table and its rows of one function stay together.
func TestReferenceRoleRollbackCursorKeepsTable(t *testing.T) {
	create := roleRollbackChanges[0]
	roleRollbackCases(t, func(s *roleRollbackScenario) {
		for _, command := range []string{"FETCH", "MOVE"} {
			s.run(command, func() {
				defer s.exec(s.actor, "DROP TABLE IF EXISTS rrb_t")
				s.function("plpgsql", "BEGIN "+create.sql+"; CREATE TABLE rrb_t(i int); INSERT INTO rrb_t VALUES(1); RETURN 1; END")
				s.inTransaction(create, roleRollbackDeclare, command+" rrb_cursor", "INSERT INTO rrb_t VALUES(2)")
				s.compare("second session", s.items(s.peer, "SELECT i::text FROM rrb_t"), []string{"1", "2"})
				s.peerSees(create.state())
			})
		}
	})
}
