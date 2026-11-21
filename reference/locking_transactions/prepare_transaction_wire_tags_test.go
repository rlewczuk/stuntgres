package reference_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

func TestReferencePrepareTransactionWireTags(t *testing.T) {
	cfg := pgserver.Config{Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, backend := range f.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			var notices []fixture.Diagnostic
			config, err := pgconn.ParseConfig(backend.DSN)
			if err != nil {
				t.Fatal(err)
			}
			config.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
				notices = append(notices, fixture.ExtractDiagnostic(t, (*pgconn.PgError)(n)))
			}
			if backend.DialFunc != nil {
				config.DialFunc = backend.DialFunc
			}
			conn, err := pgconn.ConnectConfig(f.Ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := conn.Close(ctx); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			gid := "engine07_wire_tags_" + backend.Name
			countSQL := "select count(*) from pg_prepared_xacts where gid = '" + gid + "'"
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if conn.TxStatus() != 'I' {
					if _, err := conn.Exec(ctx, "rollback").ReadAll(); err != nil {
						t.Errorf("cleanup rollback: %v", err)
					}
				}
				rows, err := conn.Exec(ctx, countSQL).ReadAll()
				if err != nil || len(rows) != 1 || len(rows[0].Rows) != 1 || len(rows[0].Rows[0]) != 1 {
					t.Errorf("cleanup count: %+v, %v", rows, err)
				} else if count := string(rows[0].Rows[0][0]); count == "1" {
					if _, err := conn.Exec(ctx, "rollback prepared '"+gid+"'").ReadAll(); err != nil {
						t.Errorf("cleanup prepared: %v", err)
					}
				} else if count != "0" {
					t.Errorf("cleanup count: %q", count)
				}
			})
			state := func(ready byte, want ...fixture.Diagnostic) {
				t.Helper()
				if conn.TxStatus() != ready || !reflect.DeepEqual(notices, want) {
					t.Fatalf("ready=%c notices=%#v; want %c %#v", conn.TxStatus(), notices, ready, want)
				}
				notices = nil
			}
			simple := func(sql string) *pgconn.Result {
				t.Helper()
				results, err := conn.Exec(f.Ctx, sql).ReadAll()
				if err != nil || len(results) != 1 || results[0].Err != nil {
					t.Fatalf("%q: %+v, %v", sql, results, err)
				}
				return results[0]
			}
			command := func(sql, tag string, ready byte, held bool, want ...fixture.Diagnostic) {
				t.Helper()
				var r *pgconn.Result
				if held {
					r = conn.ExecPrepared(f.Ctx, "engine07_prepare", nil, nil, nil).Read()
				} else {
					r = simple(sql)
				}
				if r.Err != nil || r.CommandTag.String() != tag || len(r.Rows) != 0 || len(r.FieldDescriptions) != 0 {
					t.Fatalf("held=%v %q: want %q and no rows/fields, got %+v", held, sql, tag, r)
				}
				state(ready, want...)
			}
			count := func(want string) {
				t.Helper()
				r := simple(countSQL)
				if r.CommandTag.String() != "SELECT 1" || len(r.Rows) != 1 || len(r.Rows[0]) != 1 || string(r.Rows[0][0]) != want || len(r.FieldDescriptions) != 1 || r.FieldDescriptions[0].Name != "count" || r.FieldDescriptions[0].DataTypeOID != 20 || r.FieldDescriptions[0].Format != 0 {
					t.Fatalf("count want %s, got %+v", want, r)
				}
				state('I')
			}
			failure := func(sql, code, message string, ready byte) {
				t.Helper()
				results, err := conn.Exec(f.Ctx, sql).ReadAll()
				want := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message}
				fixture.AssertDiagnostic(t, err, &want)
				for _, r := range results {
					if r.CommandTag.String() != "" || len(r.Rows) != 0 || len(r.FieldDescriptions) != 0 {
						t.Fatalf("%q: unexpected completion/rows/fields: %+v", sql, r)
					}
				}
				state(ready)
			}
			prepareSQL := "prepare transaction '" + gid + "'"
			desc, err := conn.Prepare(f.Ctx, "engine07_prepare", prepareSQL, nil)
			if err != nil || desc == nil || len(desc.ParamOIDs) != 0 || len(desc.Fields) != 0 {
				t.Fatalf("prepare metadata: %+v, %v", desc, err)
			}
			state('I')
			count("0")
			warning := fixture.Diagnostic{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "25P01", Message: "there is no transaction in progress"}
			for _, held := range []bool{false, true} {
				command(prepareSQL, "ROLLBACK", 'I', held, warning)
				count("0")
				command("begin", "BEGIN", 'T', false)
				command(prepareSQL, "PREPARE TRANSACTION", 'I', held)
				count("1")
				command("rollback prepared '"+gid+"'", "ROLLBACK PREPARED", 'I', false)
				count("0")
				command("begin", "BEGIN", 'T', false)
				failure("select 1/0", "22012", "division by zero", 'E')
				command(prepareSQL, "ROLLBACK", 'I', held)
				count("0")
				failure("commit prepared '"+gid+"'", "42704", "prepared transaction with identifier \""+gid+"\" does not exist", 'I')
				count("0")
				command(prepareSQL, "ROLLBACK", 'I', held, warning)
				count("0")
			}
			results, err := conn.Exec(f.Ctx, prepareSQL+"; select 1").ReadAll()
			if err != nil || len(results) != 2 {
				t.Fatalf("first-position prepare: %+v, %v", results, err)
			}
			if prepared, selected := results[0], results[1]; prepared.Err != nil || prepared.CommandTag.String() != "PREPARE TRANSACTION" || len(prepared.Rows) != 0 || len(prepared.FieldDescriptions) != 0 ||
				selected.Err != nil || selected.CommandTag.String() != "SELECT 1" || !reflect.DeepEqual(selected.Rows, [][][]byte{{[]byte("1")}}) || len(selected.FieldDescriptions) != 1 || selected.FieldDescriptions[0].DataTypeOID != 23 || selected.FieldDescriptions[0].Format != 0 {
				t.Errorf("first-position prepare/results: %+v / %+v", results[0], results[1])
			}
			state('I', warning)
			count("1")
		})
	}
}
