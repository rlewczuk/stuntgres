package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/lib/pq"
	"stuntgres/reference/fixture"
)

// The healthy observer retains pq's authenticated SQL and parameterized reads.
// Disposable terminal witnesses use serverWire from authentication through EOF.
func statDatabaseWireClient(t *testing.T, f *fixture.ServerFixture, b fixture.Backend) *sql.Conn {
	t.Helper()
	connector, err := pq.NewConnector(f.DSNForDatabase(b, fixture.ServerSecondDatabase))
	if err != nil {
		t.Fatal(err)
	}
	pool := sql.OpenDB(connector)
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("close wire observer pool: %v", err)
		}
	})
	c, err := pool.Conn(f.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("return wire observer: %v", err)
		}
	})
	return c
}

type statDatabaseWireVector struct{ sessions, abandoned, fatal, killed, backends int64 }

func statDatabaseWireIdentity(t *testing.T, ctx context.Context, c *sql.Conn) {
	t.Helper()
	var name string
	var catalogOID, statisticsOID int64
	err := c.QueryRowContext(ctx, "SELECT current_database(),d.oid::bigint,s.datid::bigint FROM pg_catalog.pg_database d JOIN pg_catalog.pg_stat_database s ON s.datname=d.datname WHERE d.datname=current_database()").Scan(&name, &catalogOID, &statisticsOID)
	if err != nil || name != fixture.ServerSecondDatabase || catalogOID <= 0 || statisticsOID != catalogOID {
		t.Fatal("actual wire database attachment/catalog/statistics identity", name, catalogOID, statisticsOID, err)
	}
}

func statDatabaseWireRead(t *testing.T, ctx context.Context, c *sql.Conn) statDatabaseWireVector {
	t.Helper()
	var v statDatabaseWireVector
	if err := c.QueryRowContext(ctx, "SELECT sessions,sessions_abandoned,sessions_fatal,sessions_killed,numbackends FROM pg_stat_database WHERE datname=$1", fixture.ServerSecondDatabase).Scan(&v.sessions, &v.abandoned, &v.fatal, &v.killed, &v.backends); err != nil {
		t.Fatal(err)
	}
	return v
}
func statDatabaseWireAwait(t *testing.T, f *fixture.ServerFixture, c *sql.Conn, want statDatabaseWireVector) {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.Ctx, fixture.Liveness)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		got := statDatabaseWireRead(t, ctx, c)
		if got == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("wire terminal publication", got, want, ctx.Err())
		case <-tick.C:
		}
	}
}
func statDatabaseWireTerminate(t *testing.T, socket net.Conn) {
	t.Helper()
	// Keep the transport open until the server acknowledges Terminate with
	// EOF. An immediate client FIN can otherwise win before X is decoded.
	if err := socket.SetReadDeadline(time.Now().Add(fixture.Liveness)); err != nil {
		t.Fatal(err)
	}
	if _, err := socket.Write([]byte{'X', 0, 0, 0, 4}); err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	if n, err := socket.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatal("normal Terminate terminal EOF", n, err)
	}
}
func statDatabaseWireFatal(t *testing.T, socket net.Conn, code, message string) {
	t.Helper()
	if err := socket.SetReadDeadline(time.Now().Add(fixture.Liveness)); err != nil {
		t.Fatal(err)
	}
	var header [5]byte
	if _, err := io.ReadFull(socket, header[:]); err != nil {
		t.Fatal(err)
	}
	n := binary.BigEndian.Uint32(header[1:])
	if header[0] != 'E' || n < 4 || n > 1<<20 {
		t.Fatal("terminal ErrorResponse header", header)
	}
	body := make([]byte, int(n)-4)
	if _, err := io.ReadFull(socket, body); err != nil {
		t.Fatal(err)
	}
	fields, err := statDatabaseBufferedFields(body)
	if err != nil {
		t.Fatal("terminal diagnostic fields", err)
	}
	if fields['S'] != "FATAL" || fields['V'] != "FATAL" || fields['C'] != code || fields['M'] != message {
		t.Fatal("terminal diagnostic", fields)
	}
	var one [1]byte
	if n, err := socket.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatal("terminal EOF", n, err)
	}
}
func TestReferenceStatDatabaseWire(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			// Managed server databases own independent engines/catalogs. Observe
			// the target engine, not an unrelated primary engine's inventory.
			observer := statDatabaseWireClient(t, f, b)
			statDatabaseWireIdentity(t, f.Ctx, observer)
			if _, err := observer.ExecContext(f.Ctx, "SET stats_fetch_consistency=none"); err != nil {
				t.Fatal(err)
			}
			// Settle a real setup client outside measured wire deltas. The
			// baseline includes the observer and native provisioning client.
			dsn := f.DSNForDatabase(b, fixture.ServerSecondDatabase)
			setup := serverDial(t, dsn)
			setup.login(t, dsn, 196608)
			statDatabaseBufferedWireIdentity(t, setup)
			statDatabaseWireTerminate(t, setup)
			if err := setup.Close(); err != nil {
				t.Fatal(err)
			}
			setupSessions := int64(2) // Observer plus the retired setup client.
			if !b.PG {
				// database.provision uses one genuine public bootstrap session.
				setupSessions++
			}
			statDatabaseWireAwait(t, f, observer, statDatabaseWireVector{sessions: setupSessions, backends: 1})
			before := statDatabaseWireRead(t, f.Ctx, observer)
			for _, kind := range []string{"terminate", "eof", "protocol", "timeout", "administrator"} {
				t.Run(kind, func(t *testing.T) {
					w := serverDial(t, dsn)
					w.login(t, dsn, 196608)
					statDatabaseBufferedWireIdentity(t, w)
					want := before
					want.sessions++
					live := want
					live.backends++
					statDatabaseWireAwait(t, f, observer, live)
					closed := false
					switch kind {
					case "terminate":
						statDatabaseWireTerminate(t, w)
					case "eof":
						want.abandoned++
						if err := w.Close(); err != nil {
							t.Fatal(err)
						}
						closed = true
					case "protocol":
						want.fatal++
						w.send(t, []byte{'?'})
						statDatabaseWireFatal(t, w, "08P01", "invalid frontend message type 63")
					case "timeout":
						want.fatal++
						frames := w.query(t, "SET idle_session_timeout='10ms'")
						serverWantCode(t, frames, "")
						if len(frames) != 2 || frames[0].tag != 'C' || !bytes.Equal(frames[0].body, []byte("SET\x00")) || frames[1].tag != 'Z' || !bytes.Equal(frames[1].body, []byte{'I'}) {
							t.Fatal("timeout SET completion/idle ReadyForQuery", frames)
						}
						statDatabaseWireFatal(t, w, "57P05", "terminating connection due to idle-session timeout")
					case "administrator":
						want.killed++
						frames := w.query(t, "SELECT pg_backend_pid()")
						serverWantCode(t, frames, "")
						rows := serverValues(t, frames)
						if len(rows) != 1 || len(rows[0]) != 1 {
							t.Fatal("administrator victim PID row", rows)
						}
						pid, err := strconv.ParseInt(rows[0][0], 10, 64)
						if err != nil || pid <= 0 {
							t.Fatal("administrator victim positive PID", rows, err)
						}
						var signaled bool
						if err := observer.QueryRowContext(f.Ctx, "SELECT pg_terminate_backend($1,1000)", pid).Scan(&signaled); err != nil || !signaled {
							t.Fatal(signaled, err)
						}
						statDatabaseWireFatal(t, w, "57P01", "terminating connection due to administrator command")
					}
					if !closed {
						if err := w.Close(); err != nil {
							t.Fatal(err)
						}
					}
					statDatabaseWireAwait(t, f, observer, want)
					before = want
				})
			}
		})
	}
}
