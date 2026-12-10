package pgserver

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"stuntgres/internal/pgsession"
	"stuntgres/internal/serverref"
	"stuntgres/internal/sqlstate"
)

func TestServerReferenceCancelOrdering(t *testing.T) {
	h := newProtocolFatalHarness(t)
	c := h.client
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	addr := listener.Addr().(*net.TCPAddr)
	conf := &serverref.Config{Host: addr.IP.String(), Port: strconv.Itoa(addr.Port)}

	forward, reference := net.Pipe()
	defer reference.Close()
	defer forward.Close()
	if err := reference.SetDeadline(time.Now().Add(testLiveness)); err != nil {
		t.Fatal(err)
	}
	writer := &signalObservedConn{Conn: forward, entered: make(chan struct{})}
	const referencePID = 412
	key := []byte{1, 2, 3, 4}
	c.reference = &referenceForwarder{
		config: conf, timeout: testLiveness, changed: make(chan struct{}, 1),
		readerDone: make(chan struct{}), warn: func(string, ...any) {},
		session: &referenceSession{
			conn: writer, reader: bufio.NewReader(writer), writer: bufio.NewWriter(writer), pid: referencePID, key: key,
		},
	}
	go c.reference.read()

	cancel := func() {
		t.Helper()
		packet := appendInt32(nil, uint32(12+c.keyLength))
		packet = appendInt32(packet, cancelRequestCode)
		packet = appendInt32(packet, c.id)
		packet = append(packet, c.key[:c.keyLength]...)
		socket := framingInput(packet)
		request := &client{server: c.server, socket: socket, wire: newWire(socket)}
		if admitted, err := request.startup(); admitted || err != nil {
			t.Fatalf("CancelRequest admitted=%t, err=%v", admitted, err)
		}
	}
	h.start()
	const query = "SELECT pg_sleep(600)"
	h.query(t, query)
	embeddedWait(t, writer.entered)

	// net.Pipe cannot finish the forward until the reference reads it. A
	// synchronous CancelRequest here must not reach an idle reference.
	cancel()
	// Queue a marker after startup returned. Any earlier reference cancel has
	// already connected to this listener and must be ahead of the marker.
	const marker = "after cancel"
	markerConn, err := net.DialTimeout("tcp4", conf.Address(), testLiveness)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.WriteString(markerConn, marker)
	closeErr := markerConn.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write observation marker: %v, close: %v", err, closeErr)
	}
	if got := readReferenceCancelSocket(t, listener); string(got) != marker {
		t.Fatalf("CancelRequest reached the reference before Query was forwarded: %x", got)
	}

	message, err := newWire(reference).readMessage(nil)
	if err != nil || message.Tag != 'Q' || string(message.Body) != query+"\x00" {
		t.Fatalf("forwarded query frame = %c %q, %v", message.Tag, message.Body, err)
	}
	embeddedUntil(t, func() bool {
		activity := c.db.engine.Statistics.CaptureActivities()[c.session.SessionToken]
		return activity.Active && activity.Query == query && activity.WaitType == "Timeout" && activity.Wait == "PgSleep"
	})
	cancel()
	want := appendInt32(appendInt32(appendInt32(nil, 16), cancelRequestCode), referencePID)
	want = append(want, key...)
	if got := readReferenceCancelSocket(t, listener); !bytes.Equal(got, want) {
		t.Fatalf("reference CancelRequest = %x, want %x", got, want)
	}
	// The production forwarder waits for the reference cycle's terminal frame
	// before releasing the native ReadyForQuery.
	canceled := pgsession.DiagnosticBody(sqlstate.Error{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014",
		Message: "canceling statement due to user request",
	}, "ERROR")
	response := framingPacket('E', uint32(4+len(canceled)), canceled)
	response = append(response, framingPacket('Z', 5, []byte{'I'})...)
	if n, err := reference.Write(response); n != len(response) || err != nil {
		t.Fatalf("reference cancel response wrote %d/%d bytes: %v", n, len(response), err)
	}
	tag, body := h.readFrame(t)
	if tag == 'T' {
		tag, body = h.readFrame(t)
	}
	fields := framingFields(t, body)
	if tag != 'E' || fields['C'] != "57014" || fields['M'] != "canceling statement due to user request" {
		t.Fatalf("native cancel result = %c %v", tag, fields)
	}
	seen := make(map[string]bool)
	for {
		tag, body := h.readFrame(t)
		if tag == 'Z' && string(body) == "I" {
			break
		}
		if tag != 'S' {
			t.Fatalf("expected ParameterStatus or idle ReadyForQuery after cancellation, got %c %x", tag, body)
		}
		nameBytes, framedValue, hasName := bytes.Cut(body, []byte{0})
		value, remainder, hasValue := bytes.Cut(framedValue, []byte{0})
		name := string(nameBytes)
		want, known := c.session.Setting(name)
		switch name {
		case "session_authorization":
			want, known = c.user, true
		case "is_superuser":
			want, known = "on", true
		}
		if !hasName || !hasValue || len(remainder) != 0 || !known || string(value) != want || seen[name] {
			t.Fatalf("unexpected ParameterStatus %q, want %s=%q once", body, name, want)
		}
		seen[name] = true
	}
}

func readReferenceCancelSocket(t *testing.T, listener *net.TCPListener) []byte {
	t.Helper()
	if err := listener.SetDeadline(time.Now().Add(testLiveness)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(testLiveness)); err != nil {
		t.Fatal(err)
	}
	packet, err := io.ReadAll(io.LimitReader(conn, 17))
	if err != nil {
		t.Fatal(err)
	}
	return packet
}
