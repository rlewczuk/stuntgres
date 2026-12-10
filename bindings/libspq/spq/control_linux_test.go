//go:build linux

package spq

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/sqlstate"
)

func controlResult(t *testing.T, c *Conn, sql string) *Result {
	t.Helper()
	if !c.SendQuery(&sql) {
		t.Fatalf("%q: SendQuery: %s", sql, c.ErrorMessage())
	}
	rs := collect(t, c)
	if len(rs) != 1 {
		t.Fatalf("%q: got %d results, want 1", sql, len(rs))
	}
	if c.async != asyncIdle || c.cmdActive {
		t.Fatalf("%q: command did not drain to idle", sql)
	}
	return rs[0]
}

func controlCommand(t *testing.T, c *Conn, sql, tag string) {
	t.Helper()
	r := controlResult(t, c, sql)
	if r.Status() != CommandOK || r.CmdStatus() != tag || r.NTuples() != 0 {
		t.Fatalf("%q: status=%v tag=%q rows=%d error=%s", sql, r.Status(), r.CmdStatus(), r.NTuples(), c.ErrorMessage())
	}
}

func controlScalar(t *testing.T, c *Conn, sql, want string) {
	t.Helper()
	r := controlResult(t, c, sql)
	v, null := r.Value(0, 0)
	if r.Status() != TuplesOK || r.NTuples() != 1 || r.NFields() != 1 || null || string(v) != want || r.CmdStatus() != "SELECT 1" {
		t.Fatalf("%q: status=%v rows=%d fields=%d value=%q null=%v tag=%q error=%s", sql, r.Status(), r.NTuples(), r.NFields(), v, null, r.CmdStatus(), c.ErrorMessage())
	}
}

func controlFailure(t *testing.T, c *Conn, sql, code, message string) {
	t.Helper()
	r := controlResult(t, c, sql)
	gotCode, hasCode := r.ErrorField('C')
	gotMessage, hasMessage := r.ErrorField('M')
	if r.Status() != FatalError || r.NTuples() != 0 || !hasCode || gotCode != code || !hasMessage || gotMessage != message {
		t.Fatalf("%q: status=%v rows=%d SQLSTATE=%q (%v) message=%q (%v)", sql, r.Status(), r.NTuples(), gotCode, hasCode, gotMessage, hasMessage)
	}
}

func TestSPQDropCluster(t *testing.T) {
	host := testHost(t)
	if err := DropCluster(host, ""); err != nil {
		t.Fatalf("unused cluster: %v", err)
	}
	c := openTestAt(t, host)
	controlCommand(t, c, "CREATE TABLE control_drop(v int)", "CREATE TABLE")
	controlCommand(t, c, "INSERT INTO control_drop VALUES (11)", "INSERT 0 1")
	want := fmt.Sprintf("cluster %q has 1 open connections", host+":5432")
	for _, pair := range [][2]string{{host, ""}, {host, "5432"}, {host + ",ignored", "5432,6000"}, {host, ",6000"}} {
		if err := DropCluster(pair[0], pair[1]); err == nil || err.Error() != want {
			t.Fatalf("DropCluster(%q, %q)=%v, want %q", pair[0], pair[1], err, want)
		}
	}
	if err := DropCluster(host, "6000"); err != nil {
		t.Fatalf("different port: %v", err)
	}
	controlScalar(t, c, "SELECT v FROM control_drop", "11")
	l, done := c.link.Load(), c.cancelDone
	fds := []int{c.in.appFD, c.in.workFD, int(c.cancelR.Fd()), c.cancelW}
	c.Close()
	transportRetired(t, c, l, done)
	transportBadFDs(t, fds...)
	if t.Failed() {
		t.Fatal("teardown must complete before dropping cluster")
	}
	if err := DropCluster(host, ""); err != nil {
		t.Fatal(err)
	}
	fresh := openTestAt(t, host)
	controlFailure(t, fresh, "SELECT v FROM control_drop", "42P01", `relation "control_drop" does not exist`)
	fresh.Close()
	if err := DropCluster(host, "5432"); err != nil {
		t.Fatal(err)
	}
}

func TestSPQResetDatabase(t *testing.T) {
	t.Run("retention_and_peer_fence", func(t *testing.T) {
		host := testHost(t)
		a, b := openTestAt(t, host), openTestAt(t, host)
		p := Connect("host=" + host + " dbname=postgres user=alice")
		t.Cleanup(p.Close)
		if p.Status() != ConnectionOK {
			t.Fatal(p.ErrorMessage())
		}
		controlCommand(t, a, "CREATE TABLE control_keep(v int)", "CREATE TABLE")
		controlCommand(t, a, "INSERT INTO control_keep VALUES (11)", "INSERT 0 1")
		controlCommand(t, a, "CREATE TEMP TABLE control_temp(v int)", "CREATE TABLE")
		controlCommand(t, a, "INSERT INTO control_temp VALUES (22)", "INSERT 0 1")
		controlCommand(t, a, "PREPARE control_stmt AS SELECT 33", "PREPARE")
		controlCommand(t, a, "CREATE ROLE control_retained_role", "CREATE ROLE")
		controlCommand(t, p, "CREATE TABLE control_other(v int)", "CREATE TABLE")
		controlCommand(t, p, "INSERT INTO control_other VALUES (44)", "INSERT 0 1")
		controlCommand(t, b, "BEGIN", "BEGIN")
		controlScalar(t, b, "SELECT v FROM control_keep", "11")
		l := a.link.Load()
		es, sess, eng := l.es, l.sess, core.EngineOf(l.es)
		pid, socket := a.BackendPID(), a.Socket()
		if !a.ResetDatabase() {
			t.Fatal(a.ErrorMessage())
		}
		if a.Status() != ConnectionOK || a.link.Load() != l || l.es != es || l.sess != sess || core.EngineOf(l.es) != eng || a.BackendPID() != pid || a.Socket() != socket {
			t.Fatal("successful reset replaced connection/session/engine identity")
		}
		controlFailure(t, a, "SELECT v FROM control_keep", "42P01", `relation "control_keep" does not exist`)
		controlScalar(t, a, "SELECT v FROM control_temp", "22")
		controlScalar(t, a, "EXECUTE control_stmt", "33")
		controlScalar(t, p, "SELECT v FROM control_other", "44")
		controlScalar(t, a, "SELECT rolname FROM pg_roles WHERE rolname = 'control_retained_role'", "control_retained_role")
		for _, sql := range []string{"SELECT 1", "SELECT 2"} {
			controlFailure(t, b, sql, "XX000", "stuntgres: catalog replaced before publication")
		}
		controlCommand(t, b, "ROLLBACK", "ROLLBACK")
		controlScalar(t, b, "SELECT 1", "1")
		controlFailure(t, b, "SELECT v FROM control_keep", "42P01", `relation "control_keep" does not exist`)
	})

	t.Run("default_error_format", func(t *testing.T) {
		c := openTest(t)
		for _, verbosity := range []Verbosity{ErrorsTerse, ErrorsSQLState} {
			c.verbosity = verbosity
			c.errMsg = []byte("existing prefix\n")
			c.controlError(&sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "XX000", Message: "control failure", Detail: "control detail", Hint: "control hint"})
			if got, want := c.ErrorMessage(), "existing prefix\nERROR:  control failure\nDETAIL:  control detail\nHINT:  control hint\n"; got != want {
				t.Fatalf("verbosity %v: %q, want %q", verbosity, got, want)
			}
			c.errMsg = nil
			c.controlError(errors.New("control failure"))
			if got := c.ErrorMessage(); got != "control failure\n" {
				t.Fatalf("ordinary error: %q", got)
			}
		}
	})

	t.Run("failed_reset_atomicity", func(t *testing.T) {
		c := openTest(t)
		controlCommand(t, c, "CREATE TABLE control_atomic(v int)", "CREATE TABLE")
		controlCommand(t, c, "INSERT INTO control_atomic VALUES (55)", "INSERT 0 1")
		controlCommand(t, c, "BEGIN", "BEGIN")
		controlCommand(t, c, "INSERT INTO control_atomic VALUES (66)", "INSERT 0 1")
		prepared := true
		t.Cleanup(func() {
			if prepared {
				controlCommand(t, c, "ROLLBACK PREPARED 'control_reset_guard'", "ROLLBACK PREPARED")
			}
		})
		controlCommand(t, c, "PREPARE TRANSACTION 'control_reset_guard'", "PREPARE TRANSACTION")
		l := c.link.Load()
		es, sess, eng := l.es, l.sess, core.EngineOf(l.es)
		pid, socket := c.BackendPID(), c.Socket()
		c.verbosity = ErrorsSQLState
		if c.ResetDatabase() || c.ErrorMessage() != "stuntgres: cannot replace catalog while prepared transactions exist\n" {
			t.Fatalf("failed reset: %q", c.ErrorMessage())
		}
		if c.Status() != ConnectionOK || c.link.Load() != l || l.es != es || l.sess != sess || core.EngineOf(l.es) != eng || c.BackendPID() != pid || c.Socket() != socket {
			t.Fatal("failed reset changed connection/session/engine identity")
		}
		controlScalar(t, c, "SELECT v FROM control_atomic", "55")
		controlCommand(t, c, "ROLLBACK PREPARED 'control_reset_guard'", "ROLLBACK PREPARED")
		prepared = false
		controlScalar(t, c, "SELECT v FROM control_atomic", "55")
		if !c.ResetDatabase() {
			t.Fatal(c.ErrorMessage())
		}
		controlFailure(t, c, "SELECT v FROM control_atomic", "42P01", `relation "control_atomic" does not exist`)
	})
}

func TestSPQResetDatabasePreconditions(t *testing.T) {
	t.Run("closed", func(t *testing.T) {
		c := openTest(t)
		c.Close()
		if c.ResetDatabase() || c.ErrorMessage() != "no connection to the server\n" {
			t.Fatalf("closed: %q", c.ErrorMessage())
		}
	})
	t.Run("busy_and_transaction", func(t *testing.T) {
		c := openTest(t)
		busy := func() {
			t.Helper()
			sql := "SELECT 1"
			if !c.SendQuery(&sql) {
				t.Fatal(c.ErrorMessage())
			}
			if c.ResetDatabase() || c.ErrorMessage() != "cannot reset, dump or restore the database while a command is in progress\n" {
				t.Fatalf("busy: %q", c.ErrorMessage())
			}
			rs := collect(t, c)
			if len(rs) != 1 {
				t.Fatalf("busy command results=%d", len(rs))
			}
			v, null := rs[0].Value(0, 0)
			if rs[0].Status() != TuplesOK || rs[0].NTuples() != 1 || rs[0].NFields() != 1 || null || string(v) != "1" || rs[0].CmdStatus() != "SELECT 1" {
				t.Fatal("busy rejection damaged original SELECT result")
			}
		}
		busy()
		controlCommand(t, c, "BEGIN", "BEGIN")
		busy() // Busy takes precedence even while a transaction is active.
		if !c.controlReady(false) {
			t.Fatalf("shared read-only control helper rejected transaction: %s", c.ErrorMessage())
		}
		if c.controlReady(true) || c.ErrorMessage() != "cannot reset or restore the database inside a transaction block\n" {
			t.Fatalf("idle transaction helper: %q", c.ErrorMessage())
		}
		if c.ResetDatabase() || c.ErrorMessage() != "cannot reset or restore the database inside a transaction block\n" {
			t.Fatalf("transaction: %q", c.ErrorMessage())
		}
		controlCommand(t, c, "ROLLBACK", "ROLLBACK")
		controlScalar(t, c, "SELECT 1", "1")
	})
}

func TestSPQControlErrorDiagnosticFields(t *testing.T) {
	err := &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "42601",
		Message:             "NUL in SQL",
		Detail:              "control detail",
		Hint:                "control hint",
		Position:            "350",
		Context:             "PL/pgSQL function f() line 1",
	}

	gotControl := diagnosticFields(err, "", false)
	wantControl := []ErrorField{
		{'S', "ERROR"},
		{'V', "ERROR"},
		{'C', "42601"},
		{'M', "NUL in SQL"},
		{'D', "control detail"},
		{'H', "control hint"},
	}
	if !slices.Equal(gotControl, wantControl) {
		t.Fatalf("control diagnosticFields = %v, want %v", gotControl, wantControl)
	}

	c := &Conn{
		connProto:   connProto{clientEnc: 6},
		showContext: ShowContextAlways,
	}
	c.controlError(err)
	if got, want := c.ErrorMessage(), "ERROR:  NUL in SQL\nDETAIL:  control detail\nHINT:  control hint\n"; got != want {
		t.Fatalf("controlError = %q, want %q", got, want)
	}

	gotConn := diagnosticFields(err, "FATAL", true)
	wantConn := []ErrorField{
		{'S', "FATAL"},
		{'V', "FATAL"},
		{'C', "42601"},
		{'M', "NUL in SQL"},
		{'D', "control detail"},
		{'H', "control hint"},
		{'P', "350"},
		{'W', "PL/pgSQL function f() line 1"},
	}
	if !slices.Equal(gotConn, wantConn) {
		t.Fatalf("connection diagnosticFields = %v, want %v", gotConn, wantConn)
	}

	fc := &Conn{target: target{host: "localhost", port: "5432"}}
	fc.connectionFailure(err)
	wantConnMsg := "connection to server at \"localhost\", port 5432 failed: FATAL:  NUL in SQL at character 350\nDETAIL:  control detail\nHINT:  control hint\nCONTEXT:  PL/pgSQL function f() line 1\n"
	if got := fc.ErrorMessage(); got != wantConnMsg {
		t.Fatalf("connectionFailure = %q, want %q", got, wantConnMsg)
	}
}
