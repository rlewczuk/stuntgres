package reference_test

import (
	"context"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceAlterDefaultListPartitionControls(t *testing.T) {
	roles := []string{"adl_parent_owner", "adl_child_owner"}
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
			fixture.RoleReferenceCleanup(t, roles)
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					conn, err := b.DB.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					defer func() {
						ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
						defer cancel()
						for _, name := range []string{"adl_wrapper_direct", "adl_wrapper_prepared"} {
							if _, err := conn.ExecContext(ctx, "DROP FOREIGN DATA WRAPPER IF EXISTS "+name+" CASCADE"); err != nil {
								t.Errorf("dropping foreign data wrapper %s: %v", name, err)
							}
						}
					}()
					defer conn.ExecContext(p.Ctx, "RESET SESSION AUTHORIZATION")
					run := func(s fixture.Step) {
						s.Prepared = prepared
						fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
					}

					// Multiple defaults in one list and ONLY parent-only propagation.
					run(fixture.Exec("CREATE TABLE adl_p(k INT, a INT, b INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adl_p_mid PARTITION OF adl_p FOR VALUES FROM (0) TO (20) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adl_p_a PARTITION OF adl_p_mid FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("CREATE TABLE adl_p_b PARTITION OF adl_p_mid FOR VALUES FROM (10) TO (20)", 0))
					run(fixture.Exec("ALTER TABLE adl_p ALTER COLUMN a SET DEFAULT 1, ALTER COLUMN b SET DEFAULT 2", 0))
					for _, table := range []string{"adl_p", "adl_p_mid", "adl_p_a", "adl_p_b"} {
						run(alterDefaultListAttrs(table, [][]any{{"k", false}, {"a", true}, {"b", true}}))
						run(alterDefaultListExpressions(table, [][]any{{"1"}, {"2"}}))
					}
					alterDefaultPartitionIdentity(run, []string{"adl_p", "adl_p_mid", "adl_p_a", "adl_p_b"}, 8)
					run(fixture.Select("INSERT INTO adl_p(k) VALUES (1) RETURNING a,b", []string{"a", "b"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(2)}}))
					run(fixture.Exec("ALTER TABLE ONLY adl_p ALTER COLUMN a SET DEFAULT 9, ALTER COLUMN b SET DEFAULT 8", 0))
					run(alterDefaultListExpressions("adl_p", [][]any{{"9"}, {"8"}}))
					for _, table := range []string{"adl_p_mid", "adl_p_a", "adl_p_b"} {
						run(alterDefaultListExpressions(table, [][]any{{"1"}, {"2"}}))
					}
					run(fixture.Select("INSERT INTO adl_p(k) VALUES (2) RETURNING a,b", []string{"a", "b"}, []string{"INT4", "INT4"}, [][]any{{int64(9), int64(8)}}))
					run(fixture.Select("INSERT INTO adl_p_a(k) VALUES (3) RETURNING a,b", []string{"a", "b"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(2)}}))
					run(fixture.Exec("ALTER TABLE adl_p ALTER COLUMN a DROP DEFAULT, ALTER COLUMN b DROP DEFAULT", 0))
					for _, table := range []string{"adl_p", "adl_p_mid", "adl_p_a", "adl_p_b"} {
						run(alterDefaultListAttrs(table, [][]any{{"k", false}, {"a", false}, {"b", false}}))
						run(alterDefaultListExpressions(table, nil))
					}
					run(fixture.Select("INSERT INTO adl_p(k) VALUES (4) RETURNING a,b", []string{"a", "b"}, []string{"INT4", "INT4"}, [][]any{{nil, nil}}))

					// Repeated defaults are order-sensitive and reach every member.
					run(fixture.Exec("CREATE SEQUENCE adl_rep_seq", 0))
					run(fixture.Exec("CREATE TABLE adl_rep(k INT, v INT, s INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adl_rep_mid PARTITION OF adl_rep FOR VALUES FROM (0) TO (20) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adl_rep_leaf PARTITION OF adl_rep_mid FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("ALTER TABLE adl_rep ALTER COLUMN v SET DEFAULT 7, ALTER COLUMN v SET DEFAULT 8, ALTER COLUMN s SET DEFAULT nextval('adl_rep_seq')", 0))
					repMembers := []string{"adl_rep", "adl_rep_mid", "adl_rep_leaf"}
					for _, table := range repMembers {
						run(alterDefaultListAttrs(table, [][]any{{"k", false}, {"v", true}, {"s", true}}))
						run(alterDefaultListExpressions(table, [][]any{{"8"}, {"nextval('adl_rep_seq'::regclass)"}}))
					}
					alterDefaultPartitionIdentity(run, repMembers, 6)
					alterDefaultPartitionDependencies(run, repMembers, "adl_rep_seq", 3)
					run(fixture.Select("INSERT INTO adl_rep(k) VALUES (1) RETURNING v,s", []string{"v", "s"}, []string{"INT4", "INT4"}, [][]any{{int64(8), int64(1)}}))
					run(fixture.Exec("ALTER TABLE adl_rep ALTER COLUMN v SET DEFAULT 9, ALTER COLUMN v SET DEFAULT NULL, ALTER COLUMN s SET DEFAULT nextval('adl_rep_seq')", 0))
					for _, table := range repMembers {
						run(alterDefaultListAttrs(table, [][]any{{"k", false}, {"v", false}, {"s", true}}))
						run(alterDefaultListExpressions(table, [][]any{{"nextval('adl_rep_seq'::regclass)"}}))
					}
					run(fixture.Select("INSERT INTO adl_rep(k) VALUES (2) RETURNING v,s", []string{"v", "s"}, []string{"INT4", "INT4"}, [][]any{{nil, int64(2)}}))

					// Action-list rollback restores every member's default.
					run(fixture.Exec("CREATE TABLE adl_r(k INT, v INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adl_r_leaf PARTITION OF adl_r FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("ALTER TABLE adl_r ALTER COLUMN v SET DEFAULT 5", 0))
					tx, err := conn.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					txRun := func(s fixture.Step) {
						s.Prepared = prepared
						fixture.RunStep(t, p.Ctx, tx, b.Recorder, s)
					}
					txRun(fixture.Exec("ALTER TABLE adl_r ALTER COLUMN v SET DEFAULT 7, ALTER COLUMN v SET DEFAULT 8", 0))
					if err := tx.Rollback(); err != nil {
						t.Fatal(err)
					}
					for _, table := range []string{"adl_r", "adl_r_leaf"} {
						run(alterDefaultListAttrs(table, [][]any{{"k", false}, {"v", true}}))
						run(alterDefaultListExpressions(table, [][]any{{"5"}}))
					}
					run(fixture.Select("INSERT INTO adl_r(k) VALUES (1) RETURNING v", []string{"v"}, []string{"INT4"}, [][]any{{int64(5)}}))

					// A mixed-owner descendant failure leaves all metadata and rows unchanged.
					run(fixture.Exec("CREATE USER adl_parent_owner", 0))
					run(fixture.Exec("CREATE USER adl_child_owner", 0))
					run(fixture.Exec("CREATE TABLE adl_fail(k INT, v INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adl_fail_mid PARTITION OF adl_fail FOR VALUES FROM (0) TO (10) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adl_fail_leaf PARTITION OF adl_fail_mid FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("GRANT USAGE ON SCHEMA public TO adl_parent_owner", 0))
					run(fixture.Exec("GRANT USAGE ON SCHEMA public TO adl_child_owner", 0))
					run(fixture.Exec("ALTER TABLE adl_fail OWNER TO adl_parent_owner", 0))
					run(fixture.Exec("ALTER TABLE adl_fail_mid OWNER TO adl_parent_owner", 0))
					run(fixture.Exec("ALTER TABLE adl_fail_leaf OWNER TO adl_child_owner", 0))
					run(fixture.Exec("ALTER TABLE adl_fail ALTER COLUMN v SET DEFAULT 5", 0))
					run(fixture.Exec("INSERT INTO adl_fail(k) VALUES (1)", 1))
					run(fixture.Exec("SET SESSION AUTHORIZATION adl_parent_owner", 0))
					failure := fixture.ImplicitError("ALTER TABLE adl_fail ALTER COLUMN v SET DEFAULT 9, ALTER COLUMN v SET DEFAULT 10", fixture.Diagnostic{Code: "42501", Message: "must be owner of table adl_fail_leaf"})
					failure.ErrorStage = "execute"
					run(failure)
					run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
					for _, table := range []string{"adl_fail", "adl_fail_mid", "adl_fail_leaf"} {
						run(alterDefaultListAttrs(table, [][]any{{"k", false}, {"v", true}}))
						run(alterDefaultListExpressions(table, [][]any{{"5"}}))
					}
					run(fixture.Select("SELECT k,v FROM adl_fail ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(5)}}))
					run(fixture.Select("INSERT INTO adl_fail(k) VALUES (2) RETURNING v", []string{"v"}, []string{"INT4"}, [][]any{{int64(5)}}))

					// ADD COLUMN + SET DEFAULT retains the native hierarchy boundary.
					run(fixture.Exec("CREATE TABLE adl_add(k INT, v INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adl_add_leaf PARTITION OF adl_add FOR VALUES FROM (0) TO (10)", 0))
					mixedAdd := "ALTER TABLE adl_add ADD COLUMN c INT, ALTER COLUMN v SET DEFAULT 7"
					if b.PG {
						run(fixture.Exec(mixedAdd, 0))
						for _, table := range []string{"adl_add", "adl_add_leaf"} {
							run(alterDefaultListAttrs(table, [][]any{{"k", false}, {"v", true}, {"c", false}}))
							run(alterDefaultListExpressions(table, [][]any{{"7"}}))
						}
						run(fixture.Select("INSERT INTO adl_add(k) VALUES (1) RETURNING v,c", []string{"v", "c"}, []string{"INT4", "INT4"}, [][]any{{int64(7), nil}}))
					} else {
						addFailure := fixture.ImplicitError(mixedAdd, fixture.Diagnostic{Code: "0A000", Message: "altering partition hierarchies is unsupported"})
						addFailure.ErrorStage = "execute"
						run(addFailure)
						for _, table := range []string{"adl_add", "adl_add_leaf"} {
							run(alterDefaultListAttrs(table, [][]any{{"k", false}, {"v", false}}))
							run(alterDefaultListExpressions(table, nil))
						}
					}

					// A foreign partition default keeps the separate ALTER FOREIGN TABLE boundary.
					wrapper := "adl_wrapper_direct"
					server := "adl_server_direct"
					if prepared {
						wrapper, server = "adl_wrapper_prepared", "adl_server_prepared"
					}
					run(fixture.Exec("CREATE FOREIGN DATA WRAPPER "+wrapper, 0))
					run(fixture.Exec("CREATE SERVER "+server+" FOREIGN DATA WRAPPER "+wrapper, 0))
					run(fixture.Exec("CREATE TABLE adl_fp(k INT, v INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE FOREIGN TABLE adl_fp_leaf PARTITION OF adl_fp FOR VALUES FROM (0) TO (10) SERVER "+server, 0))
					foreignDefault := "ALTER FOREIGN TABLE adl_fp_leaf ALTER COLUMN v SET DEFAULT 7"
					if b.PG {
						run(fixture.Exec(foreignDefault, 0))
						run(alterDefaultListAttrs("adl_fp_leaf", [][]any{{"k", false}, {"v", true}}))
						run(alterDefaultListExpressions("adl_fp_leaf", [][]any{{"7"}}))
					} else {
						foreignFailure := fixture.ImplicitError(foreignDefault, fixture.Diagnostic{Code: "0A000", Message: "altering partition hierarchies is unsupported"})
						foreignFailure.ErrorStage = "execute"
						run(foreignFailure)
						run(alterDefaultListAttrs("adl_fp_leaf", [][]any{{"k", false}, {"v", false}}))
						run(alterDefaultListExpressions("adl_fp_leaf", nil))
					}
				})
			}
		})
	}
}
