package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceSequenceTextRegclass(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			c := fixture.SequenceCoreConn(t, p.Ctx, backend.DB)

			// Exact repro from go-jet/jet test_sample.sql.
			fixture.SequenceProbeExec(t, p.Ctx, c, "CREATE TABLE t_link (id bigserial PRIMARY KEY)")
			res, err := c.ExecContext(p.Ctx, "INSERT INTO t_link (id) VALUES (204)")
			if err != nil {
				t.Fatalf("INSERT: %v", err)
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				t.Fatalf("INSERT RowsAffected = %d, %v; want 1, nil", n, err)
			}

			checkInt64 := func(query string, want int64, args ...any) {
				t.Helper()
				var got int64
				if err := c.QueryRowContext(p.Ctx, query, args...).Scan(&got); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				if got != want {
					t.Fatalf("%s = %d, want %d", query, got, want)
				}
			}

			checkNull := func(query string, args ...any) {
				t.Helper()
				var got sql.NullInt64
				if err := c.QueryRowContext(p.Ctx, query, args...).Scan(&got); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				if got.Valid {
					t.Fatalf("%s = %d, want NULL", query, got.Int64)
				}
			}

			checkInt64("SELECT setval((SELECT pg_get_serial_sequence('t_link', 'id')), (SELECT max(id) + 1 FROM t_link), false)", 205)
			checkInt64("SELECT nextval('t_link_id_seq')", 205)

			var regclassText string
			if err := c.QueryRowContext(p.Ctx, "SELECT ('t_link_id_seq'::text)::regclass").Scan(&regclassText); err != nil {
				t.Fatalf("SELECT ('t_link_id_seq'::text)::regclass: %v", err)
			}
			if regclassText != "t_link_id_seq" {
				t.Fatalf("('t_link_id_seq'::text)::regclass = %q, want %q", regclassText, "t_link_id_seq")
			}

			checkInt64("SELECT setval('t_link_id_seq'::text, 300, true)", 300)
			checkInt64("SELECT nextval('t_link_id_seq')", 301)

			// Implicit text/varchar coercion and explicit expr::regclass casts across setval/nextval/currval.
			checkInt64("SELECT currval('t_link_id_seq'::text)", 301)
			checkInt64("SELECT nextval('t_link_id_seq'::text)", 302)
			checkInt64("SELECT currval(('t_link_' || 'id_seq')::varchar)", 302)
			checkInt64("SELECT nextval(('t_link_id_seq'::text)::regclass)", 303)
			checkInt64("SELECT currval((SELECT pg_get_serial_sequence('t_link', 'id'))::regclass)", 303)
			checkInt64("SELECT setval((SELECT pg_get_serial_sequence('t_link', 'id'))::regclass, 400, false)", 400)
			checkInt64("SELECT nextval((SELECT pg_get_serial_sequence('t_link', 'id')))", 400)
			checkInt64("SELECT currval((SELECT pg_get_serial_sequence('t_link', 'id')))", 400)

			// Prepared statements with text and regclass parameters.
			for _, tc := range []struct {
				query string
				args  []any
				want  int64
			}{
				{"SELECT setval($1::text, $2, $3)", []any{"t_link_id_seq", int64(500), false}, 500},
				{"SELECT nextval($1::text)", []any{"t_link_id_seq"}, 500},
				{"SELECT currval($1::text)", []any{"t_link_id_seq"}, 500},
				{"SELECT nextval($1::text::regclass)", []any{"t_link_id_seq"}, 501},
				{"SELECT currval($1::regclass)", []any{"t_link_id_seq"}, 501},
			} {
				stmt, err := c.PrepareContext(p.Ctx, tc.query)
				if err != nil {
					t.Fatalf("Prepare(%s): %v", tc.query, err)
				}
				var got int64
				err = stmt.QueryRowContext(p.Ctx, tc.args...).Scan(&got)
				stmt.Close()
				if err != nil {
					t.Fatalf("Exec(%s): %v", tc.query, err)
				}
				if got != tc.want {
					t.Fatalf("Exec(%s) = %d, want %d", tc.query, got, tc.want)
				}
			}

			// NULL::text and runtime NULL propagation.
			for _, query := range []string{
				"SELECT setval(NULL::text, 10, true)",
				"SELECT nextval(NULL::text)",
				"SELECT currval(NULL::text)",
				"SELECT setval((SELECT NULL::text), 10, true)",
				"SELECT nextval((SELECT NULL::text))",
				"SELECT currval((SELECT NULL::text))",
			} {
				checkNull(query)
			}
			for _, query := range []string{
				"SELECT setval($1::text, 10, true)",
				"SELECT nextval($1::text)",
				"SELECT currval($1::text)",
			} {
				stmt, err := c.PrepareContext(p.Ctx, query)
				if err != nil {
					t.Fatalf("Prepare(%s): %v", query, err)
				}
				var got sql.NullInt64
				err = stmt.QueryRowContext(p.Ctx, nil).Scan(&got)
				stmt.Close()
				if err != nil {
					t.Fatalf("Exec(%s, NULL): %v", query, err)
				}
				if got.Valid {
					t.Fatalf("Exec(%s, NULL) = %d, want NULL", query, got.Int64)
				}
			}

			// Runtime and bind-time diagnostics.
			missing := fixture.ControlsReferenceDiagnostic("42P01", `relation "no_such_seq" does not exist`)
			fixture.SequenceProbeError(t, p.Ctx, c, "SELECT nextval('no_such_seq'::text)", &missing)
			fixture.SequenceProbeError(t, p.Ctx, c, "SELECT setval('no_such_seq'::text, 1, true)", &missing)
			fixture.SequenceProbeError(t, p.Ctx, c, "SELECT currval('no_such_seq'::text)", &missing)

			notSeq := fixture.ControlsReferenceDiagnostic("42809", `cannot open relation "t_link"`)
			notSeq.Detail = "This operation is not supported for tables."
			fixture.SequenceProbeError(t, p.Ctx, c, "SELECT nextval('t_link'::text)", &notSeq)
			fixture.SequenceProbeError(t, p.Ctx, c, "SELECT setval('t_link'::text, 1, true)", &notSeq)
			fixture.SequenceProbeError(t, p.Ctx, c, "SELECT currval('t_link'::text)", &notSeq)

			badCast := fixture.ControlsReferenceDiagnostic("42846", "cannot cast type boolean to regclass")
			badCast.Position = "20"
			fixture.SequenceProbeError(t, p.Ctx, c, "SELECT nextval(true::regclass)", &badCast)
		})
	}
}
