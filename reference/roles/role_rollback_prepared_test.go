package reference_test

import (
	"slices"
	"testing"
)

// A retained literal keeps its object when another session commits a role
// change, also when the object is dropped or replaced afterwards: the waiting
// transaction's own role changes are rebased, not its catalog.
func TestReferenceRoleRollbackPeerCommitsRetainedLiterals(t *testing.T) {
	type literal struct {
		name, create, sql, drop string
		// kept names the routes whose literal survives the drop. The others
		// resolve it again after any drop, with or without a role commit.
		kept []string
	}
	both, prepared := []string{"prepared", "function"}, []string{"prepared"}
	literals := []literal{
		{"regconfig", "CREATE TEXT SEARCH CONFIGURATION rrb_s.x (COPY=pg_catalog.simple)", "'rrb_s.x'::regconfig", "DROP TEXT SEARCH CONFIGURATION rrb_s.x", prepared},
		{"regdictionary", "CREATE TEXT SEARCH DICTIONARY rrb_s.x (TEMPLATE=pg_catalog.simple)", "'rrb_s.x'::regdictionary", "DROP TEXT SEARCH DICTIONARY rrb_s.x", prepared},
		{"regtype", "CREATE TYPE rrb_s.x AS ENUM ('a')", "'rrb_s.x'::regtype", "DROP TYPE rrb_s.x", both},
		{"regprocedure", "CREATE FUNCTION rrb_s.x() RETURNS int LANGUAGE sql AS 'SELECT 1'", "'rrb_s.x()'::regprocedure", "DROP FUNCTION rrb_s.x()", both},
		{"regrole", "CREATE ROLE rrb_renamed", "'rrb_renamed'::regrole", "DROP ROLE rrb_renamed", both},
		{"regclass", "CREATE TABLE rrb_s.x(i int)", "'rrb_s.x'::regclass", "", nil},
		{"regclass_sequence", "CREATE SEQUENCE rrb_s.x", "'rrb_s.x'::regclass", "", nil},
	}
	const roleCommit = "ALTER ROLE rrb_b SET work_mem='5MB'"
	roleRollbackCases(t, func(s *roleRollbackScenario) {
		for _, l := range literals {
			for _, route := range both {
				actions := []struct {
					name string
					sql  []string
				}{{"unchanged", nil}}
				if slices.Contains(l.kept, route) {
					actions = append(actions, struct {
						name string
						sql  []string
					}{"dropped", []string{l.drop}}, struct {
						name string
						sql  []string
					}{"replaced", []string{l.drop, l.create}})
				}
				for _, action := range actions {
					for _, commitFirst := range []bool{true, false} {
						order := "commit_after_first_run"
						if commitFirst {
							order = "commit_before_first_run"
						}
						s.run(l.name+"/"+route+"/"+action.name+"/"+order, func() {
							s.exec(s.actor, "DROP SCHEMA IF EXISTS rrb_s CASCADE")
							s.exec(s.actor, "CREATE SCHEMA rrb_s")
							s.exec(s.actor, l.create)
							query := "SELECT " + l.sql + "::oid::bigint"
							if route == "function" {
								s.exec(s.actor, "DROP FUNCTION IF EXISTS rrb_retained()")
								s.exec(s.actor, "CREATE FUNCTION rrb_retained() RETURNS bigint LANGUAGE plpgsql AS $f$BEGIN RETURN "+l.sql+"::oid::bigint; END$f$")
								query = "SELECT rrb_retained()"
							}
							s.exec(s.actor, "BEGIN")
							s.exec(s.actor, "CREATE ROLE rrb_new")
							if commitFirst {
								s.promptly(s.peer, roleCommit)
							}
							stmt, err := s.actor.PrepareContext(s.p.Ctx, query)
							if err != nil {
								s.t.Fatal(err)
							}
							defer stmt.Close()
							run := func() (oid int64) {
								s.t.Helper()
								if err := stmt.QueryRowContext(s.p.Ctx).Scan(&oid); err != nil {
									s.t.Fatal(err)
								}
								return oid
							}
							first := run()
							if !commitFirst {
								s.promptly(s.peer, roleCommit)
							}
							for _, q := range action.sql {
								s.promptly(s.peer, q)
							}
							if second := run(); second != first {
								s.t.Errorf("second run returned %d, want the object %d of the first", second, first)
							}
							s.exec(s.actor, "COMMIT")
						})
					}
				}
			}
		}
	})
}
