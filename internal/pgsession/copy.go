package pgsession

import (
	"context"
	"errors"
	"fmt"
	"io"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

// The serial executor itself is the COPY stream. It borrows at most one reader
// buffer and returns it before receiving the next; no stream worker or queue.
type ProtocolCopy struct {
	session      *Session
	ctx          context.Context
	current      Message
	offset       int
	borrowed     bool
	ended        bool
	started      bool
	from         bool
	transportErr error
}

func (p *ProtocolCopy) release() {
	if p.borrowed {
		p.session.transport.Release(p.current)
		p.borrowed = false
		p.current = Message{}
		p.offset = 0
	}
}

// closeCommand releases operation/frame references on every exit. Inactive
// ordinary SQL only clears the borrowed operation context; COPY flags are
// initialized when the engine actually starts a new stream.
func (p *ProtocolCopy) closeCommand() {
	p.ctx = nil
	if !p.started && !p.borrowed && p.transportErr == nil {
		return
	}
	p.release()
	p.started = false
	p.transportErr = nil
}

// notices sends notices raised while a top-level DO block runs and flushes
// them, as PostgreSQL flushes each NoticeResponse. A socket failure is the
// command's transport error; a conversion failure fails the RAISE.
func (p *ProtocolCopy) notices(notices []sqlstate.Error) error {
	p.session.RefreshEncoding()
	for _, notice := range notices {
		if err := p.session.notice(notice); err != nil {
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) {
				p.transportErr = err
			}
			return err
		}
	}
	if err := p.session.transport.Flush(); err != nil {
		p.transportErr = err
		return err
	}
	return nil
}
func (p *ProtocolCopy) start(metadata core.CopyProtocolMetadata) error {
	p.release()
	p.ended = false
	p.transportErr = nil
	p.started = true
	p.from = metadata.From
	tag := byte('H')
	p.session.state = protocolCopyOut
	if metadata.From {
		tag = 'G'
		p.session.state = protocolCopyIn
	}
	body := []byte{byte(metadata.Format)}
	body = appendInt16(body, int16(len(metadata.ColumnFormats)))
	for _, format := range metadata.ColumnFormats {
		body = appendInt16(body, format)
	}
	if err := p.session.transport.Send(tag, body); err != nil {
		p.transportErr = err
		return err
	}
	if err := p.session.transport.Flush(); err != nil {
		p.transportErr = err
		return err
	}
	return nil
}
func (p *ProtocolCopy) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	for {
		if err := p.session.ctx.Err(); err != nil {
			return 0, err
		}
		select {
		case terminal := <-p.session.transport.Ended():
			return 0, terminal
		default:
		}
		operationDone := p.ctx.Done()
		if err := p.ctx.Err(); err != nil {
			if context.Cause(p.ctx) != session.UserCancelCause {
				return 0, err
			}
			// COPY receives complete frontend frames with logical user cancel
			// deferred. Only the engine's real record/conversion boundary may
			// consume that pending cause; this adapter never examines row bytes.
			operationDone = nil
		}
		if p.borrowed && p.offset < len(p.current.Body) {
			n := copy(dst, p.current.Body[p.offset:])
			p.offset += n
			return n, nil
		}
		p.release()
		if p.ended {
			return 0, io.EOF
		}
		var m Message
		select {
		case terminal := <-p.session.transport.Ended():
			return 0, terminal
		case <-operationDone:
			// Reclassify the exact immutable cause before the next wait.
			continue
		case <-p.session.ctx.Done():
			return 0, p.session.ctx.Err()
		case current, open := <-p.session.transport.Messages():
			if !open {
				return 0, io.ErrUnexpectedEOF
			}
			m = current
		}
		p.current = m
		p.borrowed = true
		if p.session.observer != nil {
			p.session.observer.CopyInput(m)
		}
		switch m.Tag {
		case 'd':
			continue
		case 'c':
			p.ended = true
			p.release()
			return 0, io.EOF
		case 'f':
			input := Input{Body: m.Body, Encoding: p.session.session.Settings.ClientEncoding(), Ctx: p.ctx}
			message, err := input.String()
			if err == nil {
				err = input.End()
			}
			p.release()
			if err != nil {
				return 0, err
			}
			return 0, &sqlstate.Error{Code: "57014", Message: "COPY from stdin failed: " + message}
		case 'H', 'S':
			p.release()
			continue
		default:
			p.release()
			return 0, ProtocolError(fmt.Sprintf("unexpected message type 0x%02X during COPY from stdin", m.Tag))
		}
	}
}
func (p *ProtocolCopy) finishInput() error {
	// Text may stop on its in-stream marker. Its buffered suffix is deliberately
	// discarded; the actual protocol terminator still has final veto authority.
	for {
		_, err := p.Read(p.session.copyDrain[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
func (p *ProtocolCopy) Write(body []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	if err := p.session.transport.Send('d', body); err != nil {
		p.transportErr = err
		return 0, err
	}
	return len(body), nil
}
func (p *ProtocolCopy) complete() error {
	if !p.started {
		return nil
	}
	p.started = false
	if !p.from {
		if err := p.session.transport.Send('c', nil); err != nil {
			p.transportErr = err
			return err
		}
	}
	return nil
}

func (s *Session) Copy() *ProtocolCopy               { return &s.copyStream }
func (s *Session) CopyHooks() core.CopyProtocolHooks { return s.copyHooks }
func (p *ProtocolCopy) Begin(ctx context.Context)    { p.ctx = ctx }
func (p *ProtocolCopy) CloseCommand()                { p.closeCommand() }
func (p *ProtocolCopy) ReleaseFrame()                { p.release() }
func (p *ProtocolCopy) TransportErr() error          { return p.transportErr }
func (p *ProtocolCopy) Complete() error              { return p.complete() }
