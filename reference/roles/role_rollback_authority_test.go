package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// roleRollbackAuthorityChanges are the changes that the authority tests combine
// with object commands: of the roles, of a membership and of a setting.
var roleRollbackAuthorityChanges = roleRollbackSelect("create", "grant", "setting")

// The first temporary table of a session and CREATE EXTENSION check the role
// record they were staged under again when their statement ends. Both work next
// to role changes of the same statement or transaction.
func TestReferenceRoleRollbackMixedAuthority(t *testing.T) {
	objects := []struct{ name, sql, exists string }{
		{"temporary_table", "CREATE TEMP TABLE rrb_temp(i int)", "SELECT to_regclass('pg_temp.rrb_temp') IS NOT NULL"},
		{"extension", "CREATE EXTENSION citext", "SELECT count(*)=1 FROM pg_extension WHERE extname='citext'"},
	}
	routes := []struct {
		name                 string
		roleKept, objectKept bool
		run                  func(s *roleRollbackScenario, c *sql.Conn, change, object string)
	}{
		{"change_first", true, true, func(s *roleRollbackScenario, c *sql.Conn, change, object string) {
			s.exec(c, roleRollbackDo(change+"; "+object))
		}},
		{"object_first", true, true, func(s *roleRollbackScenario, c *sql.Conn, change, object string) {
			s.exec(c, roleRollbackDo(object+"; "+change))
		}},
		{"transaction", true, true, func(s *roleRollbackScenario, c *sql.Conn, change, object string) {
			s.exec(c, "BEGIN")
			s.exec(c, roleRollbackDo(change+"; "+object))
			s.exec(c, "COMMIT")
		}},
		{"caught", false, false, func(s *roleRollbackScenario, c *sql.Conn, change, object string) {
			s.exec(c, roleRollbackDo(roleRollbackCaught(change+"; "+object)))
		}},
		{"after_caught", false, true, func(s *roleRollbackScenario, c *sql.Conn, change, object string) {
			s.exec(c, roleRollbackDo(roleRollbackCaught(change+"; "+object)+"; "+object))
		}},
		{"failed", false, false, func(s *roleRollbackScenario, c *sql.Conn, change, object string) {
			s.fails(c, roleRollbackDo(roleRollbackFailed(change+"; "+object)), "22012")
		}},
	}
	roleRollbackCases(t, func(s *roleRollbackScenario) {
		// Every case needs a session that has no temporary schema yet.
		s.b.DB.SetMaxIdleConns(0)
		for _, object := range objects {
			for _, change := range roleRollbackAuthorityChanges {
				for _, route := range routes {
					s.run(object.name+"/"+change.name+"/"+route.name, func() {
						c, err := s.b.DB.Conn(s.p.Ctx)
						if err != nil {
							s.t.Fatal(err)
						}
						defer c.Close()
						defer s.exec(s.actor, "DROP EXTENSION IF EXISTS citext")
						route.run(s, c, change.routine(), object.sql)
						var exists bool
						if err := c.QueryRowContext(s.p.Ctx, object.exists).Scan(&exists); err != nil {
							s.t.Fatal(err)
						}
						if exists != route.objectKept {
							s.t.Errorf("%s exists: %t, want %t", object.name, exists, route.objectKept)
						}
						want := roleRollbackBase
						if route.roleKept {
							want = change.state()
						}
						s.peerSees(want)
					})
				}
			}
		}
	})
}

// A role that another session commits before the object command does not make
// the command fail.
func TestReferenceRoleRollbackPeerCommitsBeforeAuthority(t *testing.T) {
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		for _, c := range []struct{ name, sql string }{
			{"temporary_table", "CREATE TEMP TABLE rrb_temp(i int)"},
			{"extension", "CREATE EXTENSION citext"},
		} {
			s.run(c.name, func() {
				defer s.exec(s.actor, "DROP EXTENSION IF EXISTS citext; DROP TABLE IF EXISTS rrb_temp")
				join := s.gate(holder, pid).start(roleRollbackDo("CREATE ROLE rrb_new; " + roleRollbackGateRead + "; " + c.sql))
				s.promptly(s.peer, "CREATE ROLE rrb_new2")
				fixture.State(s.t, join(), "")
				s.peerSees(append([]string{
					"role rrb_new createdb=false limit=-1 login=false",
					"role rrb_new2 createdb=false limit=-1 login=false",
				}, roleRollbackBase...))
			})
		}
	})
}

// An object right that another session grants before the object command does
// not make the command fail: it changes no role.
func TestReferenceRoleRollbackPeerGrantsBeforeAuthority(t *testing.T) {
	objects := []struct{ name, sql, exists string }{
		{"temporary_table", "CREATE TEMP TABLE rrb_temp(i int)", "SELECT to_regclass('pg_temp.rrb_temp') IS NOT NULL"},
		{"extension", "CREATE EXTENSION citext", "SELECT count(*)=1 FROM pg_extension WHERE extname='citext'"},
	}
	grants := []struct{ name, sql, undo string }{
		{"object", "GRANT SELECT ON rrb_granted TO rrb_c", "REVOKE SELECT ON rrb_granted FROM rrb_c"},
		{"default", "ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO rrb_c", "ALTER DEFAULT PRIVILEGES REVOKE SELECT ON TABLES FROM rrb_c"},
	}
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		s.exec(s.actor, "CREATE TABLE rrb_granted(i int)")
		for _, object := range objects {
			for _, change := range roleRollbackAuthorityChanges {
				for _, grant := range grants {
					for _, route := range []string{"do", "transaction", "next_statement"} {
						s.run(object.name+"/"+change.name+"/"+grant.name+"/"+route, func() {
							defer s.exec(s.actor, "DROP EXTENSION IF EXISTS citext; DROP TABLE IF EXISTS rrb_temp")
							defer s.exec(s.peer, grant.undo)
							defer s.exec(s.actor, "ROLLBACK")
							if route != "do" {
								s.exec(s.actor, "BEGIN")
							}
							if route == "next_statement" {
								s.exec(s.actor, roleRollbackDo(change.routine()))
								s.promptly(s.peer, grant.sql)
								s.exec(s.actor, object.sql)
							} else {
								join := s.gate(holder, pid).start(roleRollbackDo(change.routine() + "; " + roleRollbackGateRead + "; " + object.sql))
								s.promptly(s.peer, grant.sql)
								fixture.State(s.t, join(), "")
							}
							if route != "do" {
								s.exec(s.actor, "COMMIT")
							}
							var exists bool
							if err := s.actor.QueryRowContext(s.p.Ctx, object.exists).Scan(&exists); err != nil {
								s.t.Fatal(err)
							}
							if !exists {
								s.t.Errorf("%s does not exist", object.name)
							}
							s.peerSees(change.state())
						})
					}
				}
			}
		}
	})
}

// The domain of a temporary table is checked when the statement that creates
// the table ends: another session can change it before the transaction commits,
// also when that statement changes roles.
func TestReferenceRoleRollbackPeerChangesUsedDomain(t *testing.T) {
	peers := []struct{ name, sql string }{
		{"comment", "COMMENT ON DOMAIN rrb_dom IS 'peer'"},
		{"default", "ALTER DOMAIN rrb_dom SET DEFAULT 5"},
		{"grant", "GRANT USAGE ON DOMAIN rrb_dom TO rrb_c"},
	}
	roleRollbackCases(t, func(s *roleRollbackScenario) {
		for _, change := range roleRollbackAuthorityChanges {
			for _, peer := range peers {
				s.run(change.name+"/"+peer.name, func() {
					s.exec(s.actor, "CREATE DOMAIN rrb_dom AS int")
					defer s.exec(s.peer, "DROP DOMAIN rrb_dom")
					defer s.exec(s.actor, "DROP TABLE IF EXISTS rrb_temp")
					defer s.exec(s.actor, "ROLLBACK")
					s.exec(s.actor, "BEGIN")
					s.exec(s.actor, roleRollbackDo(change.routine()+"; CREATE TEMP TABLE rrb_temp(d rrb_dom)"))
					s.promptly(s.peer, peer.sql)
					s.exec(s.actor, "COMMIT")
					var exists bool
					if err := s.actor.QueryRowContext(s.p.Ctx, "SELECT to_regclass('pg_temp.rrb_temp') IS NOT NULL").Scan(&exists); err != nil {
						s.t.Fatal(err)
					}
					if !exists {
						s.t.Error("temporary table does not exist")
					}
					s.peerSees(change.state())
				})
			}
		}
	})
}

// What another session commits after CREATE TEMP TABLE does not make the block
// fail when the block changed a role before.
func TestReferenceRoleRollbackPeerCommitsAfterTemporaryTable(t *testing.T) {
	const newRole2 = "role rrb_new2 createdb=false limit=-1 login=false"
	peers := []struct {
		name, sql, undo string
		adds            []string
	}{
		{"object_grant", "GRANT SELECT ON rrb_granted TO rrb_c", "REVOKE SELECT ON rrb_granted FROM rrb_c", nil},
		{"create_role", "CREATE ROLE rrb_new2", "", []string{newRole2}},
		{"membership", "GRANT rrb_b TO rrb_c", "", []string{"grant rrb_b to rrb_c admin=false"}},
		{"comment", "COMMENT ON ROLE rrb_c IS 'peer'", "", []string{"comment rrb_c peer"}},
	}
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		s.exec(s.actor, "CREATE TABLE rrb_granted(i int)")
		for _, change := range roleRollbackAuthorityChanges {
			for _, peer := range peers {
				for _, route := range []string{"do", "transaction"} {
					s.run(change.name+"/"+peer.name+"/"+route, func() {
						defer s.exec(s.actor, "DROP TABLE IF EXISTS rrb_temp")
						if peer.undo != "" {
							defer s.exec(s.peer, peer.undo)
						}
						defer s.exec(s.actor, "ROLLBACK")
						if route == "transaction" {
							s.exec(s.actor, "BEGIN")
						}
						join := s.gate(holder, pid).start(roleRollbackDo(change.routine() + "; CREATE TEMP TABLE rrb_temp(i int); " + roleRollbackGateRead))
						s.promptly(s.peer, peer.sql)
						fixture.State(s.t, join(), "")
						if route == "transaction" {
							s.exec(s.actor, "COMMIT")
						}
						s.exec(s.actor, "INSERT INTO rrb_temp VALUES(1)")
						s.peerSees(append(change.state(), peer.adds...))
					})
				}
			}
		}
	})
}
