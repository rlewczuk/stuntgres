//go:build linux

package spq

import (
	"bytes"
	"strings"
	"testing"
)

func dumpRows(t *testing.T, c *Conn, want [][2]string) {
	t.Helper()
	r := controlResult(t, c, "SELECT a,b FROM t ORDER BY a")
	if r.Status() != TuplesOK || r.NTuples() != len(want) || r.NFields() != 2 {
		t.Fatalf("rows: status=%v rows=%d fields=%d error=%s", r.Status(), r.NTuples(), r.NFields(), c.ErrorMessage())
	}
	for i, row := range want {
		for j, expected := range row {
			v, null := r.Value(i, j)
			if null || string(v) != expected {
				t.Fatalf("row %d field %d: value=%q null=%v want=%q", i, j, v, null, expected)
			}
		}
	}
}

func dumpFixture(t *testing.T, c *Conn) []byte {
	t.Helper()
	controlCommand(t, c, "create table t(a int primary key, b text)", "CREATE TABLE")
	controlCommand(t, c, "INSERT INTO t VALUES (1,'one'),(2,'two')", "INSERT 0 2")
	dump, ok := c.Dump()
	if !ok || len(dump) == 0 || !bytes.Contains(dump, []byte("CREATE TABLE")) {
		t.Fatalf("Dump: ok=%v bytes=%q error=%s", ok, dump, c.ErrorMessage())
	}
	return dump
}

func TestSPQDumpRestore(t *testing.T) {
	host := testHost(t)
	// Open postgres first: a cluster-first engine is not the app engine.
	other := Connect("host=" + host + " dbname=postgres user=alice")
	t.Cleanup(other.Close)
	if other.Status() != ConnectionOK {
		t.Fatal(other.ErrorMessage())
	}
	controlCommand(t, other, "CREATE TABLE dump_other_marker(v int)", "CREATE TABLE")
	controlCommand(t, other, "INSERT INTO dump_other_marker VALUES (44)", "INSERT 0 1")
	c, peer := openTestAt(t, host), openTestAt(t, host)
	dump := dumpFixture(t, c)
	controlFailure(t, other, "SELECT a,b FROM t", "42P01", `relation "t" does not exist`)
	controlScalar(t, other, "SELECT v FROM dump_other_marker", "44")
	controlCommand(t, c, "DROP TABLE t", "DROP TABLE")
	if !c.Restore(dump) {
		t.Fatal(c.ErrorMessage())
	}
	dumpRows(t, c, [][2]string{{"1", "one"}, {"2", "two"}})
	dumpRows(t, peer, [][2]string{{"1", "one"}, {"2", "two"}})
	controlScalar(t, other, "SELECT v FROM dump_other_marker", "44")
	controlFailure(t, c, "SELECT v FROM dump_other_marker", "42P01", `relation "dump_other_marker" does not exist`)
	controlFailure(t, other, "SELECT a,b FROM t", "42P01", `relation "t" does not exist`)

	independent := testHost(t)
	dst, dstPeer := openTestAt(t, independent), openTestAt(t, independent)
	controlFailure(t, dst, "SELECT a,b FROM t", "42P01", `relation "t" does not exist`)
	if !dst.Restore(dump) {
		t.Fatal(dst.ErrorMessage())
	}
	dumpRows(t, dst, [][2]string{{"1", "one"}, {"2", "two"}})
	dumpRows(t, dstPeer, [][2]string{{"1", "one"}, {"2", "two"}})
	controlFailure(t, dst, "SELECT v FROM dump_other_marker", "42P01", `relation "dump_other_marker" does not exist`)
}

func TestSPQRestoreInvalid(t *testing.T) {
	host := testHost(t)
	c, peer := openTestAt(t, host), openTestAt(t, host)
	dump := dumpFixture(t, c)
	if c.Restore([]byte("garbage;")) || !strings.Contains(c.ErrorMessage(), "syntax error") {
		t.Fatalf("malformed Restore: %q", c.ErrorMessage())
	}
	dumpRows(t, c, [][2]string{{"1", "one"}, {"2", "two"}})
	dumpRows(t, peer, [][2]string{{"1", "one"}, {"2", "two"}})

	controlCommand(t, c, "DELETE FROM t", "DELETE 2")
	controlCommand(t, c, "INSERT INTO t VALUES (9,'keep')", "INSERT 0 1")
	// Valid syntax must reach replay failure after the dump's CREATE/INSERT prefix.
	invalid := append(append([]byte(nil), dump...), []byte("\nINSERT INTO t(a,b) VALUES (1,'duplicate');\n")...)
	if c.Restore(invalid) || !strings.Contains(c.ErrorMessage(), "duplicate key value violates unique constraint") {
		t.Fatalf("duplicate-prefix Restore: %q", c.ErrorMessage())
	}
	dumpRows(t, c, [][2]string{{"9", "keep"}})
	dumpRows(t, peer, [][2]string{{"9", "keep"}})
}

func TestSPQDumpPreconditions(t *testing.T) {
	t.Run("transaction_and_error_clearing", func(t *testing.T) {
		c := openTest(t)
		dumpFixture(t, c)
		controlCommand(t, c, "BEGIN", "BEGIN")
		dump, ok := c.Dump()
		if !ok || len(dump) == 0 {
			t.Fatalf("Dump in transaction: ok=%v bytes=%q error=%s", ok, dump, c.ErrorMessage())
		}
		if c.Restore(dump) || c.ErrorMessage() != "cannot reset or restore the database inside a transaction block\n" {
			t.Fatalf("Restore in transaction: %q", c.ErrorMessage())
		}
		// No intervening query: the successful control itself must clear the error.
		if got, ok := c.Dump(); !ok || len(got) == 0 || c.ErrorMessage() != "" {
			t.Fatalf("Dump clearing error: ok=%v bytes=%q error=%q", ok, got, c.ErrorMessage())
		}
		controlCommand(t, c, "ROLLBACK", "ROLLBACK")
		if got, ok := c.Dump(); !ok || len(got) == 0 || c.ErrorMessage() != "" {
			t.Fatalf("Dump after rollback: ok=%v bytes=%q error=%q", ok, got, c.ErrorMessage())
		}
		controlScalar(t, c, "SELECT 1", "1")
	})
	t.Run("busy_precedes_transaction", func(t *testing.T) {
		c := openTest(t)
		busy := func() {
			t.Helper()
			// Separate pending queries preserve exact diagnostics despite active-command
			// error accumulation; each rejected control must leave its query intact.
			for _, restore := range []bool{false, true} {
				sql := "SELECT 1"
				if !c.SendQuery(&sql) {
					t.Fatal(c.ErrorMessage())
				}
				if restore {
					if c.Restore(nil) {
						t.Fatal("busy Restore succeeded")
					}
				} else if dump, ok := c.Dump(); ok || dump != nil {
					t.Fatalf("busy Dump: ok=%v bytes=%q", ok, dump)
				}
				if c.ErrorMessage() != "cannot reset, dump or restore the database while a command is in progress\n" {
					t.Fatalf("busy restore=%v: %q", restore, c.ErrorMessage())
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
		}
		busy()
		controlCommand(t, c, "BEGIN", "BEGIN")
		busy()
		controlCommand(t, c, "ROLLBACK", "ROLLBACK")
		controlScalar(t, c, "SELECT 1", "1")
	})
	t.Run("closed", func(t *testing.T) {
		for _, restore := range []bool{false, true} {
			c := openTest(t)
			sql := "SELECT 1"
			if !c.SendQuery(&sql) {
				t.Fatal(c.ErrorMessage())
			}
			c.Close()
			if restore {
				if c.Restore(nil) || c.ErrorMessage() != "no connection to the server\n" {
					t.Fatalf("closed Restore: %q", c.ErrorMessage())
				}
			} else if dump, ok := c.Dump(); ok || dump != nil || c.ErrorMessage() != "no connection to the server\n" {
				t.Fatalf("closed Dump: ok=%v bytes=%q error=%q", ok, dump, c.ErrorMessage())
			}
		}
	})
}
