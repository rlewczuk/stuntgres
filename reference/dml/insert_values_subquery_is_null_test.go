package reference_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"

	"stuntgres/reference/fixture"
)

// Copied from Coder's generated InsertOrganization statement, including RETURNING.
const insertOrganization = `-- name: InsertOrganization :one
INSERT INTO
    organizations (id, "name", display_name, description, icon, created_at, updated_at, is_default, default_org_member_roles)
VALUES
    -- If no organizations exist, and this is the first, make it the default.
    ($1, $2, $3, $4, $5, $6, $7, (SELECT TRUE FROM organizations LIMIT 1) IS NULL, $8) RETURNING id, name, description, created_at, updated_at, is_default, display_name, icon, deleted, shareable_workspace_owners, default_org_member_roles, members_can_disable_skills
`

func TestReferenceInsertValuesSubqueryIsNullOrganization(t *testing.T) {
	insertValuesSubqueryIsNullRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
		createInsertValuesSubqueryTable(t, p, b, "organizations", `CREATE TABLE organizations (
    id uuid,
    name text,
    description text,
    created_at timestamptz,
    updated_at timestamptz,
    is_default boolean,
    display_name text,
    icon text,
    deleted boolean DEFAULT false,
    shareable_workspace_owners text DEFAULT 'everyone',
    default_org_member_roles text[],
    members_can_disable_skills boolean DEFAULT false
)`)
		var executor fixture.Executor = b.DB
		if prepared {
			stmt, err := b.DB.PrepareContext(p.Ctx, insertOrganization)
			if err != nil {
				t.Fatalf("Prepare InsertOrganization: %v", err)
			}
			defer func() {
				if err := stmt.Close(); err != nil {
					t.Error(err)
				}
			}()
			executor = fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: insertOrganization}
		}

		columns := []string{"id", "name", "description", "created_at", "updated_at", "is_default", "display_name", "icon", "deleted", "shareable_workspace_owners", "default_org_member_roles", "members_can_disable_skills"}
		types := []string{"UUID", "TEXT", "TEXT", "TIMESTAMPTZ", "TIMESTAMPTZ", "BOOL", "TEXT", "TEXT", "BOOL", "TEXT", "_TEXT", "BOOL"}
		created := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
		updated := created.Add(time.Minute)
		for _, tc := range []struct {
			id, name, display, description, icon string
			created, updated                     time.Time
			rolesArg, roles                      any
			isDefault                            bool
		}{
			{"00000000-0000-0000-0000-000000000001", "first", "First Org", "initial organization", "/first.svg", created, updated, nil, nil, true},
			{"00000000-0000-0000-0000-000000000002", "second", "Second Org", "next organization", "/second.svg", created.Add(time.Hour), updated.Add(time.Hour), pq.Array([]string{"member"}), "{member}", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				row := []any{tc.id, tc.name, tc.description, tc.created, tc.updated, tc.isDefault, tc.display, tc.icon, false, "everyone", tc.roles, false}
				fixture.RunStep(t, p.Ctx, executor, b.Recorder, fixture.Select(insertOrganization, columns, types, [][]any{row},
					tc.id, tc.name, tc.display, tc.description, tc.icon, tc.created, tc.updated, tc.rolesArg))
			})
		}
	})
}

func TestReferenceInsertValuesSubqueryIsNullPredicates(t *testing.T) {
	insertValuesSubqueryIsNullRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
		run := func(s fixture.Step) {
			t.Helper()
			if prepared {
				s = fixture.Prepared(s)
			}
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
		}
		const exactRows = 7
		matrix := []struct {
			cell string
			want bool
		}{
			{"(SELECT 1) IS NULL", false},
			{"(SELECT 1) IS NOT NULL", true},
			{"(SELECT TRUE) IS TRUE", true},
			{"(SELECT FALSE) IS NOT TRUE", true},
			{"(SELECT NULL::boolean) IS UNKNOWN", true},
			{"(SELECT TRUE) IS DISTINCT FROM TRUE", false},
			{"(SELECT TRUE) IS NOT DISTINCT FROM TRUE", true},
			// Additional forms only used in the ordinal-tagged witness.
			{"(SELECT FALSE) IS FALSE", true},
			{"(SELECT TRUE) IS NOT FALSE", true},
			{"(SELECT NULL::boolean) IS NOT UNKNOWN", false},
			{"(SELECT TRUE) IS NOT DISTINCT FROM 1 = 1", true},
		}
		cells := make([]string, exactRows)
		for i, tc := range matrix[:exactRows] {
			cells[i] = "(" + tc.cell + ")"
		}
		boolType := []string{"BOOL"}
		columnA := []string{"a"}
		createInsertValuesSubqueryTable(t, p, b, "t", "CREATE TABLE t(a boolean)")
		run(fixture.Exec("INSERT INTO t VALUES "+strings.Join(cells, ", "), exactRows))
		bag := fixture.Select("SELECT a FROM t", columnA, boolType, [][]any{{false}, {false}, {true}, {true}, {true}, {true}, {true}})
		bag.Bag = true
		run(bag)

		taggedCells := make([]string, len(matrix))
		orderedRows := make([][]any, len(matrix))
		for i, tc := range matrix {
			taggedCells[i] = fmt.Sprintf("(%d, %s)", i+1, tc.cell)
			orderedRows[i] = []any{tc.want}
		}
		createInsertValuesSubqueryTable(t, p, b, "t_ordered", "CREATE TABLE t_ordered(ord int, a bool)")
		run(fixture.Exec("INSERT INTO t_ordered VALUES "+strings.Join(taggedCells, ", "), int64(len(matrix))))
		run(fixture.Select("SELECT a FROM t_ordered ORDER BY ord", columnA, boolType, orderedRows))
		run(fixture.Select("SELECT (SELECT TRUE FROM t LIMIT 1) IS NULL", []string{"?column?"}, boolType, [][]any{{false}}))
		run(fixture.Select("SELECT (SELECT FALSE) IS FALSE AS answer WHERE (SELECT TRUE) IS NOT DISTINCT FROM TRUE", []string{"answer"}, boolType, [][]any{{true}}))

		createInsertValuesSubqueryTable(t, p, b, "typed", "CREATE TABLE typed(a text, label text)")
		run(fixture.Select("INSERT INTO typed VALUES ((SELECT TRUE) IS NOT NULL,lower('ABC')) RETURNING a,label",
			[]string{"a", "label"}, []string{"TEXT", "TEXT"}, [][]any{{"true", "abc"}}))
	})
}

func TestReferenceInsertValuesSubqueryIsNullDiagnostics(t *testing.T) {
	insertValuesSubqueryIsNullRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
		createInsertValuesSubqueryTable(t, p, b, "t", "CREATE TABLE t(a boolean)")
		const head = "INSERT INTO t VALUES ((SELECT TRUE) "
		for _, tc := range []struct {
			name, query, token string
			position           int
		}{
			{"is", head + "IS)", ")", 39},
			{"is_not", head + "IS NOT)", ")", 43},
			{"is_distinct", head + "IS DISTINCT)", ")", 48},
			{"is_distinct_from", head + "IS DISTINCT FROM)", ")", 53},
			{"is_not_distinct_from", head + "IS NOT DISTINCT FROM)", ")", 57},
			{"is_foo", head + "IS FOO)", "FOO", 40},
			{"trailing_junk", head + "IS NULL); junk", "junk", 47},
		} {
			for _, prefix := range []string{"", "/*é*/ "} {
				name := tc.name
				if prefix != "" {
					name += "_utf8"
				}
				t.Run(name, func(t *testing.T) {
					defer fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT a FROM t", []string{"a"}, []string{"BOOL"}, nil))
					want := fixture.ControlsReferenceDiagnostic("42601", fmt.Sprintf("syntax error at or near %q", tc.token))
					want.Position = fixture.Position(tc.position + utf8.RuneCountInString(prefix))
					s := fixture.ErrorDiagnostic(prefix+tc.query, want)
					s.ErrorStage = "execute"
					if prepared {
						s = fixture.Prepared(s)
						s.ErrorStage = "prepare"
					}
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
				})
			}
		}
	})
}

func insertValuesSubqueryIsNullRoutes(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, bool)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			t.Run("direct", func(t *testing.T) { body(t, p, b, false) })
			t.Run("prepared", func(t *testing.T) { body(t, p, b, true) })
		})
	}
}

func createInsertValuesSubqueryTable(t *testing.T, p *fixture.Pair, b fixture.Backend, name, query string) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(query, 0))
	t.Cleanup(func() {
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("DROP TABLE "+name, 0))
	})
}
