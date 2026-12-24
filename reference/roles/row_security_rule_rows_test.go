package reference_test

import (
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// The generated matrix of rule actions under row security: command x rules x
// policies x target x role. Expected rows come from the model below, which
// states what PostgreSQL does: the event row of an action passes the SELECT
// policies, and for an UPDATE the UPDATE policies too, of the role that checks
// the target. A DELETE policy does not filter an action.

const (
	ruleRowsUser   = "rule_rows_user"
	ruleRowsTable  = "rule_rows_table"
	ruleRowsViews  = "rule_rows_views"
	ruleRowsBypass = "rule_rows_bypass"
)

// Bits of k: a policy with bit n lets the rows with k&n <> 0 through.
const (
	ruleRowsSelectBit = 1
	ruleRowsUpdateBit = 2
	ruleRowsDeleteBit = 4
)

type ruleRowsPolicy struct {
	command     string // SELECT, UPDATE, DELETE or ALL
	restrictive bool
	bit         int // 0: true; -1: WITH CHECK only, no USING
	to          string
}

type ruleRowsPolicies struct {
	name     string
	policies []ruleRowsPolicy
}

func ruleRowsPolicySets() []ruleRowsPolicies {
	sud := func(to string) []ruleRowsPolicy {
		return []ruleRowsPolicy{
			{command: "SELECT", bit: ruleRowsSelectBit, to: to},
			{command: "UPDATE", bit: ruleRowsUpdateBit, to: to},
			{command: "DELETE", bit: ruleRowsDeleteBit, to: to},
		}
	}
	all := func(more ...ruleRowsPolicy) []ruleRowsPolicy {
		return append([]ruleRowsPolicy{{command: "ALL"}}, more...)
	}
	return []ruleRowsPolicies{
		{"select_update_delete", sud("")},
		{"all_and_select", []ruleRowsPolicy{{command: "ALL", bit: ruleRowsUpdateBit}, {command: "SELECT", bit: ruleRowsSelectBit}}},
		{"restrictive_update", all(ruleRowsPolicy{command: "UPDATE", restrictive: true, bit: ruleRowsUpdateBit})},
		{"restrictive_delete", all(ruleRowsPolicy{command: "DELETE", restrictive: true, bit: ruleRowsDeleteBit})},
		{"restrictive_select", all(ruleRowsPolicy{command: "SELECT", restrictive: true, bit: ruleRowsSelectBit})},
		{"restrictive_all", all(ruleRowsPolicy{command: "ALL", restrictive: true, bit: ruleRowsUpdateBit})},
		{"delete_only_bits", []ruleRowsPolicy{{command: "SELECT"}, {command: "DELETE", bit: ruleRowsDeleteBit}}},
		{"update_check_only", []ruleRowsPolicy{{command: "SELECT"}, {command: "UPDATE", bit: -1}, {command: "DELETE"}}},
		{"one_role", sud(ruleRowsUser)},
		{"view_owner_role", sud(ruleRowsViews)},
	}
}

func (p ruleRowsPolicy) sql(name string) string {
	q := "CREATE POLICY " + name + " ON b"
	if p.restrictive {
		q += " AS RESTRICTIVE"
	}
	q += " FOR " + p.command
	if p.to != "" {
		q += " TO " + p.to
	}
	condition := "true"
	if p.bit > 0 {
		condition = "k & " + strconv.Itoa(p.bit) + " <> 0"
	}
	if p.bit < 0 {
		return q + " WITH CHECK (true)"
	}
	return q + " USING (" + condition + ")"
}

// using reports whether the USING conditions that command takes for role let k
// through.
func (s ruleRowsPolicies) using(command string, k int, role string) bool {
	permitted := false
	for _, p := range s.policies {
		if p.command != command && p.command != "ALL" || p.bit < 0 || p.to != "" && p.to != role {
			continue
		}
		ok := p.bit == 0 || k&p.bit != 0
		if p.restrictive {
			if !ok {
				return false
			}
		} else {
			permitted = permitted || ok
		}
	}
	return permitted
}

type ruleRowsTarget struct {
	name string
	// owner is the role that checks b behind this view; "" is the current user.
	owner string
	rows  func(k int) bool
}

var ruleRowsTargets = map[string]ruleRowsTarget{
	"b":   {name: "b", rows: func(int) bool { return true }},
	"wo":  {name: "wo", owner: ruleRowsViews, rows: func(k int) bool { return k < 7 }}, // owner rights
	"wt":  {name: "wt", owner: ruleRowsTable, rows: func(int) bool { return true }},    // table owner's rights
	"wi":  {name: "wi", rows: func(k int) bool { return k < 7 }},                       // security_invoker
	"nio": {name: "nio", owner: ruleRowsViews, rows: func(k int) bool { return k > 0 && k < 7 }},
	"noi": {name: "noi", rows: func(k int) bool { return k > 0 && k < 7 }},
}

var ruleRowsViewSQL = []string{
	"CREATE VIEW wo AS SELECT i, k FROM b WHERE k < 7",
	"ALTER VIEW wo OWNER TO " + ruleRowsViews,
	"CREATE VIEW wt AS SELECT i, k FROM b",
	"ALTER VIEW wt OWNER TO " + ruleRowsTable,
	"CREATE VIEW wi WITH (security_invoker) AS SELECT i, k FROM b WHERE k < 7",
	"ALTER VIEW wi OWNER TO " + ruleRowsViews,
	"CREATE VIEW nio WITH (security_invoker) AS SELECT k, i FROM wo WHERE k > 0",
	"ALTER VIEW nio OWNER TO " + ruleRowsTable,
	"CREATE VIEW noi AS SELECT k, i FROM wi WHERE k > 0",
	"ALTER VIEW noi OWNER TO " + ruleRowsViews,
}

type ruleRowsCommand struct {
	name, event, format string
	where               bool // the statement reads k and keeps k > 1
}

var ruleRowsCommands = []ruleRowsCommand{
	{name: "update", event: "UPDATE", format: "UPDATE %s SET i = 9"},
	{name: "update_where", event: "UPDATE", format: "UPDATE %s SET i = 9 WHERE k > 1", where: true},
	{name: "delete", event: "DELETE", format: "DELETE FROM %s"},
	{name: "delete_where", event: "DELETE", format: "DELETE FROM %s WHERE k > 1", where: true},
	{name: "insert_select", event: "INSERT", format: "INSERT INTO other SELECT k FROM %s"},
	{name: "insert_select_instead", event: "INSERT", format: "INSERT INTO routed SELECT k FROM %s"},
}

// ruleRowsState is b, lg and lu after a statement, as ruleRowsStateSQL reads it.
type ruleRowsState struct{ b, lg, lu string }

const ruleRowsStateSQL = `SELECT coalesce((SELECT string_agg(k || ':' || i, ',' ORDER BY k) FROM b), ''),
coalesce((SELECT string_agg(a::text, ',' ORDER BY a) FROM lg), ''),
coalesce((SELECT string_agg(k || ':' || n, ',' ORDER BY k) FROM lu), '')`

type ruleRowsMode struct {
	name string
	// The rules on b for both events.
	rules func(event string) []string
	// apply adds the effects of the actions on the event rows to the state and
	// returns whether the original statement still changes row k.
	apply    func(event string, rows []int, lg *[]int, lu map[int]int)
	original func(k int) bool
}

func ruleRowsModes() []ruleRowsMode {
	rule := func(n int, event, body string) string {
		return "CREATE RULE r" + strconv.Itoa(n) + event + " AS ON " + event + " TO b " + body
	}
	return []ruleRowsMode{
		{
			// Several DO ALSO rules that log distinct values into one setup.
			name: "also",
			rules: func(event string) []string {
				q := []string{
					rule(1, event, "DO ALSO INSERT INTO lg VALUES (old.k)"),
					rule(2, event, "WHERE old.k > 1 DO ALSO INSERT INTO lg VALUES (old.k + 100)"),
					rule(3, event, "DO ALSO INSERT INTO lu VALUES (old.k, 5) ON CONFLICT (k) DO UPDATE SET n = lu.n + 10"),
					rule(4, event, "DO ALSO UPDATE mid SET n = 1 WHERE mid.k = old.k"),
					rule(5, event, "DO ALSO INSERT INTO lg SELECT old.k + x.k * 10 + 1000 FROM lu x WHERE x.k = 0"),
				}
				if event == "UPDATE" {
					q = append(q, rule(6, event, "DO ALSO INSERT INTO lg VALUES (new.i * 10 + old.k + 500)"))
				}
				return q
			},
			apply: func(event string, rows []int, lg *[]int, lu map[int]int) {
				for _, k := range rows {
					*lg = append(*lg, k)
					if k > 1 {
						*lg = append(*lg, k+100)
					}
					if n, ok := lu[k]; ok {
						lu[k] = n + 10
					} else {
						lu[k] = 5
					}
					*lg = append(*lg, k+200, k+1000) // the rule of mid, and rule 5
					if event == "UPDATE" {
						*lg = append(*lg, 590+k)
					}
				}
			},
			original: func(int) bool { return true },
		},
		{
			name: "instead",
			rules: func(event string) []string {
				return []string{rule(1, event, "DO INSTEAD INSERT INTO lg VALUES (old.k)")}
			},
			apply:    func(_ string, rows []int, lg *[]int, _ map[int]int) { *lg = append(*lg, rows...) },
			original: func(int) bool { return false },
		},
		{
			name: "instead_conditional",
			rules: func(event string) []string {
				return []string{rule(1, event, "WHERE old.k > 3 DO INSTEAD INSERT INTO lg VALUES (old.k)")}
			},
			apply: func(_ string, rows []int, lg *[]int, _ map[int]int) {
				for _, k := range rows {
					if k > 3 {
						*lg = append(*lg, k)
					}
				}
			},
			original: func(k int) bool { return k <= 3 },
		},
	}
}

type ruleRowsCase struct {
	mode     ruleRowsMode
	policies ruleRowsPolicies
	forced   bool
	command  ruleRowsCommand
	target   ruleRowsTarget
	actor    string // "" is the superuser
}

// role returns the role that checks b, and whether row security spares it.
func (c ruleRowsCase) role() (role string, bypass bool) {
	role = c.target.owner
	if role == "" {
		role = c.actor
	}
	return role, role == "" || role == ruleRowsBypass || role == ruleRowsTable && !c.forced
}

// adds reports whether the case takes a path of roles, policies or rules that
// no other case takes. set is the position of its policies.
func (c ruleRowsCase) adds(set int) bool {
	role, bypass := c.role()
	if c.forced && role != ruleRowsTable {
		return false // FORCE changes the owner's rows only
	}
	if bypass && set > 2 {
		return false // no policy matters
	}
	if c.command.name == "insert_select_instead" && c.actor != ruleRowsUser {
		return false
	}
	if c.mode.name != "also" {
		return c.command.event != "INSERT" && !c.command.where && (c.actor == ruleRowsUser || c.target.name == "b")
	}
	return true
}

// expected applies the model to the initial state: b with k and i from 0 to 7,
// an empty lg, and lu rows 0 to 5.
func (c ruleRowsCase) expected() (int, ruleRowsState) {
	role, bypass := c.role()
	passes := func(command string, k int) bool { return bypass || c.policies.using(command, k, role) }
	var event []int
	b := map[int]int{}
	count := 0
	for k := range 8 {
		b[k] = k
		if !c.target.rows(k) || c.command.where && k <= 1 {
			continue
		}
		visible := passes("SELECT", k)
		if c.command.event == "INSERT" {
			if visible {
				event = append(event, k)
				count++
			}
			continue
		}
		if visible && (c.command.event != "UPDATE" || passes("UPDATE", k)) {
			event = append(event, k)
		}
		// The statement itself needs a SELECT policy only when it reads a column.
		if c.mode.original(k) && passes(c.command.event, k) && (!c.command.where || visible) {
			count++
			if c.command.event == "UPDATE" {
				b[k] = 9
			} else {
				delete(b, k)
			}
		}
	}
	lg := []int{}
	lu := map[int]int{}
	for k := range 6 {
		lu[k] = 0
	}
	if c.command.event == "INSERT" {
		for _, k := range event {
			lg = append(lg, k+300) // the rule of other or routed
		}
	} else {
		c.mode.apply(c.command.event, event, &lg, lu)
	}
	slices.Sort(lg)
	logged := make([]string, len(lg))
	for i, a := range lg {
		logged[i] = strconv.Itoa(a)
	}
	pairs := func(m map[int]int) string {
		var out []string
		for k := range 8 {
			if v, ok := m[k]; ok {
				out = append(out, strconv.Itoa(k)+":"+strconv.Itoa(v))
			}
		}
		return strings.Join(out, ",")
	}
	return count, ruleRowsState{pairs(b), strings.Join(logged, ","), pairs(lu)}
}

// ruleRowsRoles runs body on one connection of every backend with the roles of
// these tests. run runs the steps on it; a test sets prepared for all of them.
func ruleRowsRoles(t *testing.T, prepared bool, body func(t *testing.T, p *fixture.Pair, conn *sql.Conn, run func(steps ...fixture.Step))) {
	t.Helper()
	roles := []string{ruleRowsUser, ruleRowsTable, ruleRowsViews, ruleRowsBypass}
	fixture.RoleReferenceCleanup(t, roles)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			run := func(steps ...fixture.Step) {
				t.Helper()
				for _, step := range steps {
					step.Prepared = step.Prepared || prepared
					fixture.RunStep(t, p.Ctx, conn, b.Recorder, step)
				}
			}
			run(
				fixture.Exec("CREATE ROLE "+ruleRowsUser, 0), fixture.Exec("CREATE ROLE "+ruleRowsTable, 0),
				fixture.Exec("CREATE ROLE "+ruleRowsViews, 0), fixture.Exec("CREATE ROLE "+ruleRowsBypass+" BYPASSRLS", 0),
				fixture.Exec("GRANT USAGE,CREATE ON SCHEMA public TO "+strings.Join(roles, ","), 0),
			)
			body(t, p, conn, run)
		})
	}
}

func TestReferenceRowSecurityRuleRows(t *testing.T) {
	// Every view for the user; fewer for the roles that row security spares.
	actors := []struct {
		name    string
		targets []string
	}{
		{ruleRowsUser, []string{"b", "wo", "wt", "wi", "nio", "noi"}},
		{ruleRowsTable, []string{"b", "wo", "wt"}},
		{ruleRowsBypass, []string{"b", "wi"}},
		{"", []string{"b", "wt"}},
	}
	all := strings.Join([]string{ruleRowsUser, ruleRowsTable, ruleRowsViews, ruleRowsBypass}, ",")
	ruleRowsRoles(t, false, func(t *testing.T, p *fixture.Pair, conn *sql.Conn, _ func(...fixture.Step)) {
		exec := func(queries ...string) {
			t.Helper()
			for _, q := range queries {
				if _, err := conn.ExecContext(p.Ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
		}
		exec(
			"CREATE TABLE lg(a INT)", "CREATE TABLE lu(k INT PRIMARY KEY, n INT)", "CREATE TABLE mid(k INT PRIMARY KEY, n INT)",
			"CREATE TABLE other(k INT)", "CREATE TABLE routed(k INT)", "INSERT INTO lu SELECT g, 0 FROM generate_series(0,5) g",
			"INSERT INTO mid SELECT g, 0 FROM generate_series(0,7) g",
			"CREATE RULE mr AS ON UPDATE TO mid DO ALSO INSERT INTO lg VALUES (old.k + 200)",
			"CREATE RULE oth AS ON INSERT TO other DO ALSO INSERT INTO lg VALUES (new.k + 300)",
			"CREATE RULE rou AS ON INSERT TO routed DO INSTEAD INSERT INTO lg VALUES (new.k + 300)",
			"GRANT ALL ON lg,lu,mid,other,routed TO "+all,
		)
		for _, mode := range ruleRowsModes() {
			for i, policies := range ruleRowsPolicySets() {
				exec(
					"CREATE TABLE b(k INT PRIMARY KEY, i INT)", "INSERT INTO b SELECT g, g FROM generate_series(0,7) g",
					"ALTER TABLE b OWNER TO "+ruleRowsTable,
				)
				exec(ruleRowsViewSQL...)
				exec("GRANT ALL ON b,wo,wt,wi,nio,noi TO " + all)
				exec(mode.rules("UPDATE")...)
				exec(mode.rules("DELETE")...)
				exec("ALTER TABLE b ENABLE ROW LEVEL SECURITY")
				for n, policy := range policies.policies {
					exec(policy.sql("p" + strconv.Itoa(n)))
				}
				for _, forced := range []bool{false, true} {
					if forced {
						if mode.name != "also" {
							continue
						}
						exec("ALTER TABLE b FORCE ROW LEVEL SECURITY")
					}
					prepared := forced || i%2 == 1
					for _, actor := range actors {
						for _, target := range actor.targets {
							for _, command := range ruleRowsCommands {
								c := ruleRowsCase{mode, policies, forced, command, ruleRowsTargets[target], actor.name}
								if c.adds(i) {
									c.run(t, p, conn, exec, prepared)
								}
							}
						}
					}
				}
				exec("DROP TABLE b CASCADE")
				if t.Failed() {
					t.FailNow()
				}
			}
		}
	})
}

func (c ruleRowsCase) run(t *testing.T, p *fixture.Pair, conn *sql.Conn, exec func(...string), prepared bool) {
	t.Helper()
	q := strings.Replace(c.command.format, "%s", c.target.name, 1)
	count, want := c.expected()
	exec("BEGIN")
	defer exec("ROLLBACK")
	if c.actor != "" {
		exec("SET LOCAL ROLE " + c.actor)
	}
	var result sql.Result
	var err error
	if prepared {
		var statement *sql.Stmt
		if statement, err = conn.PrepareContext(p.Ctx, q); err == nil {
			result, err = statement.ExecContext(p.Ctx)
			_ = statement.Close()
		}
	} else {
		result, err = conn.ExecContext(p.Ctx, q)
	}
	label := c.mode.name + " " + c.policies.name + " forced=" + strconv.FormatBool(c.forced) + " as " + c.actor + ": " + q
	if err != nil {
		t.Errorf("%s: %v", label, err)
		return
	}
	affected, err := result.RowsAffected()
	if err != nil {
		t.Fatal(err)
	}
	exec("RESET ROLE")
	var got ruleRowsState
	if err := conn.QueryRowContext(p.Ctx, ruleRowsStateSQL).Scan(&got.b, &got.lg, &got.lu); err != nil {
		t.Fatal(err)
	}
	if got != want || int(affected) != count {
		t.Errorf("%s:\n got %d %+v\nwant %d %+v", label, affected, got, count, want)
	}
}

// The example of the issue: the action must not copy the row that no UPDATE
// policy lets through. A DELETE policy does not filter a DELETE action, and
// an upsert is refused as the event on a table with rules.
func TestReferenceRowSecurityRuleRowsExample(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run("prepared="+strconv.FormatBool(prepared), func(t *testing.T) {
			ruleRowsRoles(t, prepared, ruleRowsExample)
		})
	}
}

func ruleRowsExample(t *testing.T, _ *fixture.Pair, _ *sql.Conn, run func(steps ...fixture.Step)) {
	logged := func(values ...int64) fixture.Step {
		rows := [][]any{}
		for _, v := range values {
			rows = append(rows, []any{v})
		}
		return fixture.Select("SELECT a FROM lg ORDER BY a", []string{"a"}, []string{"INT4"}, rows)
	}
	run(
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, i INT)", 0),
		fixture.Exec("CREATE TABLE lg(a INT)", 0),
		fixture.Exec("INSERT INTO b VALUES (1,1),(4,4)", 2),
		fixture.Exec("ALTER TABLE b ENABLE ROW LEVEL SECURITY", 0),
		fixture.Exec("CREATE POLICY s ON b FOR SELECT USING (true)", 0),
		fixture.Exec("CREATE POLICY u ON b FOR UPDATE USING (k < 4)", 0),
		fixture.Exec("CREATE POLICY d ON b FOR DELETE USING (k < 4)", 0),
		fixture.Exec("CREATE RULE ru AS ON UPDATE TO b DO ALSO INSERT INTO lg VALUES (old.k)", 0),
		fixture.Exec("GRANT ALL ON b,lg TO "+ruleRowsUser, 0),
		fixture.Exec("SET ROLE "+ruleRowsUser, 0),
		fixture.Exec("UPDATE b SET i = 9", 1),
		logged(1),
		fixture.Exec("DELETE FROM lg", 1),
		fixture.Exec("RESET ROLE", 0),
		fixture.Exec("CREATE RULE rd AS ON DELETE TO b DO ALSO INSERT INTO lg VALUES (old.k)", 0),
		fixture.Exec("SET ROLE "+ruleRowsUser, 0),
		fixture.Exec("DELETE FROM b", 1),
		logged(1, 4),
		fixture.Exec("RESET ROLE", 0),
		fixture.Exec("ALTER TABLE b DISABLE ROW LEVEL SECURITY", 0),
		fixture.ImplicitError("INSERT INTO b VALUES (4,1) ON CONFLICT (k) DO UPDATE SET i = 7", fixture.Diagnostic{
			Code:    "0A000",
			Message: "INSERT with ON CONFLICT clause cannot be used with table that has INSERT or UPDATE rules",
		}),
	)
}

// The actions after an UPDATE action see its version of a row only, whatever
// the policies would let through of the one it replaced.
func TestReferenceRowSecurityRuleRowsVersions(t *testing.T) {
	ruleRowsRoles(t, false, func(t *testing.T, _ *fixture.Pair, _ *sql.Conn, run func(steps ...fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE lg(a INT)",
			"CREATE TABLE b(k INT, i INT)",
			"CREATE TABLE t(a INT)",
			"ALTER TABLE b OWNER TO " + ruleRowsTable,
			"ALTER TABLE t OWNER TO " + ruleRowsTable,
			"ALTER TABLE lg OWNER TO " + ruleRowsTable,
			"GRANT ALL ON b,t TO " + ruleRowsUser,
			"ALTER TABLE b ENABLE ROW LEVEL SECURITY",
			"ALTER TABLE b FORCE ROW LEVEL SECURITY",
			"CREATE POLICY s ON b FOR SELECT USING (true)",
			"CREATE POLICY u ON b FOR UPDATE USING (i < 50) WITH CHECK (true)",
			"CREATE POLICY n ON b FOR INSERT WITH CHECK (true)",
			"CREATE POLICY d ON b FOR DELETE USING (i < 50)",
			"CREATE RULE r AS ON DELETE TO b DO INSTEAD (UPDATE b SET i = i + 100 WHERE k = old.k; INSERT INTO lg VALUES (old.k * 1000 + old.i))",
			"CREATE RULE r2 AS ON INSERT TO t DO ALSO (UPDATE b SET i = i + 100; UPDATE b SET i = i + 1; INSERT INTO lg SELECT i FROM b)",
		} {
			run(fixture.Exec(q, 0))
		}
		logged := func(a ...int64) fixture.Step {
			rows := make([][]any, len(a))
			for i, v := range a {
				rows[i] = []any{v}
			}
			return fixture.Select("SELECT a FROM lg ORDER BY a", []string{"a"}, []string{"INT4"}, rows)
		}
		for _, c := range []struct {
			statement string
			affected  int64
			lg        []int64
		}{
			{"DELETE FROM b", 0, []int64{1101, 2102}},
			{"INSERT INTO t VALUES (1)", 1, []int64{101, 102}},
		} {
			run(fixture.Exec("BEGIN", 0), fixture.Exec("INSERT INTO b VALUES (1,1),(2,2)", 2),
				fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0), fixture.Exec(c.statement, c.affected),
				fixture.Exec("RESET ROLE", 0), logged(c.lg...), fixture.Exec("ROLLBACK", 0))
		}
	})
}
