package reference_test

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"stuntgres/reference/fixture"
	"testing"
)

// ImplicitError compares all public logical diagnostic fields, including their
// absence. C source file/line/routine are deliberately not cross-engine facts.
func gistError(i int, page []byte, code, message, detail string) fixture.Step {
	s := gistStep(i, page, nil)
	e := fixture.ImplicitError(s.Query, fixture.Diagnostic{Code: code, Message: message, Detail: detail}, s.Args...)
	e.SelectRows = true
	e.ErrorStage = "execute"
	return e
}
func TestReferencePageinspectGISTDiagnostics(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{"CREATE TABLE gist_sentinel(n integer)", "INSERT INTO gist_sentinel VALUES(7)", "CREATE INDEX gist_wrong ON gist_sentinel(n)"} {
			n := int64(0)
			if q == "INSERT INTO gist_sentinel VALUES(7)" {
				n = 1
			}
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, n))
		}
		for i := range gistMembers {
			q := gistQuery(i)
			st, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal("prepare must not execute decoder", err)
			}
			held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
			check := func(s fixture.Step) {
				gistBoth(t, p, b, c, s)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i)))
				gistBoth(t, p, b, c, fixture.Select("SELECT n FROM gist_sentinel ORDER BY n", []string{"n"}, []string{"INT4"}, [][]any{{int64(7)}}))
			}
			for _, n := range []int{0, 3, 8191, 8193} {
				check(gistError(i, make([]byte, n), "22023", "invalid page size", fmt.Sprintf("Expected 8192 bytes, got %d.", n)))
			}
			page := gistImage(1)
			binary.LittleEndian.PutUint16(page[16:], 8184)
			binary.LittleEndian.PutUint16(page[8190:], 0)
			check(gistError(i, page, "22023", "input page is not a valid GiST page", "Expected special size 16, got 8."))
			page = gistImage(1)
			binary.LittleEndian.PutUint16(page[8190:], 0)
			check(gistError(i, page, "22023", "input page is not a valid GiST page", "Expected 0000ff81, got 00000000."))
			if i == 2 {
				for _, raw := range [][]byte{[]byte{1, 2, 3}, make([]byte, 8192), gistImage(1, gistPointTuple())} {
					for _, tc := range []struct{ relation, message string }{{"gist_wrong", `"gist_wrong" is not a GiST index`}, {"gist_data", `"gist_data" is not an index`}} {
						s := gistError(i, raw, "42809", tc.message, "")
						s.Args[1] = tc.relation
						check(s)
					}
				}
				s := gistStep(2, []byte{1, 2, 3}, nil)
				s.Args[1] = nil
				gistBoth(t, p, b, c, s)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
				// Lookup diagnostics execute through the parameter regclass cast. Unlike
				// unsafe tuple offsets, nonexistent names have a defined SQL outcome.
				s = gistError(2, gistImage(1), "42P01", `relation "gist_missing" does not exist`, "")
				s.Args[1] = "gist_missing"
				s.Diagnostic.Context = "unnamed portal parameter $2 = '...'"
				check(s)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestReferencePageinspectGISTMethodIdentity(t *testing.T) {
	cleanMethod := fixture.AccessMethodReferenceCleanup(t, []string{"gist_inspect_alias"})
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		if b.PG {
			cleanMethod()
		}
		run := func(q string) { fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0)) }
		run(`CREATE ACCESS METHOD gist_inspect_alias TYPE INDEX HANDLER pg_catalog.gisthandler`)
		run(`CREATE OPERATOR CLASS gist_part.gist_inspect_alias_ops FOR TYPE point USING gist_inspect_alias AS
			OPERATOR 6 pg_catalog.~=(point,point),
			FUNCTION 1 pg_catalog.gist_point_consistent(internal,point,smallint,oid,internal),
			FUNCTION 2 pg_catalog.gist_box_union(internal,internal),
			FUNCTION 3 pg_catalog.gist_point_compress(internal),
			FUNCTION 5 pg_catalog.gist_box_penalty(internal,internal,internal),
			FUNCTION 6 pg_catalog.gist_box_picksplit(internal,internal),
			FUNCTION 7 pg_catalog.gist_box_same(box,box,internal),
			STORAGE box`)
		run(`CREATE INDEX gist_inspect_alias_idx ON gist_data USING gist_inspect_alias(p gist_part.gist_inspect_alias_ops)`)
		run(`CREATE TABLE gist_part.gist_parent(i integer, p point) PARTITION BY RANGE(i)`)
		run(`CREATE INDEX gist_parent_idx ON gist_part.gist_parent USING gist(p)`)
		s := gistError(2, []byte{1, 2, 3}, "42809", `"gist_inspect_alias_idx" is not a GiST index`, "")
		s.Args[1] = "gist_inspect_alias_idx"
		gistBoth(t, p, b, c, s)
		gistTyped(t, p, b, c, gistImage(1, gistPointTuple()), "gist_part.gist_parent_idx", `(p)=("(4,5),(1,2)")`)
	})
}

func gistAuthority(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
	for _, q := range []string{"CREATE ROLE gist_reader", "GRANT USAGE ON SCHEMA gist_part,public TO gist_reader", "GRANT SELECT ON gist_data TO gist_reader"} {
		run(fixture.Exec(q, 0))
	}
	defer func() {
		if _, err := c.ExecContext(p.Ctx, "RESET SESSION AUTHORIZATION"); err != nil {
			t.Error(err)
		}
	}()
	for i := range gistMembers {
		q := gistQuery(i)
		st, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
		run(fixture.Exec("SET SESSION AUTHORIZATION gist_reader", 0))
		for _, raw := range [][]byte{gistImage(1, gistPointTuple()), make([]byte, 8192), {}, {1, 2, 3}} {
			s := gistError(i, raw, "42501", "must be superuser to use raw page functions", "")
			gistBoth(t, p, b, c, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
		s := gistStep(i, nil, gistNullRows(i))
		gistBoth(t, p, b, c, s)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		if i == 2 {
			s = gistStep(i, []byte{1, 2, 3}, nil)
			s.Args[1] = nil
			gistBoth(t, p, b, c, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("ALTER ROLE gist_reader SUPERUSER", 0))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i)))
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("ALTER ROLE gist_reader NOSUPERUSER", 0))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, gistError(i, gistImage(1), "42501", "must be superuser to use raw page functions", ""))
		run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i)))
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// The native adapter promises an ordinary context error and no published
	// Rows. pq may publish Rows before surfacing cancellation and discard its
	// connection; that wire-driver behavior is not the native adapter contract.
	if b.PG {
		return
	}
	canceled, cancel := context.WithCancel(p.Ctx)
	cancel()
	for i := range gistMembers {
		s := gistStep(i, gistImage(1, gistPointTuple()), nil)
		rows, err := c.QueryContext(canceled, s.Query, s.Args...)
		if rows != nil {
			rows.Close()
			t.Fatal("canceled query returned Rows")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatal("pre-canceled query", err)
		}
		var state interface{ SQLState() string }
		if errors.As(err, &state) {
			t.Fatal("context cancellation invented SQLSTATE", err)
		}
	}
}
func TestReferencePageinspectGISTAuthority(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"gist_reader"})
	gistCase(t, gistAuthority)
}
