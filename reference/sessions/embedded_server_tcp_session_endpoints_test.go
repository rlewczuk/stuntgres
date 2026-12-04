package reference_test

import (
	"context"
	"database/sql"
	"net"
	"net/netip"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	tcpSessionEndpointsSQL  = "SELECT inet_client_addr(), inet_client_port(), inet_server_addr(), inet_server_port()"
	tcpSessionEndpointsHeld = "held_session_endpoints"
)

func TestReferenceEmbeddedServerTCPSessionEndpoints(t *testing.T) {
	cfg := embeddedConfig()
	cfg.Listen = "0.0.0.0:0"
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, backend := range f.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			if backend.DialFunc == nil {
				// The published Docker port can translate both socket endpoints.
				ip, err := fixture.Container.ContainerIP(f.Ctx)
				if err != nil {
					t.Fatalf("oracle container IP: %v", err)
				}
				b := backend
				u := tcpSessionEndpointURL(t, b.DSN)
				u.Host = net.JoinHostPort(ip, "5432")
				b.DSN = u.String()
				a, peer := embeddedConnect(t, f.Ctx, b, false), embeddedConnect(t, f.Ctx, b, false)
				assertTCPSessionEndpoints(t, f.Ctx, a, peer, 4)
				return
			}
			t.Run("wildcard_ipv4", func(t *testing.T) {
				b := backend
				u := tcpSessionEndpointURL(t, b.DSN)
				// A second IPv4 loopback address makes swapped client/server IPs observable.
				u.Host = net.JoinHostPort("127.0.0.2", u.Port())
				b.DSN = u.String()
				a, peer := embeddedConnect(t, f.Ctx, b, false), embeddedConnect(t, f.Ctx, b, false)
				t.Run("pipe", func(t *testing.T) {
					pipe := embeddedConnect(t, f.Ctx, b, true)
					var absent [2]netip.AddrPort
					assertWireSessionEndpoints(t, f.Ctx, pipe, absent, tcpSessionEndpointsSQL, pgx.QueryExecModeSimpleProtocol)
					prepareWireSessionEndpoints(t, f.Ctx, pipe)
					assertWireSessionEndpoints(t, f.Ctx, pipe, absent, tcpSessionEndpointsHeld)
				})
				remote := assertTCPSessionEndpoints(t, f.Ctx, a, peer, 4)
				redialSQLSessionEndpoint(t, f.Ctx, a, b, remote)
			})
			t.Run("ipv6", func(t *testing.T) {
				cfg := embeddedConfig()
				cfg.Listen = "[::1]:0"
				s := embeddedStart(t, f.Ctx, cfg)
				b := embeddedEndpoint(t, s, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
				a, peer := embeddedConnect(t, f.Ctx, b, false), embeddedConnect(t, f.Ctx, b, false)
				assertTCPSessionEndpoints(t, f.Ctx, a, peer, 6)
			})
		})
	}
	t.Run("driver", func(t *testing.T) {
		assertDriverSessionEndpointNulls(t, f.Ctx)
	})
}

func tcpSessionEndpointURL(t *testing.T, dsn string) *url.URL {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func tcpSessionSocketEndpoints(t *testing.T, c *pgx.Conn, family int) [2]netip.AddrPort {
	t.Helper()
	var endpoints [2]netip.AddrPort
	socket := c.PgConn().Conn()
	for i, addr := range [2]net.Addr{socket.LocalAddr(), socket.RemoteAddr()} {
		tcp, ok := addr.(*net.TCPAddr)
		if !ok {
			t.Fatalf("socket endpoint %d has type %T, want *net.TCPAddr", i, addr)
		}
		ap := tcp.AddrPort()
		ip := ap.Addr().Unmap().WithZone("")
		if family == 4 && !ip.Is4() || family == 6 && !ip.Is6() || ap.Port() == 0 {
			t.Fatalf("socket endpoint %d is %v, want IPv%d with a nonzero port", i, ap, family)
		}
		endpoints[i] = netip.AddrPortFrom(ip, ap.Port())
	}
	return endpoints
}

func assertTCPSessionEndpoints(t *testing.T, ctx context.Context, a, b *pgx.Conn, family int) netip.AddrPort {
	t.Helper()
	wantA, wantB := tcpSessionSocketEndpoints(t, a, family), tcpSessionSocketEndpoints(t, b, family)
	if family == 4 && (wantA[0].Addr() == wantA[1].Addr() || wantB[0].Addr() == wantB[1].Addr()) {
		t.Fatalf("IPv4 witness needs distinct client and server addresses: %v, %v", wantA, wantB)
	}
	if wantA[0].Port() == wantB[0].Port() {
		t.Fatalf("both live sessions have client port %d", wantA[0].Port())
	}
	assertWireSessionEndpoints(t, ctx, a, wantA, tcpSessionEndpointsSQL, pgx.QueryExecModeSimpleProtocol)
	assertWireSessionEndpoints(t, ctx, b, wantB, tcpSessionEndpointsSQL, pgx.QueryExecModeSimpleProtocol)
	prepareWireSessionEndpoints(t, ctx, a)
	prepareWireSessionEndpoints(t, ctx, b)
	assertWireSessionEndpoints(t, ctx, a, wantA, tcpSessionEndpointsHeld)
	assertWireSessionEndpoints(t, ctx, b, wantB, tcpSessionEndpointsHeld)
	assertWireSessionEndpoints(t, ctx, a, wantA, tcpSessionEndpointsHeld)
	return wantA[1]
}

func prepareWireSessionEndpoints(t *testing.T, ctx context.Context, c *pgx.Conn) {
	t.Helper()
	if _, err := c.Prepare(ctx, tcpSessionEndpointsHeld, tcpSessionEndpointsSQL); err != nil {
		t.Fatalf("prepare session endpoints: %v", err)
	}
}

func assertWireSessionEndpoints(t *testing.T, ctx context.Context, c *pgx.Conn, want [2]netip.AddrPort, query string, args ...any) {
	t.Helper()
	rows, err := c.Query(ctx, query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	fields := rows.FieldDescriptions()
	oids := [...]uint32{pgtype.InetOID, pgtype.Int4OID, pgtype.InetOID, pgtype.Int4OID}
	if len(fields) != len(oids) {
		t.Fatalf("%s: got %d fields, want %d", query, len(fields), len(oids))
	}
	for i, oid := range oids {
		if fields[i].DataTypeOID != oid {
			t.Fatalf("%s: field %d OID %d, want %d", query, i, fields[i].DataTypeOID, oid)
		}
	}
	if !rows.Next() {
		t.Fatalf("%s: missing endpoint row: %v", query, rows.Err())
	}
	var addresses [2]netip.Prefix
	var ports [2]pgtype.Int4
	if err := rows.Scan(&addresses[0], &ports[0], &addresses[1], &ports[1]); err != nil {
		t.Fatalf("%s: scan endpoints: %v", query, err)
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("%s: trailing endpoint row or error: %v", query, rows.Err())
	}
	for i, endpoint := range want {
		var addr netip.Prefix
		var port pgtype.Int4
		if endpoint.IsValid() {
			addr = netip.PrefixFrom(endpoint.Addr(), endpoint.Addr().BitLen())
			port = pgtype.Int4{Int32: int32(endpoint.Port()), Valid: true}
		}
		if addresses[i] != addr || ports[i] != port {
			t.Fatalf("%s: endpoint %d got (%v, %+v), want (%v, %+v)", query, i, addresses[i], ports[i], addr, port)
		}
	}
}

func redialSQLSessionEndpoint(t *testing.T, ctx context.Context, origin *pgx.Conn, b fixture.EmbeddedServerBackend, remote netip.AddrPort) {
	t.Helper()
	const authoritySQL = "SELECT host(inet_server_addr()) || ':' || inet_server_port()::text"
	var authority string
	if err := origin.QueryRow(ctx, authoritySQL, pgx.QueryExecModeSimpleProtocol).Scan(&authority); err != nil {
		t.Fatalf("SQL DSN authority: %v", err)
	}
	if authority != remote.String() {
		t.Fatalf("SQL DSN authority %q, want connected peer %q", authority, remote)
	}

	// The SQL address and port must lead back to the same live database.
	embeddedExec(t, ctx, origin, "CREATE TABLE tcp_endpoint_smoke (witness integer)")
	embeddedExec(t, ctx, origin, "INSERT INTO tcp_endpoint_smoke VALUES (42)")
	u := tcpSessionEndpointURL(t, b.DSN)
	u.Host = authority
	b.DSN = u.String()
	redial := embeddedConnect(t, ctx, b, false)
	embeddedInt(t, ctx, redial, "SELECT witness FROM tcp_endpoint_smoke", 42)
}

func assertDriverSessionEndpointNulls(t *testing.T, ctx context.Context) {
	t.Helper()
	connector, err := stuntgres.NewDriver().OpenConnector(t.Name())
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	check := func(rows *sql.Rows, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		columns, err := rows.ColumnTypes()
		types := [...]string{"INET", "INT4", "INET", "INT4"}
		if err != nil || len(columns) != len(types) {
			t.Fatalf("endpoint columns %v: %v", columns, err)
		}
		for i, want := range types {
			if got := columns[i].DatabaseTypeName(); got != want {
				t.Fatalf("endpoint column %d type %s, want %s", i, got, want)
			}
		}
		if !rows.Next() {
			t.Fatalf("missing endpoint row: %v", rows.Err())
		}
		var values [4]any
		if err := rows.Scan(&values[0], &values[1], &values[2], &values[3]); err != nil {
			t.Fatal(err)
		}
		for i, value := range values {
			if value != nil {
				t.Fatalf("endpoint column %d = %#v, want NULL", i, value)
			}
		}
		if rows.Next() || rows.NextResultSet() || rows.Err() != nil {
			t.Fatalf("trailing endpoint result or error: %v", rows.Err())
		}
	}
	check(c.QueryContext(ctx, tcpSessionEndpointsSQL))
	stmt, err := c.PrepareContext(ctx, tcpSessionEndpointsSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	check(stmt.QueryContext(ctx))
}
