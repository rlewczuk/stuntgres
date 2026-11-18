package pgserver

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"

	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

const (
	maxStartupLength      = 10000 + 4 // Released limit excludes the startup length word.
	maxMessageLength      = pgsession.MaxMessageLength
	maxSmallMessageLength = 10000
)

type frontendMessage struct {
	tag  byte
	body []byte
}

// wireCodec has one reader and one serial writer. It never owns engine leases;
// callers must release them before writing results to the socket.
type wireCodec struct {
	reader        *bufio.Reader
	writer        *bufio.Writer
	startup       []byte
	authenticated bool
	capture       *queryCapture        // nil unless query.log is enabled
	readScratch   [8192]byte           // Sole reader's fulfilled-byte growth scratch.
	text          *pgsession.TextCodec // set by newWire; replaced by the session's codec after start
}

func newWire(conn net.Conn) *wireCodec {
	return &wireCodec{reader: bufio.NewReader(conn), writer: bufio.NewWriter(conn), text: new(pgsession.TextCodec)}
}

func framingError(code, message string) error {
	return &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: message}
}

// Lost outer framing is a silent connection retirement, not a SQL diagnostic.
var errInvalidFrame = errors.New("invalid frontend message length")

func frameLength(header []byte, minimum, maximum uint32) (int, error) {
	length := binary.BigEndian.Uint32(header)
	if length < minimum || length > maximum {
		return 0, errInvalidFrame
	}
	return int(length) - 4, nil
}

// readBody grows only after bytes arrive, never from an untrusted announcement.
func (w *wireCodec) readBody(buffer []byte, length int) ([]byte, error) {
	buffer = buffer[:0]
	for len(buffer) < length {
		n := min(length-len(buffer), len(w.readScratch))
		if cap(buffer)-len(buffer) >= n {
			start := len(buffer)
			buffer = buffer[:start+n]
			got, err := io.ReadFull(w.reader, buffer[start:])
			if err != nil {
				return buffer[:start+got], err
			}
		} else {
			got, err := io.ReadFull(w.reader, w.readScratch[:n])
			buffer = append(buffer, w.readScratch[:got]...)
			if err != nil {
				return buffer, err
			}
		}
	}
	return buffer, nil
}

func (w *wireCodec) readStartup() ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(w.reader, header[:]); err != nil {
		return nil, err
	}
	length, err := frameLength(header[:], 8, maxStartupLength)
	if err != nil {
		return nil, err
	}
	w.startup, err = w.readBody(w.startup, length)
	return w.startup, err
}

func (w *wireCodec) readMessage(buffer []byte) (frontendMessage, error) {
	tag, err := w.reader.ReadByte()
	if err != nil {
		return frontendMessage{}, err
	}
	if !knownFrontendTag(tag) && tag != 'X' && !(tag == 'p' && !w.authenticated) {
		return frontendMessage{}, framingError("08P01", fmt.Sprintf("invalid frontend message type %d", tag))
	}
	maximum := uint32(maxSmallMessageLength)
	switch tag {
	case 'P', 'B', 'Q', 'F', 'd':
		maximum = maxMessageLength
	}
	var header [4]byte
	if _, err := io.ReadFull(w.reader, header[:]); err != nil {
		return frontendMessage{}, err
	}
	length, err := frameLength(header[:], 4, maximum)
	if err != nil {
		return frontendMessage{}, err
	}
	buffer, err = w.readBody(buffer, length)
	if err != nil {
		return frontendMessage{}, err
	}
	return frontendMessage{tag: tag, body: buffer}, nil
}

func (w *wireCodec) send(tag byte, body []byte) error {
	if len(body) > maxMessageLength-4 {
		return framingError("54000", "message exceeds maximum allowed length")
	}
	w.capture.backend(tag, body)
	var header [5]byte
	header[0] = tag
	binary.BigEndian.PutUint32(header[1:], uint32(len(body)+4))
	if _, err := w.writer.Write(header[:]); err != nil {
		return err
	}
	_, err := w.writer.Write(body)
	return err
}

func (w *wireCodec) flush() error { return w.writer.Flush() }

func (w *wireCodec) errorResponse(err error, fatal bool) error {
	body, e := w.text.ErrorBody(err, fatal)
	if e != nil {
		return e
	}
	return w.send('E', body)
}

func (w *wireCodec) notice(d sqlstate.Error) error {
	body, err := w.text.NoticeBody(d)
	if err != nil {
		return err
	}
	return w.send('N', body)
}

func appendInt16(body []byte, value int16) []byte {
	return binary.BigEndian.AppendUint16(body, uint16(value))
}

func appendInt32(body []byte, value uint32) []byte {
	return binary.BigEndian.AppendUint32(body, value)
}

func appendString(body []byte, value string) []byte {
	body = append(body, value...)
	return append(body, 0)
}
