package reference_test

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

// roleRollbackGate holds a table lock that parks the acting session's
// statement where it reads the table.
type roleRollbackGate struct {
	s      *roleRollbackScenario
	holder fixture.Executor
	actor  int
	pid    int
	open   bool
}

const roleRollbackGateRead = "PERFORM 1 FROM rrb_gate"

func (s *roleRollbackScenario) gate(holder fixture.Executor, pid int) *roleRollbackGate {
	s.t.Helper()
	g := &roleRollbackGate{s: s, holder: holder, pid: pid, actor: fixture.LockPID(s.t, s.p.Ctx, s.actor)}
	s.exec(holder, "BEGIN")
	// Registered before the parked worker's cleanup, which only cancels it.
	s.t.Cleanup(g.release)
	s.exec(holder, "LOCK TABLE rrb_gate IN ACCESS EXCLUSIVE MODE")
	return g
}

func (g *roleRollbackGate) release() {
	if !g.open {
		g.open = true
		g.s.exec(g.holder, "ROLLBACK")
	}
}

// start runs q in the acting session until it waits at the gate.
func (g *roleRollbackGate) start(q string) (join func() error) {
	g.s.t.Helper()
	return g.startExec(func(ctx context.Context) (sql.Result, error) { return g.s.actor.ExecContext(ctx, q) })
}

func (g *roleRollbackGate) startExec(exec func(context.Context) (sql.Result, error)) (join func() error) {
	g.s.t.Helper()
	s, finished := g.s, make(chan struct{})
	wait := fixture.LockOperation(s.t, s.p.Ctx, func(ctx context.Context) (out fixture.RelationOutcome) {
		defer close(finished)
		out.Result, out.Err = exec(ctx)
		return out
	})
	fixture.RoleTransactionWait(s.t, s.p, s.b, g.actor, g.pid, finished)
	return func() error {
		s.t.Helper()
		g.release()
		return wait().Err
	}
}

// promptly runs q in c, which must not wait for the parked statement.
func (s *roleRollbackScenario) promptly(c fixture.Executor, q string) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.p.Ctx, 10*time.Second)
	defer cancel()
	if _, err := c.ExecContext(ctx, q); err != nil {
		s.t.Fatalf("%s: %v", q, err)
	}
}

// login opens a session authenticated as rrb_login and returns its work_mem.
func (s *roleRollbackScenario) login() string {
	s.t.Helper()
	var notices []fixture.Diagnostic
	pool, c, _ := fixture.NoticeReferencePool(s.t, s.p, s.b.PG, &notices, fixture.NoticeReferenceOption{AuthenticatedRole: "rrb_login"})
	var setting string
	if err := c.QueryRowContext(s.p.Ctx, "SHOW work_mem").Scan(&setting); err != nil {
		s.t.Fatal(err)
	}
	// Return the session now: its role is dropped by the next case.
	if err := c.Close(); err != nil {
		s.t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		s.t.Fatal(err)
	}
	return setting
}

func roleRollbackPeerCases(t *testing.T, body func(s *roleRollbackScenario, holder fixture.Executor, pid int)) {
	t.Helper()
	roleRollbackCases(t, func(s *roleRollbackScenario) {
		holder, err := s.b.DB.Conn(s.p.Ctx)
		if err != nil {
			s.t.Fatal(err)
		}
		s.t.Cleanup(func() { holder.Close() })
		s.exec(s.actor, "CREATE TABLE rrb_gate(i int)")
		body(s, holder, fixture.LockPID(s.t, s.p.Ctx, holder))
	})
}

func TestReferenceRoleRollbackPeerVisibility(t *testing.T) {
	const changes = "CREATE ROLE rrb_new; ALTER ROLE rrb_a CREATEDB; ALTER ROLE rrb_login NOLOGIN; ALTER ROLE rrb_login SET work_mem='7MB'; " +
		"GRANT rrb_a TO rrb_c; REVOKE rrb_a FROM rrb_b; DROP ROLE rrb_b"
	before := append([]string{"role rrb_login createdb=false limit=-1 login=true", "password rrb_login", "setting rrb_login {work_mem=6MB}"}, roleRollbackBase...)
	after := []string{
		"database owner=bootstrap limit=-1",
		"grant rrb_a to rrb_c admin=false",
		"password rrb_c",
		"password rrb_login",
		"role rrb_a createdb=true limit=-1 login=false",
		"role rrb_c createdb=false limit=-1 login=false",
		"role rrb_login createdb=false limit=-1 login=false",
		"role rrb_new createdb=false limit=-1 login=false",
		"setting rrb_login {work_mem=7MB}",
	}
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		for _, c := range []struct {
			name, body, state string
			want              []string
		}{
			{"completed", changes + "; " + roleRollbackGateRead, "", after},
			{"caught", roleRollbackCaught(changes + "; " + roleRollbackGateRead), "", before},
			{"failed", roleRollbackFailed(changes + "; " + roleRollbackGateRead), "22012", before},
		} {
			s.run(c.name, func() {
				s.exec(s.actor, "CREATE ROLE rrb_login LOGIN PASSWORD 'role-attributes-fixture'")
				s.exec(s.actor, "ALTER ROLE rrb_login SET work_mem='6MB'")
				join := s.gate(holder, pid).start(roleRollbackDo(c.body))
				s.peerSees(before)
				s.exec(s.peer, "SET SESSION AUTHORIZATION rrb_c")
				s.fails(s.peer, "SET ROLE rrb_a", "42501")
				s.exec(s.peer, "RESET SESSION AUTHORIZATION")
				if got := s.login(); got != "6MB" {
					s.t.Errorf("new login has work_mem %s, want the committed 6MB", got)
				}
				fixture.State(s.t, join(), c.state)
				s.actorSees(c.want, roleRollbackIdentity)
				s.peerSees(c.want)
			})
		}
	})
}

// A block that caught its error has given up its role locks while its
// statement still runs.
func TestReferenceRoleRollbackPeerLocksReleased(t *testing.T) {
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		s.run("caught", func() {
			join := s.gate(holder, pid).start(roleRollbackDo(
				roleRollbackCaught("CREATE ROLE rrb_new; ALTER ROLE rrb_b CONNECTION LIMIT 7") + "; " + roleRollbackGateRead))
			s.promptly(s.peer, "ALTER ROLE rrb_b CREATEDB LOGIN CONNECTION LIMIT 9")
			s.promptly(s.peer, "CREATE ROLE rrb_new CREATEDB")
			fixture.State(s.t, join(), "")
			want := roleRollbackChange{drops: []string{"role rrb_b createdb=false limit=-1 login=false"},
				adds: []string{"role rrb_b createdb=true limit=9 login=true", "role rrb_new createdb=true limit=-1 login=false"}}.state()
			s.actorSees(want, roleRollbackIdentity)
			s.peerSees(want)
		})
	})
}

// A second CREATE ROLE of an uncommitted name waits for its outcome.
func TestReferenceRoleRollbackPeerSameName(t *testing.T) {
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		for _, c := range []struct{ name, body, state, peerState, role string }{
			{"completed", "CREATE ROLE rrb_new; " + roleRollbackGateRead, "", "23505", "role rrb_new createdb=false limit=-1 login=false"},
			{"caught", roleRollbackCaught("CREATE ROLE rrb_new; " + roleRollbackGateRead), "", "", "role rrb_new createdb=true limit=-1 login=false"},
			{"failed", roleRollbackFailed("CREATE ROLE rrb_new; " + roleRollbackGateRead), "22012", "", "role rrb_new createdb=true limit=-1 login=false"},
		} {
			s.run(c.name, func() {
				peer := fixture.LockPID(s.t, s.p.Ctx, s.peer)
				g := s.gate(holder, pid)
				join, finished := g.start(roleRollbackDo(c.body)), make(chan struct{})
				waitPeer := fixture.LockOperation(s.t, s.p.Ctx, func(ctx context.Context) (out fixture.RelationOutcome) {
					defer close(finished)
					out.Result, out.Err = s.peer.ExecContext(ctx, "CREATE ROLE rrb_new CREATEDB")
					return out
				})
				fixture.RoleTransactionWait(s.t, s.p, s.b, peer, g.actor, finished)
				fixture.State(s.t, join(), c.state)
				fixture.State(s.t, waitPeer().Err, c.peerState)
				s.peerSees(append([]string{c.role}, roleRollbackBase...))
			})
		}
	})
}

// Roles that others commit while the statement runs stay, and its later
// commands can use them.
func TestReferenceRoleRollbackPeerCommits(t *testing.T) {
	const body = "CREATE ROLE rrb_new; GRANT rrb_a TO rrb_c; " + roleRollbackGateRead + "; GRANT rrb_new2 TO rrb_new; ALTER ROLE rrb_new CREATEDB"
	peers := roleRollbackChange{drops: []string{"setting rrb_b {work_mem=3MB}"},
		adds: []string{"role rrb_new2 createdb=false limit=-1 login=true", "setting rrb_b {work_mem=5MB}"}}
	both := peers
	both.adds = append([]string{"role rrb_new createdb=true limit=-1 login=false", "grant rrb_new2 to rrb_new admin=false", "grant rrb_a to rrb_c admin=false"}, peers.adds...)
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		for _, c := range []struct {
			name, body, state string
			want              []string
		}{
			{"completed", body, "", both.state()},
			{"caught", roleRollbackCaught(body), "", peers.state()},
			{"failed", roleRollbackFailed(body), "22012", peers.state()},
		} {
			s.run(c.name, func() {
				join := s.gate(holder, pid).start(roleRollbackDo(c.body))
				s.promptly(s.peer, "CREATE ROLE rrb_new2 LOGIN")
				s.promptly(s.peer, "ALTER ROLE rrb_b SET work_mem='5MB'")
				fixture.State(s.t, join(), c.state)
				s.actorSees(c.want, roleRollbackIdentity)
				s.peerSees(c.want)
			})
		}
		// The waiting command itself is bound before the other session commits.
		settings := peers.adds[1]
		s.run("prepared", func() {
			stmt, err := s.actor.PrepareContext(s.p.Ctx, "UPDATE rrb_gate SET i=1")
			if err != nil {
				s.t.Fatal(err)
			}
			defer stmt.Close()
			s.exec(s.actor, "BEGIN")
			s.exec(s.actor, "CREATE ROLE rrb_new")
			join := s.gate(holder, pid).startExec(func(ctx context.Context) (sql.Result, error) { return stmt.ExecContext(ctx) })
			s.promptly(s.peer, "ALTER ROLE rrb_b SET work_mem='5MB'")
			fixture.State(s.t, join(), "")
			s.exec(s.actor, "COMMIT")
			s.peerSees(append(roleRollbackChange{drops: peers.drops, adds: []string{settings}}.state(), "role rrb_new createdb=false limit=-1 login=false"))
		})
		s.run("object_grant", func() {
			join := s.gate(holder, pid).start(roleRollbackDo("GRANT rrb_a TO rrb_c; GRANT SELECT ON rrb_gate TO CURRENT_USER"))
			s.promptly(s.peer, "ALTER ROLE rrb_b SET work_mem='5MB'")
			fixture.State(s.t, join(), "")
			s.peerSees(append(roleRollbackChange{drops: peers.drops, adds: []string{settings}}.state(), "grant rrb_a to rrb_c admin=false"))
		})
	})
}

// roleRollbackSameRole is a command on rrb_b, with the items it rewrites.
type roleRollbackSameRole struct{ name, sql, from, to string }

func (c roleRollbackSameRole) apply(state []string) []string {
	state = slices.Clone(state)
	for i := range state {
		state[i] = strings.ReplaceAll(state[i], c.from, c.to)
	}
	return state
}

const roleRollbackPeerComment = "COMMENT ON ROLE rrb_b IS 'peer'"

func roleRollbackCommentAs(text string) roleRollbackSameRole {
	return roleRollbackSameRole{"comment", "COMMENT ON ROLE rrb_b IS '" + text + "'", "comment rrb_b original", "comment rrb_b " + text}
}

// The comment and the attributes of one role are independent: a session that
// changes one does not wait for, undo or fail on the other's commit.
func TestReferenceRoleRollbackPeerCommitsSameRole(t *testing.T) {
	const next, last = "GRANT rrb_a TO rrb_c", "CREATE ROLE rrb_new"
	const nextItem, lastItem = "grant rrb_a to rrb_c admin=false", "role rrb_new createdb=false limit=-1 login=false"
	changes := []roleRollbackSameRole{
		{"createdb", "ALTER ROLE rrb_b CREATEDB", "role rrb_b createdb=false", "role rrb_b createdb=true"},
		{"limit", "ALTER ROLE rrb_b CONNECTION LIMIT 7", "role rrb_b createdb=false limit=-1", "role rrb_b createdb=false limit=7"},
		{"login", "ALTER ROLE rrb_b LOGIN", "role rrb_b createdb=false limit=-1 login=false", "role rrb_b createdb=false limit=-1 login=true"},
		{"rename", "ALTER ROLE rrb_b RENAME TO rrb_renamed", "rrb_b", "rrb_renamed"},
	}
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		for _, change := range changes {
			for _, commentFirst := range []bool{false, true} {
				first, second, order := change, roleRollbackCommentAs("peer"), change.name+"_then_comment"
				if commentFirst {
					first, second, order = roleRollbackCommentAs("changed"), change, "comment_then_"+change.name
				}
				peer := second.apply(roleRollbackBase)
				// The comment item names the role, so it is rewritten before a rename.
				both := first.apply(second.apply(roleRollbackBase))
				if commentFirst {
					both = second.apply(first.apply(roleRollbackBase))
				}
				work := first.sql + "; " + roleRollbackGateRead + "; " + next
				for _, c := range []struct {
					name, body, state string
					transaction       bool
					want              []string
				}{
					{"completed", work, "", false, append(slices.Clone(both), nextItem)},
					{"transaction", work, "", true, append(slices.Clone(both), nextItem)},
					{"caught", roleRollbackCaught(work) + "; " + last, "", false, append(slices.Clone(peer), lastItem)},
					{"failed", roleRollbackFailed(work), "22012", false, peer},
				} {
					s.run(order+"/"+c.name, func() {
						if c.transaction {
							s.exec(s.actor, "BEGIN")
						}
						join := s.gate(holder, pid).start(roleRollbackDo(c.body))
						s.peerSees(roleRollbackBase)
						s.promptly(s.peer, second.sql)
						s.peerSees(peer)
						fixture.State(s.t, join(), c.state)
						if c.transaction {
							s.exec(s.actor, "COMMIT")
						}
						s.actorSees(c.want, roleRollbackIdentity)
						s.peerSees(c.want)
					})
				}
			}
		}
	})
}

// COMMENT locks the role: a second comment and DROP ROLE wait for it, and it
// waits for them.
func TestReferenceRoleRollbackPeerCommentWaits(t *testing.T) {
	const comment, drop = "COMMENT ON ROLE rrb_b IS 'changed'", "DROP ROLE rrb_b"
	var dropped []string
	for _, c := range roleRollbackChanges {
		if c.name == "drop" {
			dropped = c.state()
		}
	}
	peerComment := roleRollbackCommentAs("peer").apply(roleRollbackBase)
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, holder fixture.Executor, pid int) {
		peer, actor := fixture.LockPID(s.t, s.p.Ctx, s.peer), fixture.LockPID(s.t, s.p.Ctx, s.actor)
		start := func(c *sql.Conn, q string, waiter, blocker int) func() fixture.RelationOutcome {
			finished := make(chan struct{})
			wait := fixture.LockOperation(s.t, s.p.Ctx, func(ctx context.Context) (out fixture.RelationOutcome) {
				defer close(finished)
				out.Result, out.Err = c.ExecContext(ctx, q)
				return out
			})
			fixture.RoleTransactionWait(s.t, s.p, s.b, waiter, blocker, finished)
			return wait
		}
		for _, c := range []struct {
			name, first, second string
			completedState      string   // of the second command after the first one commits
			completed, undone   []string // after the first command commits or is rolled back
		}{
			{"comment_comment", comment, roleRollbackPeerComment, "", peerComment, peerComment},
			{"comment_drop", comment, drop, "", dropped, dropped},
			{"drop_comment", drop, roleRollbackPeerComment, "42704", dropped, peerComment},
		} {
			work := c.first + "; " + roleRollbackGateRead
			for _, end := range []struct {
				name, body, state, peerState string
				want                         []string
			}{
				{"completed", work, "", c.completedState, c.completed},
				{"caught", roleRollbackCaught(work), "", "", c.undone},
				{"failed", roleRollbackFailed(work), "22012", "", c.undone},
			} {
				s.run(c.name+"/"+end.name, func() {
					join := s.gate(holder, pid).start(roleRollbackDo(end.body))
					waitPeer := start(s.peer, c.second, peer, actor)
					fixture.State(s.t, join(), end.state)
					fixture.State(s.t, waitPeer().Err, end.peerState)
					s.actorSees(end.want, roleRollbackIdentity)
					s.peerSees(end.want)
				})
			}
		}
		// The waiting statement already has uncommitted role changes when the
		// other session's comment commits.
		const created = "role rrb_new createdb=false limit=-1 login=false"
		for _, c := range []struct {
			name, sql string
			want      []string
		}{
			{"comment", comment, append(roleRollbackCommentAs("changed").apply(roleRollbackBase), created)},
			{"drop", drop, append(slices.Clone(dropped), created)},
		} {
			s.run("after_other_change/"+c.name, func() {
				s.exec(s.peer, "BEGIN")
				s.exec(s.peer, roleRollbackPeerComment)
				wait := start(s.actor, roleRollbackDo("CREATE ROLE rrb_new; "+c.sql), actor, peer)
				s.exec(s.peer, "COMMIT")
				fixture.State(s.t, wait().Err, "")
				s.actorSees(c.want, roleRollbackIdentity)
				s.peerSees(c.want)
			})
		}
	})
}

// COMMENT gives up the lock of the role its name denoted before the wait when
// the name denotes another role after it. The locks the transaction took before
// stay, also the one on that role.
func TestReferenceRoleRollbackPeerCommentMovedName(t *testing.T) {
	roleRollbackPeerCases(t, func(s *roleRollbackScenario, _ fixture.Executor, _ int) {
		s.run("renamed", func() {
			defer s.exec(s.actor, "DROP SCHEMA IF EXISTS rrb_s")
			defer s.exec(s.actor, "ROLLBACK")
			s.exec(s.actor, "BEGIN")
			s.exec(s.actor, "COMMENT ON ROLE rrb_a IS 'kept'")
			// A lock on rrb_b itself, which DROP ROLE waits for.
			s.exec(s.actor, "CREATE SCHEMA rrb_s AUTHORIZATION rrb_b")
			s.exec(s.peer, "BEGIN")
			for _, q := range []string{
				roleRollbackPeerComment, "ALTER ROLE rrb_b RENAME TO rrb_renamed", "ALTER ROLE rrb_c RENAME TO rrb_b",
			} {
				s.exec(s.peer, q)
			}
			// The actor's connection is busy while its COMMENT waits.
			waiter, holder := fixture.LockPID(s.t, s.p.Ctx, s.actor), fixture.LockPID(s.t, s.p.Ctx, s.peer)
			finished := make(chan struct{})
			wait := fixture.LockOperation(s.t, s.p.Ctx, func(ctx context.Context) (out fixture.RelationOutcome) {
				defer close(finished)
				out.Result, out.Err = s.actor.ExecContext(ctx, "COMMENT ON ROLE rrb_b IS 'moved'")
				return out
			})
			fixture.RoleTransactionWait(s.t, s.p, s.b, waiter, holder, finished)
			s.exec(s.peer, "COMMIT")
			fixture.State(s.t, wait().Err, "")
			s.promptly(s.peer, "COMMENT ON ROLE rrb_renamed IS 'free'")
			s.exec(s.peer, "SET lock_timeout='100ms'")
			s.fails(s.peer, "COMMENT ON ROLE rrb_b IS 'blocked'", "55P03")
			s.fails(s.peer, "COMMENT ON ROLE rrb_a IS 'blocked'", "55P03")
			s.fails(s.peer, "DROP ROLE rrb_renamed", "55P03")
			s.exec(s.peer, "RESET lock_timeout")
			s.exec(s.actor, "COMMIT")
			want := []string{
				"comment rrb_a kept",
				"comment rrb_b moved",
				"comment rrb_renamed free",
				"database owner=bootstrap limit=-1",
				"grant rrb_a to rrb_renamed admin=false",
				"password rrb_b",
				"role rrb_a createdb=false limit=-1 login=false",
				"role rrb_b createdb=false limit=-1 login=false",
				"role rrb_renamed createdb=false limit=-1 login=false",
				"setting rrb_renamed {work_mem=3MB}",
			}
			s.actorSees(want, roleRollbackIdentity)
			s.peerSees(want)
		})
	})
}
