package pgsession

import (
	"bytes"
	"encoding/binary"
	"net"
	"sync"
)

type sentMessage struct {
	tag  byte
	body []byte
}

// testTransport records backend bodies or writes real frames to conn.
// entered observes the first actual connection write while the peer reads nothing.
type testTransport struct {
	sent     []sentMessage
	sendErr  error
	flushes  int
	fatals   int
	messages chan Message
	released chan []byte
	ended    chan error
	conn     net.Conn
	entered  chan struct{}
	once     sync.Once
}

func (t *testTransport) Send(tag byte, body []byte) error {
	if t.conn != nil {
		var header [5]byte
		header[0] = tag
		binary.BigEndian.PutUint32(header[1:], uint32(len(body)+4))
		t.once.Do(func() { close(t.entered) })
		if _, err := t.conn.Write(header[:]); err != nil {
			return err
		}
		_, err := t.conn.Write(body)
		return err
	}
	if t.sendErr != nil {
		return t.sendErr
	}
	t.sent = append(t.sent, sentMessage{tag, bytes.Clone(body)})
	return nil
}
func (t *testTransport) Flush() error             { t.flushes++; return nil }
func (t *testTransport) BeginFatal() error        { t.fatals++; return nil }
func (t *testTransport) Messages() <-chan Message { return t.messages }
func (t *testTransport) Ended() <-chan error      { return t.ended }
func (t *testTransport) Release(m Message) {
	if t.released != nil {
		t.released <- m.Body
	}
}
