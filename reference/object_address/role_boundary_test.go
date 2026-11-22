package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"stuntgres/reference/fixture"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"stuntgres/pgserver"
)

func TestReferenceRoleExcludedCommands(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"owner", "reader"})
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			var notices []fixture.Diagnostic
			_, c, record := fixture.NoticeReferencePool(t, p, backend.PG, &notices)
			peer, err := backend.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			for _, q := range []string{"CREATE USER owner", "CREATE ROLE reader", "SET SESSION AUTHORIZATION owner", "CREATE TABLE sentinel(id INT)", "CREATE TABLE role(role INT)", "SET application_name TO 'SET ROLE reader'"} {
				if strings.HasPrefix(q, "CREATE TABLE") {
					fixture.WithPublicSchemaOwner(t, p, backend, "owner", func() { fixture.RoleScenarioCommand(t, c, q, 0, false) })
				} else {
					fixture.RoleScenarioCommand(t, c, q, 0, false)
				}
			}
			fixture.RoleScenarioCommand(t, c, "INSERT INTO sentinel VALUES(7)", 1, false)
			fixture.RoleScenarioCommand(t, c, "INSERT INTO role(role) VALUES(8)", 1, true)
			fixture.RoleScenarioCommand(t, peer, "SET SESSION AUTHORIZATION reader", 0, false)
			fixture.RoleScenarioCommand(t, peer, "SET application_name TO peer", 0, true)
			unchanged := func() {
				t.Helper()
				fixture.RoleScenarioIdentity(t, c, "owner", nil, backend.PG)
				fixture.RoleScenarioIdentity(t, peer, "reader", nil, backend.PG)
				for _, tc := range []struct {
					c    *sql.Conn
					want string
				}{{c, "SET ROLE reader"}, {peer, "peer"}} {
					var got string
					if err := tc.c.QueryRowContext(p.Ctx, "SHOW application_name").Scan(&got); err != nil || got != tc.want {
						t.Fatal(got, err)
					}
				}
				for _, tc := range []struct {
					q    string
					want int64
				}{{"SELECT id FROM sentinel", 7}, {"SELECT role FROM role WHERE role=8 ORDER BY role", 8}} {
					fixture.RunStep(t, p.Ctx, c, backend.Recorder, fixture.Select(tc.q, []string{map[int64]string{7: "id", 8: "role"}[tc.want]}, []string{"INT4"}, [][]any{{tc.want}}))
				}
			}
			unchanged()
			// Retain this definition's historical name, but LOCAL is now a real
			// selection boundary, not an excluded command.
			for _, query := range []string{
				"SET LOCAL ROLE reader",
				"SET LOCAL ROLE 'reader'",
				"SET LOCAL ROLE TO DEFAULT",
				"SET LOCAL ROLE = NONE",
				"INSERT INTO sentinel VALUES(9); SET LOCAL ROLE reader",
			} {
				for _, prepared := range []bool{false, true} {
					notices = nil
					s := fixture.Exec(query, 0)
					if prepared && strings.Contains(query, ";") {
						s = fixture.ErrorDiagnostic(query, fixture.ControlsReferenceDiagnostic("42601", "cannot insert multiple commands into a prepared statement"))
						s.ErrorStage = "prepare"
					} else if !strings.Contains(query, "DEFAULT") && !strings.Contains(query, "NONE") {
						s = fixture.ErrorDiagnostic(query, fixture.ControlsReferenceDiagnostic("42501", `permission denied to set role "reader"`))
						s.ErrorStage = "execute"
					}
					s.Prepared = prepared
					fixture.RunStep(t, p.Ctx, c, record, s)
					if strings.Contains(query, ";") {
						if len(notices) != 0 {
							t.Fatal(notices)
						}
					} else {
						want := fixture.ControlsReferenceDiagnostic("25P01", "SET LOCAL can only be used in transaction blocks")
						want.Severity, want.SeverityUnlocalized = "WARNING", "WARNING"
						if len(notices) != 1 || notices[0] != want {
							t.Fatalf("notices %#v want %#v", notices, want)
						}
					}
					unchanged()
				}
			}
			for _, prepared := range []bool{false, true} {
				query := "INSERT INTO sentinel VALUES(9); SET LOCAL ROLE reader trailing"
				want := fixture.ControlsReferenceDiagnostic("42601", `syntax error at or near "trailing"`)
				want.Position = "55"
				s := fixture.ErrorDiagnostic(query, want)
				s.Prepared = prepared
				if prepared {
					s.ErrorStage = "prepare"
				}
				fixture.RunStep(t, p.Ctx, c, record, s)
				unchanged()
			}
			fixture.RoleScenarioCommand(t, c, "RESET SESSION AUTHORIZATION", 0, true)
			bootstrap := "postgres"
			if backend.PG {
				bootstrap = "stuntgres"
			}
			fixture.RoleScenarioIdentity(t, c, bootstrap, nil, backend.PG)
			fixture.RoleScenarioIdentity(t, peer, "reader", nil, backend.PG)
			fixture.RoleScenarioCommand(t, peer, "RESET SESSION AUTHORIZATION", 0, false)
		})
	}
}

func TestReferenceRoleDropConditionalBoundary(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"reader", "leaked", "if", "exists", "IF", "EXISTS", "Reader"})
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			var notices []fixture.Diagnostic
			_, c, record := fixture.NoticeReferencePool(t, p, backend.PG, &notices)
			peer, err := backend.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			bootstrap := "postgres"
			if backend.PG {
				bootstrap = "stuntgres"
			}
			for _, q := range []string{"CREATE ROLE reader", "CREATE TABLE sentinel(id INT)", "SET application_name TO retained"} {
				fixture.RoleScenarioCommand(t, c, q, 0, false)
			}
			fixture.RoleScenarioCommand(t, c, "INSERT INTO sentinel VALUES(7)", 1, false)
			fixture.RoleScenarioCommand(t, peer, "SET SESSION AUTHORIZATION reader", 0, false)
			fixture.RoleScenarioCommand(t, peer, "SET application_name TO peer", 0, false)
			unchanged := func() {
				t.Helper()
				fixture.RoleScenarioIdentity(t, c, bootstrap, nil, backend.PG)
				fixture.RoleScenarioIdentity(t, peer, "reader", nil, backend.PG)
				var value int64
				if err := c.QueryRowContext(p.Ctx, "SELECT id FROM sentinel").Scan(&value); err != nil || value != 7 {
					t.Fatal(value, err)
				}
				for _, tc := range []struct {
					c    *sql.Conn
					want string
				}{{c, "retained"}, {peer, "peer"}} {
					var got string
					if err := tc.c.QueryRowContext(p.Ctx, "SHOW application_name").Scan(&got); err != nil || got != tc.want {
						t.Fatal(got, err)
					}
				}
				fixture.RoleScenarioCommand(t, c, "SET SESSION AUTHORIZATION reader", 0, false)
				fixture.RoleScenarioIdentity(t, c, "reader", nil, backend.PG)
				fixture.RoleScenarioCommand(t, c, "RESET SESSION AUTHORIZATION", 0, false)
			}
			for _, tc := range []struct{ query, code, message, position string }{
				{"DROP ROLE IF EXISTS reader", "", "", ""},
				{"DROP USER IF EXISTS reader", "", "", ""},
				{"DROP GROUP IF EXISTS reader", "", "", ""},
				{`DROP ROLE IF EXISTS if,exists,"if","exists","Reader"`, "", "", ""},
				{`DROP USER IF EXISTS "if",exists`, "", "", ""},
				{`DROP GROUP IF EXISTS if,"exists"`, "", "", ""},
				{"DROP ROLE IF EXISTS absent", "", "", ""},
				{"/* é */ DROP ROLE IF EXISTS reader", "", "", ""},
				{"INSERT INTO sentinel VALUES(9); DROP ROLE IF EXISTS reader", "", "", ""},
				{"INSERT INTO sentinel VALUES(9); DROP USER IF EXISTS reader", "", "", ""},
				{"INSERT INTO sentinel VALUES(9); DROP GROUP IF EXISTS reader", "", "", ""},
				{"CREATE ROLE leaked; DROP USER IF EXISTS reader", "", "", ""},
				{"DROP ROLE IF EXISTS", "42601", "syntax error at end of input", "20"},
				{"DROP USER IF EXISTS", "42601", "syntax error at end of input", "20"},
				{"DROP GROUP IF EXISTS", "42601", "syntax error at end of input", "21"},
				{"DROP ROLE IF reader", "42601", `syntax error at or near "reader"`, "14"},
				{"DROP ROLE IF EXISTS ,reader", "42601", `syntax error at or near ","`, "21"},
				{"DROP ROLE IF EXISTS reader,", "42601", "syntax error at end of input", "28"},
				{"DROP ROLE IF EXISTS 'reader'", "42601", `syntax error at or near "'reader'"`, "21"},
				{"DROP ROLE IF EXISTS $1", "42601", `syntax error at or near "$1"`, "21"},
				{"DROP ROLE IF EXISTS reader CASCADE", "42601", `syntax error at or near "CASCADE"`, "28"},
				{"DROP ROLE reader CASCADE", "42601", `syntax error at or near "CASCADE"`, "18"},
				{"DROP USER reader CASCADE", "42601", `syntax error at or near "CASCADE"`, "18"},
				{"DROP GROUP reader CASCADE", "42601", `syntax error at or near "CASCADE"`, "19"},
			} {
				for _, prepared := range []bool{false, true} {
					notices = nil
					if tc.code == "" {
						// Recreate reader before checking retained peer identity and settings.
						readerOID := roleScenarioRoleOID(t, c, "reader")
						for _, name := range []string{"if", "exists", `"Reader"`} {
							roleScenarioEnsureRole(t, c, name)
						}
						notices = nil
						if prepared && strings.Contains(tc.query, ";") {
							want := fixture.ControlsReferenceDiagnostic("42601", "cannot insert multiple commands into a prepared statement")
							s := fixture.ErrorDiagnostic(tc.query, want)
							s.Prepared = true
							s.ErrorStage = "prepare"
							fixture.RunStep(t, p.Ctx, c, record, s)
						} else {
							s := fixture.Exec(tc.query, 0)
							s.Prepared = prepared
							fixture.RunStep(t, p.Ctx, c, record, s)
							if strings.HasPrefix(tc.query, "INSERT") {
								fixture.RunStep(t, p.Ctx, c, record, fixture.Select("SELECT id FROM sentinel ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(7)}, {int64(9)}}))
								fixture.RoleScenarioCommand(t, c, "DELETE FROM sentinel WHERE id=9", 1, false)
							}
							if strings.HasPrefix(tc.query, "CREATE ROLE leaked") {
								fixture.RoleScenarioCommand(t, c, "SET SESSION AUTHORIZATION leaked", 0, false)
								fixture.RoleScenarioIdentity(t, c, "leaked", nil, backend.PG)
								fixture.RoleScenarioCommand(t, c, "RESET SESSION AUTHORIZATION", 0, false)
								fixture.RoleScenarioCommand(t, c, "DROP ROLE leaked", 0, false)
							}
						}
						if tc.query == "DROP ROLE IF EXISTS absent" {
							roleDropNotices(t, notices, `role "absent" does not exist, skipping`)
						} else {
							roleDropNotices(t, notices)
						}
						roleScenarioDroppedReader(t, p, c, peer, readerOID, backend.PG)
						for _, name := range []string{"reader", "if", "exists", `"Reader"`} {
							roleScenarioEnsureRole(t, c, name)
						}
					} else {
						want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
						want.Position = tc.position
						s := fixture.ErrorDiagnostic(tc.query, want)
						s.Prepared = prepared
						if prepared {
							s.ErrorStage = "prepare"
						}
						fixture.RunStep(t, p.Ctx, c, record, s)
						roleDropNotices(t, notices)
					}
					unchanged()
					want := fixture.ControlsReferenceDiagnostic("42704", `role "leaked" does not exist`)
					fixture.RunStep(t, p.Ctx, c, record, fixture.ErrorDiagnostic("DROP ROLE leaked", want))
				}
			}
			fixture.RoleScenarioCommand(t, peer, "RESET SESSION AUTHORIZATION", 0, false)
			for _, prepared := range []bool{false, true} {
				for _, kind := range []string{"ROLE", "USER", "GROUP"} {
					for _, tc := range []struct {
						targets string
						removed []string
					}{{"if", []string{"if"}}, {"exists", []string{"exists"}}, {`"if"`, []string{"if"}}, {`"exists"`, []string{"exists"}}, {`if,exists,"if","exists","IF","EXISTS"`, []string{"if", "exists", `"IF"`, `"EXISTS"`}}} {
						for _, q := range []string{`DROP ROLE IF EXISTS if`, `DROP ROLE IF EXISTS exists`, `DROP ROLE IF EXISTS "IF"`, `DROP ROLE IF EXISTS "EXISTS"`} {
							fixture.RoleScenarioCommand(t, c, q, 0, false)
						}
						for _, q := range []string{`CREATE ROLE if`, `CREATE ROLE exists`, `CREATE ROLE "IF"`, `CREATE ROLE "EXISTS"`} {
							fixture.RoleScenarioCommand(t, c, q, 0, prepared)
						}
						fixture.RoleScenarioCommand(t, c, "DROP "+kind+" "+tc.targets, 0, prepared)
						for _, name := range tc.removed {
							fixture.RoleScenarioCommand(t, c, "CREATE ROLE "+name, 0, prepared)
						}
						fixture.RoleScenarioCommand(t, c, `DROP ROLE if,exists,"IF","EXISTS"`, 0, prepared)
					}
				}
			}
		})
	}
}

func roleScenarioEnsureRole(t *testing.T, c *sql.Conn, name string) {
	t.Helper()
	var count int
	decoded := strings.Trim(name, `"`)
	if err := c.QueryRowContext(context.Background(), "SELECT count(*) FROM pg_roles WHERE rolname=$1", decoded).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		fixture.RoleScenarioCommand(t, c, "CREATE ROLE "+name, 0, false)
	} else if count != 1 {
		t.Fatal("role multiplicity", count)
	}
}

func roleScenarioRoleOID(t *testing.T, c *sql.Conn, name string) int64 {
	t.Helper()
	var oid int64
	if err := c.QueryRowContext(context.Background(), "SELECT oid::bigint FROM pg_roles WHERE rolname=$1", name).Scan(&oid); err != nil || oid <= 0 {
		t.Fatal("role identity", name, oid, err)
	}
	return oid
}

func roleScenarioDroppedReader(t *testing.T, p *fixture.Pair, admin, peer *sql.Conn, oldOID int64, pg bool) {
	t.Helper()
	var retained int
	if err := admin.QueryRowContext(p.Ctx, "SELECT count(*) FROM pg_roles WHERE oid=$1", oldOID).Scan(&retained); err != nil {
		t.Fatal(err)
	}
	if retained == 1 {
		if oid := roleScenarioRoleOID(t, admin, "reader"); oid != oldOID {
			t.Fatal("non-dropping command changed reader identity", oldOID, oid)
		}
		return
	}
	if retained != 0 {
		t.Fatal("reader OID multiplicity", retained)
	}
	// A live session keeps the dropped role's OID, not its reusable name.
	// Assert that distinct lifecycle before resetting the same physical owner.
	want := fixture.ControlsReferenceDiagnostic("42704", fmt.Sprintf("invalid role OID: %d", oldOID))
	var session, current, repeated string
	err := peer.QueryRowContext(p.Ctx, "SELECT session_user,current_user,session_user").Scan(&session, &current, &repeated)
	fixture.AssertDiagnostic(t, err, &want)
	fixture.RoleScenarioCommand(t, peer, "RESET SESSION AUTHORIZATION", 0, false)
	bootstrap := "postgres"
	if pg {
		bootstrap = "stuntgres"
	}
	fixture.RoleScenarioIdentity(t, peer, bootstrap, nil, pg)
	roleScenarioEnsureRole(t, admin, "reader")
	if oid := roleScenarioRoleOID(t, admin, "reader"); oid == oldOID {
		t.Fatal("recreated role reused deleted identity", oldOID)
	}
	fixture.RoleScenarioCommand(t, peer, "SET SESSION AUTHORIZATION reader", 0, false)
	fixture.RoleScenarioIdentity(t, peer, "reader", nil, pg)
	var setting string
	if err := peer.QueryRowContext(p.Ctx, "SHOW application_name").Scan(&setting); err != nil || setting != "peer" {
		t.Fatal("same-owner recovery lost settings", setting, err)
	}
}

func roleDropNotices(t *testing.T, got []fixture.Diagnostic, messages ...string) {
	t.Helper()
	if len(got) != len(messages) {
		t.Fatalf("notices %#v want messages %#v", got, messages)
	}
	for i, message := range messages {
		want := fixture.Diagnostic{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: message}
		if got[i] != want {
			t.Fatalf("notice %d: %#v want %#v", i, got[i], want)
		}
	}
}

func TestReferenceRoleDropIfExists(t *testing.T) {
	for _, kind := range []string{"ROLE", "USER", "GROUP"} {
		for _, route := range []string{"direct", "prepared", "held"} {
			t.Run(kind+"/"+route, func(t *testing.T) {
				fixture.RoleReferenceCleanup(t, []string{"md_keep", "md_reader", "mdreader", "MdReader", `Md"Reader`, "md_free", "md_owner", "md_actor", "md_super"})
				p := fixture.NewScenario(t)
				for _, b := range p.Backends() {
					t.Run(b.Name, func(t *testing.T) {
						var notices []fixture.Diagnostic
						_, c, recorder := fixture.NoticeReferencePool(t, p, b.PG, &notices)
						run := func(s fixture.Step, messages ...string) {
							t.Helper()
							notices = nil
							s.Prepared = route == "prepared"
							fixture.RunStep(t, p.Ctx, c, recorder, s)
							roleDropNotices(t, notices, messages...)
						}
						drop := "DROP " + kind + " IF EXISTS "
						run(fixture.Exec("CREATE ROLE md_keep", 0))
						if route == "held" {
							q := drop + "md_reader"
							notices = nil
							stmt, err := c.PrepareContext(p.Ctx, q)
							if err != nil {
								t.Fatal("quiet held Prepare", err)
							}
							defer stmt.Close()
							roleDropNotices(t, notices)
							run(fixture.RoleTransactionExists("md_reader", false))
							peer, _ := fixture.RoleTransactionConn(t, p, b)
							fixture.RunStep(t, p.Ctx, peer, b.Recorder, fixture.Exec("CREATE ROLE md_reader", 0))
							first := roleScenarioRoleOID(t, peer, "md_reader")
							execute := func(messages ...string) {
								notices = nil
								fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}, recorder, fixture.Exec(q, 0))
								roleDropNotices(t, notices, messages...)
								run(fixture.RoleTransactionExists("md_reader", false))
							}
							execute()
							execute(`role "md_reader" does not exist, skipping`)
							fixture.RunStep(t, p.Ctx, peer, b.Recorder, fixture.Exec("CREATE ROLE md_reader", 0))
							if next := roleScenarioRoleOID(t, peer, "md_reader"); next == first {
								t.Fatal("held recreation reused role identity", first)
							}
							execute()
							run(fixture.RoleTransactionExists("md_keep", true))
							return
						}
						run(fixture.Exec(drop+"md_absent", 0), `role "md_absent" does not exist, skipping`)
						run(fixture.RoleTransactionExists("md_absent", false))
						run(fixture.Exec("CREATE ROLE md_reader", 0))
						run(fixture.Exec(drop+"md_reader", 0))
						run(fixture.RoleTransactionExists("md_reader", false))
						run(fixture.Exec("CREATE ROLE md_reader", 0))
						run(fixture.Exec(drop+"md_missing_a,md_reader,md_missing_b,md_missing_a", 0), `role "md_missing_a" does not exist, skipping`, `role "md_missing_b" does not exist, skipping`, `role "md_missing_a" does not exist, skipping`)
						run(fixture.RoleTransactionExists("md_reader", false))
						run(fixture.Exec("CREATE ROLE md_reader", 0))
						run(fixture.Exec(drop+"md_reader,md_reader", 0))
						run(fixture.RoleTransactionExists("md_reader", false))
						for _, q := range []string{`CREATE ROLE mdreader`, `CREATE ROLE "MdReader"`, `CREATE ROLE "Md""Reader"`} {
							run(fixture.Exec(q, 0))
						}
						run(fixture.Exec(drop+`"MdReader","Md""Reader"`, 0))
						run(fixture.RoleTransactionExists("MdReader", false))
						run(fixture.RoleTransactionExists(`Md"Reader`, false))
						run(fixture.Exec(drop+`"MdReader","Md""Reader"`, 0), `role "MdReader" does not exist, skipping`, `role "Md"Reader" does not exist, skipping`)
						run(fixture.RoleTransactionExists("mdreader", true))
						for _, q := range []string{"CREATE ROLE md_free", "CREATE ROLE md_owner", "CREATE ROLE md_actor", "CREATE ROLE md_super SUPERUSER", "ALTER ROLE md_free SET application_name='retained_free'", "ALTER ROLE md_owner SET application_name='retained_owner'", "SET SESSION AUTHORIZATION md_owner"} {
							run(fixture.Exec(q, 0))
						}
						fixture.WithPublicSchemaOwner(t, p, b, "md_owner", func() { run(fixture.Exec("CREATE TABLE md_owned(id INT)", 0)) })
						run(fixture.Exec("INSERT INTO md_owned VALUES(7)", 1))
						run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
						for _, targets := range []string{"md_missing_a,md_free,md_owner,md_missing_b", "md_owner,md_free,md_missing_a"} {
							messages := []string{`role "md_missing_a" does not exist, skipping`}
							if strings.HasSuffix(targets, "md_missing_b") {
								messages = append(messages, `role "md_missing_b" does not exist, skipping`)
							}
							run(fixture.RoleReferenceError(drop+targets, "2BP01", `role "md_owner" cannot be dropped because some objects depend on it`, "owner of table md_owned", false, "execute"), messages...)
							run(fixture.RoleTransactionExists("md_free", true))
							run(fixture.RoleTransactionExists("md_owner", true))
							run(fixture.Select("SELECT id FROM md_owned", []string{"id"}, []string{"INT4"}, [][]any{{int64(7)}}))
							run(fixture.Select("SELECT r.rolname,s.setconfig::text FROM pg_db_role_setting s JOIN pg_roles r ON r.oid=s.setrole WHERE r.rolname IN ('md_free','md_owner') AND s.setdatabase=0 ORDER BY r.rolname", []string{"rolname", "setconfig"}, []string{"NAME", "TEXT"}, [][]any{{"md_free", "{application_name=retained_free}"}, {"md_owner", "{application_name=retained_owner}"}}))
						}
						run(fixture.RoleReferenceError("DROP "+kind+" md_free,md_absent", "42704", `role "md_absent" does not exist`, "", false, "execute"))
						run(fixture.RoleTransactionExists("md_free", true))
						run(fixture.Exec("SET ROLE md_actor", 0))
						run(fixture.RoleReferenceError(drop+"md_absent", "42501", "permission denied to drop role", "Only roles with the CREATEROLE attribute and the ADMIN option on the target roles may drop roles.", false, "execute"))
						run(fixture.Exec("RESET ROLE", 0))
						bootstrap := "postgres"
						if b.PG {
							bootstrap = "stuntgres"
						}
						for _, identity := range []string{"current", "session"} {
							if identity == "session" {
								run(fixture.Exec("SET ROLE md_super", 0))
							}
							run(fixture.RoleReferenceError(drop+bootstrap, "55006", identity+" user cannot be dropped", "", false, "execute"))
							run(fixture.RoleReferenceError(drop+"md_missing_a,"+bootstrap, "55006", identity+" user cannot be dropped", "", false, "execute"), `role "md_missing_a" does not exist, skipping`)
							run(fixture.Exec("RESET ROLE", 0))
						}
						run(fixture.RoleTransactionExists("md_keep", true))
					})
				}
			})
		}
	}
}

func TestReferenceRoleDropIfExistsConcurrentSkip(t *testing.T) {
	for _, kind := range []string{"ROLE", "USER", "GROUP"} {
		for _, held := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/held=%v", kind, held), func(t *testing.T) {
				fixture.RoleReferenceCleanup(t, []string{"md_wait", "md_member", "md_late", "md_keep"})
				p := fixture.NewScenario(t)
				for _, b := range p.Backends() {
					t.Run(b.Name, func(t *testing.T) {
						holder, holderPID := fixture.RoleTransactionConn(t, p, b)
						admin, _ := fixture.RoleTransactionConn(t, p, b)
						var notices []fixture.Diagnostic
						_, worker, recorder := fixture.NoticeReferencePool(t, p, b.PG, &notices)
						workerPID := fixture.RoleTransactionPID(t, p, b, worker)
						run := func(e fixture.Executor, s fixture.Step) { fixture.RunStep(t, p.Ctx, e, recorder, s) }
						for _, q := range []string{"CREATE ROLE md_wait", "CREATE ROLE md_member", "CREATE ROLE md_keep"} {
							run(admin, fixture.Exec(q, 0))
						}
						q := "DROP " + kind + " IF EXISTS md_late,md_wait"
						var execute fixture.Executor = worker
						notices = nil
						if held {
							stmt, err := worker.PrepareContext(p.Ctx, q)
							if err != nil {
								t.Fatal("quiet held Prepare", err)
							}
							t.Cleanup(func() { stmt.Close() })
							execute = fixture.HeldStatement{Executor: worker, Statement: stmt, SQL: q}
						}
						roleDropNotices(t, notices)
						run(holder, fixture.Exec("BEGIN", 0))
						run(holder, fixture.Exec("GRANT md_wait TO md_member", 0))
						done := make(chan struct{})
						join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
							defer close(done)
							return fixture.RowExecute(ctx, execute, q, false)
						})
						// Release the holder before the fixture joins the worker on failure.
						t.Cleanup(func() { holder.ExecContext(p.Ctx, "ROLLBACK") })
						fixture.RoleTransactionWait(t, p, b, workerPID, holderPID, done)
						run(admin, fixture.Exec("CREATE ROLE md_late", 0))
						run(holder, fixture.Exec("ROLLBACK", 0))
						out := join()
						if out.Err != nil {
							t.Fatal(out.Err)
						}
						fixture.LockAffected(t, out.Result, 0)
						roleDropNotices(t, notices, `role "md_late" does not exist, skipping`)
						for _, s := range []fixture.Step{fixture.RoleTransactionExists("md_wait", false), fixture.RoleTransactionExists("md_late", true), fixture.RoleTransactionExists("md_keep", true), fixture.Exec("SET SESSION AUTHORIZATION md_late", 0), fixture.RoleTransactionIdentity("md_late", "md_late"), fixture.Exec("RESET SESSION AUTHORIZATION", 0)} {
							run(admin, s)
						}
					})
				}
			})
		}
	}
}

func TestReferenceRoleDropIfExistsWire(t *testing.T) {
	for _, kind := range []string{"ROLE", "USER", "GROUP"} {
		for _, prepared := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/prepared=%v", kind, prepared), func(t *testing.T) {
				fixture.RoleReferenceCleanup(t, []string{"md_wire_reader", "md_wire_free", "md_wire_owner", "md_wire_keep"})
				cfg := pgserver.Config{Listen: "127.0.0.1:0", Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
				f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
				for _, b := range f.Backends() {
					t.Run(b.Name, func(t *testing.T) {
						var notices []fixture.Diagnostic
						config, err := pgconn.ParseConfig(b.DSN)
						if err != nil {
							t.Fatal(err)
						}
						config.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
							notices = append(notices, fixture.ExtractDiagnostic(t, (*pgconn.PgError)(n)))
						}
						conn, err := pgconn.ConnectConfig(f.Ctx, config)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { conn.Close(context.Background()) })
						t.Cleanup(func() {
							ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
							defer cancel()
							if _, err := conn.Exec(ctx, "DROP TABLE IF EXISTS md_wire_owned; DROP ROLE IF EXISTS md_wire_reader,md_wire_free,md_wire_owner,md_wire_keep").ReadAll(); err != nil {
								t.Error("wire object cleanup", err)
							}
						})
						simple := func(q string) *pgconn.Result {
							t.Helper()
							results, err := conn.Exec(f.Ctx, q).ReadAll()
							if err != nil {
								return &pgconn.Result{Err: err}
							}
							if len(results) != 1 {
								t.Fatalf("%s: results=%#v", q, results)
							}
							return results[0]
						}
						scalar := func(q, want string, oid uint32) {
							t.Helper()
							r := simple(q)
							if r.Err != nil || len(r.Rows) != 1 || len(r.Rows[0]) != 1 || string(r.Rows[0][0]) != want || len(r.FieldDescriptions) != 1 || r.FieldDescriptions[0].DataTypeOID != oid || r.FieldDescriptions[0].Format != 0 || conn.TxStatus() != 'I' {
								t.Fatalf("%s: result=%#v want=%s type=%d idle=I", q, r, want, oid)
							}
						}
						targets := "SELECT count(*) FROM pg_roles WHERE rolname IN ('md_wire_reader','md_wire_free','md_wire_owner')"
						sequence := 0
						drop := func(q, before string, want *fixture.Diagnostic, messages ...string) {
							t.Helper()
							notices = nil
							var r *pgconn.Result
							if prepared {
								scalar(targets, before, 20)
								sequence++
								name := fmt.Sprintf("md_wire_drop_%d", sequence)
								if _, err := conn.Prepare(f.Ctx, name, q, nil); err != nil {
									t.Fatal("quiet wire Prepare", err)
								}
								roleDropNotices(t, notices)
								scalar(targets, before, 20)
								r = conn.ExecPrepared(f.Ctx, name, nil, nil, nil).Read()
							} else {
								r = simple(q)
							}
							if want != nil {
								fixture.AssertDiagnostic(t, r.Err, want)
							}
							if want == nil && (r.Err != nil || r.CommandTag.String() != "DROP ROLE" || r.CommandTag.RowsAffected() != 0 || len(r.Rows) != 0 || len(r.FieldDescriptions) != 0) {
								t.Fatalf("%s: completion=%#v", q, r)
							}
							if conn.TxStatus() != 'I' {
								t.Fatalf("%s: transaction status=%c want I", q, conn.TxStatus())
							}
							roleDropNotices(t, notices, messages...)
						}
						fixture.State(t, simple("CREATE ROLE md_wire_keep").Err, "")
						for _, tc := range []struct {
							targets, before string
							messages        []string
						}{
							{"md_wire_reader", "1", nil},
							{"md_wire_absent", "0", []string{`role "md_wire_absent" does not exist, skipping`}},
							{"md_wire_missing_a,md_wire_reader,md_wire_missing_b", "1", []string{`role "md_wire_missing_a" does not exist, skipping`, `role "md_wire_missing_b" does not exist, skipping`}},
						} {
							if tc.before == "1" {
								fixture.State(t, simple("CREATE ROLE md_wire_reader").Err, "")
							}
							drop("DROP "+kind+" IF EXISTS "+tc.targets, tc.before, nil, tc.messages...)
							scalar(targets, "0", 20)
							scalar("SELECT count(*) FROM pg_roles WHERE rolname='md_wire_keep'", "1", 20)
							scalar("SELECT count(*) FROM pg_roles WHERE rolname='md_wire_absent'", "0", 20)
						}
						for _, q := range []string{"CREATE ROLE md_wire_free", "CREATE ROLE md_wire_owner", "CREATE TABLE md_wire_owned(id INT)", "INSERT INTO md_wire_owned VALUES(7)", "ALTER TABLE md_wire_owned OWNER TO md_wire_owner"} {
							fixture.State(t, simple(q).Err, "")
						}
						want := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "2BP01", Message: `role "md_wire_owner" cannot be dropped because some objects depend on it`, Detail: "owner of table md_wire_owned"}
						drop("DROP "+kind+" IF EXISTS md_wire_missing_a,md_wire_free,md_wire_owner,md_wire_missing_b", "2", &want, `role "md_wire_missing_a" does not exist, skipping`, `role "md_wire_missing_b" does not exist, skipping`)
						scalar(targets, "2", 20)
						scalar("SELECT count(*) FROM pg_roles WHERE rolname='md_wire_keep'", "1", 20)
						scalar("SELECT id FROM md_wire_owned", "7", 23)
					})
				}
			})
		}
	}
}
