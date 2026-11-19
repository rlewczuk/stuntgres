package pgsession

import "bytes"

type sentMessage struct {
	tag  byte
	body []byte
}

// testTransport records backend messages. A non-nil conn makes Send write the
// framed message to it instead (step 15).
type testTransport struct {
	sent     []sentMessage
	sendErr  error
	flushes  int
	fatals   int
	messages chan Message
	released chan []byte
	ended    chan error
}

func (t *testTransport) Send(tag byte, body []byte) error {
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
