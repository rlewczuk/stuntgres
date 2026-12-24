package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// viewColumnGrant grants role every column right on relation but missing.
func viewColumnGrant(relation, role, missing string, columns ...string) []string {
	var granted []string
	for _, privilege := range []string{"SELECT", "INSERT", "UPDATE"} {
		for _, column := range columns {
			if right := privilege + "(" + column + ")"; right != missing {
				granted = append(granted, right)
			}
		}
	}
	return []string{"GRANT " + strings.Join(granted, ",") + " ON " + relation + " TO " + role}
}

// Every role holds all column rights but one, so that a check of a view's
// column number as its table's finds the wrong right missing or present.
func TestReferenceViewColumnsRights(t *testing.T) {
	const user, owner = "view_column_user", "view_column_owner"
	fixture.RoleReferenceCleanup(t, []string{user, owner})
	p := fixture.NewScenario(t)
	base := []string{"k", "i", "u"}
	views := []struct {
		name    string
		columns []string // The key, i and u columns.
		holders [][2]string
	}{
		{"w", []string{"kk", "ii", "uu"}, [][2]string{{"w", user}, {"b", owner}}},
		{"wi", []string{"kk", "ii", "uu"}, [][2]string{{"wi", user}, {"b", user}}},
		{"n", []string{"k3", "i3", "u3"}, [][2]string{{"n", user}, {"b", owner}}},
		{"ni", []string{"k3", "i3", "u3"}, [][2]string{{"ni", user}, {"wi", user}, {"b", user}}},
	}
	statements := []string{
		"INSERT INTO %[1]s(%[3]s,%[2]s) VALUES (0,1) ON CONFLICT (%[2]s) DO UPDATE SET %[3]s = 1",
		"INSERT INTO %[1]s(%[3]s,%[2]s) VALUES (0,1) ON CONFLICT (%[2]s) DO UPDATE SET %[4]s = excluded.%[3]s",
		"INSERT INTO %[1]s(%[3]s,%[2]s) VALUES (0,1) ON CONFLICT (%[2]s) DO UPDATE SET %[3]s = 1 WHERE %[1]s.%[4]s > 0",
		"INSERT INTO %[1]s(%[3]s) VALUES (3)",
		"UPDATE %[1]s SET %[3]s = 1",
		"UPDATE %[1]s SET %[3]s = %[4]s WHERE %[2]s = 1",
	}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			exec := func(query string) error {
				t.Helper()
				_, err := conn.ExecContext(p.Ctx, query)
				return err
			}
			admin := func(queries ...string) {
				t.Helper()
				for _, query := range queries {
					if err := exec(query); err != nil {
						t.Fatalf("%s: %v", query, err)
					}
				}
			}
			admin("CREATE ROLE "+user, "CREATE ROLE "+owner,
				"GRANT USAGE,CREATE ON SCHEMA public TO "+user+","+owner,
				"CREATE TABLE b(junk INT, k INT DEFAULT 9, i INT, u INT)",
				"ALTER TABLE b DROP COLUMN junk", "ALTER TABLE b ADD PRIMARY KEY(k)",
				"INSERT INTO b VALUES (1,5,6)",
				"CREATE VIEW w AS SELECT u AS uu, i AS ii, k AS kk FROM b",
				"CREATE VIEW wi WITH (security_invoker) AS SELECT u AS uu, i AS ii, k AS kk FROM b",
				"CREATE VIEW n AS SELECT kk AS k3, uu AS u3, ii AS i3 FROM w",
				"CREATE VIEW ni WITH (security_invoker) AS SELECT kk AS k3, uu AS u3, ii AS i3 FROM wi")
			for _, view := range views {
				admin("ALTER VIEW " + view.name + " OWNER TO " + owner)
			}
			for _, view := range views {
				for _, tested := range view.holders {
					testedColumns := base
					if tested[0] != "b" {
						testedColumns = view.columns
						if tested[0] == "wi" {
							testedColumns = []string{"kk", "ii", "uu"}
						}
					}
					missing := []string{""}
					for _, privilege := range []string{"SELECT", "INSERT", "UPDATE"} {
						for _, column := range testedColumns {
							missing = append(missing, privilege+"("+column+")")
						}
					}
					for _, without := range missing {
						admin("REVOKE ALL ON b,w,wi,n,ni FROM "+user, "REVOKE ALL ON b FROM "+owner)
						for _, holder := range view.holders {
							columns, skip := base, ""
							switch {
							case holder[0] == view.name:
								columns = view.columns
							case holder[0] == "wi":
								columns = []string{"kk", "ii", "uu"}
							}
							if holder == tested {
								skip = without
							}
							admin(viewColumnGrant(holder[0], holder[1], skip, columns...)...)
						}
						// The position of the column tells which statements need the right.
						right := ""
						for i, column := range testedColumns {
							if privilege, ok := strings.CutSuffix(without, "("+column+")"); ok {
								right = privilege + " " + base[i]
							}
						}
						for i, statement := range statements {
							query := fmt.Sprintf(statement, view.name, view.columns[0], view.columns[1], view.columns[2])
							denied := viewColumnDenied[right]&(1<<i) != 0
							if tested[0] != view.name && strings.HasPrefix(right, "SELECT") {
								// A statement that reads the view needs every column of its query.
								denied = viewColumnReads&(1<<i) != 0
							}
							admin("BEGIN", "SET LOCAL ROLE "+user)
							err := exec(query)
							admin("ROLLBACK")
							if !denied {
								if err != nil {
									t.Errorf("%s without %q on %v: %v", query, without, tested, err)
								}
								continue
							}
							if err == nil {
								t.Errorf("%s without %q on %v: got success", query, without, tested)
								continue
							}
							kind := "view"
							if tested[0] == "b" {
								kind = "table"
							}
							got := fixture.ExtractDiagnostic(t, err)
							if want := fmt.Sprintf("permission denied for %s %s", kind, tested[0]); got.Code != "42501" || got.Message != want {
								t.Errorf("%s without %q on %v: got %s %q want %q", query, without, tested, got.Code, got.Message, want)
							}
						}
					}
				}
			}
		})
	}
}

// viewColumnReads has a bit for each statement that reads a view column.
const viewColumnReads = 0b100111

// viewColumnDenied holds, for a missing right on a table column or on the view
// column that names it, one bit for each statement that needs the right.
var viewColumnDenied = map[string]int{
	"SELECT k": 0b100111, // The conflict target reads the key.
	"SELECT i": 0b000010,
	"SELECT u": 0b100100,
	"INSERT k": 0b000111,
	"INSERT i": 0b001111,
	"INSERT u": 0b000000,
	"UPDATE k": 0b000000,
	"UPDATE i": 0b110101,
	"UPDATE u": 0b000010,
}
