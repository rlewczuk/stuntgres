//go:build !noservertests

package reference_test

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"runtime"
	"strconv"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceServerMyTempSchema(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			// Replay the reported reduction using the actual simple-query client.
			const fresh = "SELECT pg_my_temp_schema();\n" +
				"SELECT pg_my_temp_schema() = 0;\n" +
				"SELECT pg_catalog.pg_my_temp_schema() <> 0;\n"
			const created = "CREATE TEMP TABLE r1t (a int);\n" +
				"SELECT pg_my_temp_schema() <> 0 AS has_temp, " +
				"pg_is_other_temp_schema(pg_my_temp_schema());\n"
			for _, tc := range []struct{ source, want string }{
				{fresh + created, "0\nt\nf\nCREATE TABLE\nt|f\n"},
				{fresh, "0\nt\nf\n"},
			} {
				out, err := f.PSQL(t, b, tc.source)
				if err != nil || out != tc.want {
					t.Fatalf("psql output %q, want %q: %v", out, tc.want, err)
				}
			}

			borrow := func() *sql.Conn {
				t.Helper()
				c, err := b.DB.Conn(f.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					_ = c.Raw(func(any) error { return driver.ErrBadConn })
					_ = c.Close()
				})
				return c
			}
			a, peer := borrow(), borrow()
			run := func(c fixture.Executor, s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, f.Ctx, c, b.Recorder, s)
			}
			both := func(c fixture.Executor, s fixture.Step) {
				t.Helper()
				run(c, s)
				run(c, fixture.Prepared(s))
			}
			queries := []string{"SELECT pg_my_temp_schema()", "SELECT pg_catalog.pg_my_temp_schema()"}
			held := make([]*sql.Stmt, len(queries))
			for i, q := range queries {
				var err error
				held[i], err = a.PrepareContext(f.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = held[i].Close() })
			}
			check := func(c *sql.Conn, want int64, retained bool) {
				t.Helper()
				for i, q := range queries {
					s := fixture.Select(q, []string{"pg_my_temp_schema"}, []string{"OID"},
						[][]any{{strconv.FormatInt(want, 10)}})
					s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
						columns, err := rows.ColumnTypes()
						if err != nil {
							t.Fatal(err)
						}
						column := columns[0]
						if column.ScanType() != reflect.TypeFor[any]() {
							t.Fatal("wire OID ScanType", column.ScanType())
						}
						if nullable, known := column.Nullable(); nullable || known {
							t.Fatal("wire computed nullability", nullable, known)
						}
					}
					both(c, s)
					if retained {
						run(fixture.HeldStatement{Executor: c, Statement: held[i], SQL: q}, s)
					}
				}
				both(c, fixture.Select("SELECT pg_my_temp_schema() = 0", []string{"?column?"},
					[]string{"BOOL"}, [][]any{{want == 0}}))
				both(c, fixture.Select("SELECT pg_catalog.pg_my_temp_schema() <> 0", []string{"?column?"},
					[]string{"BOOL"}, [][]any{{want != 0}}))
				both(c, fixture.Select("SELECT pg_my_temp_schema() <> 0 AS has_temp, "+
					"pg_is_other_temp_schema(pg_my_temp_schema())", []string{"has_temp", "pg_is_other_temp_schema"},
					[]string{"BOOL", "BOOL"}, [][]any{{want != 0, false}}))
			}
			check(a, 0, true)
			check(peer, 0, false)
			run(a, fixture.Exec("CREATE TEMP TABLE server_my_temp_owner(a int)", 0))
			var own int64
			if err := a.QueryRowContext(f.Ctx, "SELECT relnamespace::bigint FROM pg_catalog.pg_class "+
				"WHERE oid='pg_temp.server_my_temp_owner'::regclass").Scan(&own); err != nil {
				t.Fatal(err)
			}
			if own <= 0 || own > 4294967295 {
				t.Fatal("invalid catalog namespace OID", own)
			}
			check(a, own, true)
			both(a, fixture.Select("SELECT relnamespace=pg_catalog.pg_my_temp_schema() AS matches "+
				"FROM pg_catalog.pg_class WHERE oid='pg_temp.server_my_temp_owner'::regclass",
				[]string{"matches"}, []string{"BOOL"}, [][]any{{true}}))
			check(peer, 0, false)
			run(peer, fixture.Exec("CREATE TEMP TABLE server_my_temp_peer(a int)", 0))
			var other int64
			if err := peer.QueryRowContext(f.Ctx, "SELECT relnamespace::bigint FROM pg_catalog.pg_class "+
				"WHERE oid='pg_temp.server_my_temp_peer'::regclass").Scan(&other); err != nil {
				t.Fatal(err)
			}
			if other <= 0 || other > 4294967295 || other == own {
				t.Fatal("physical sessions share or lack namespace identity", own, other)
			}
			check(peer, other, false)
			check(a, own, true)

			run(a, fixture.Exec("DROP TABLE server_my_temp_owner", 0))
			check(a, own, true)
			run(a, fixture.Exec("CREATE TEMP TABLE server_my_temp_reset(a int)", 0))
			run(a, fixture.Exec("RESET ALL", 0))
			check(a, own, true)
			count := func(name string, want int64) {
				t.Helper()
				both(a, fixture.Select("SELECT count(*) FROM pg_catalog.pg_class "+
					"WHERE relnamespace=$1::oid AND relname=$2", []string{"count"},
					[]string{"INT8"}, [][]any{{want}}, own, name))
			}
			count("server_my_temp_reset", 1)
			run(a, fixture.Exec("DISCARD TEMP", 0))
			check(a, own, true)
			count("server_my_temp_reset", 0)
			run(a, fixture.Exec("CREATE TEMP TABLE server_my_temp_all(a int)", 0))
			for _, stmt := range held {
				if err := stmt.Close(); err != nil {
					t.Fatal(err)
				}
			}
			run(a, fixture.Exec("DISCARD ALL", 0))
			check(a, own, false)
			count("server_my_temp_all", 0)

			// End the physical owner, rather than returning its borrower to the pool.
			run(a, fixture.Exec("CREATE TEMP TABLE server_my_temp_retired(a int)", 0))
			var pid int64
			if err := a.QueryRowContext(f.Ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
				t.Fatal(err)
			}
			if err := a.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
				t.Fatal("physical retirement", err)
			}
			for {
				var live bool
				if err := peer.QueryRowContext(f.Ctx,
					"SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE pid=$1)", pid).Scan(&live); err != nil {
					t.Fatal(err)
				}
				if !live {
					break
				}
				runtime.Gosched()
			}
			both(peer, fixture.Select("SELECT relname FROM pg_catalog.pg_class "+
				"WHERE relnamespace=$1::oid AND relname='server_my_temp_retired'",
				[]string{"relname"}, []string{"NAME"}, nil, own))
			check(borrow(), 0, false)
			check(peer, other, false)
		})
	}
}
