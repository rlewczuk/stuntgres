package pgsession

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
)

// A top-level DO block sends each RAISE's notice while it still runs, as
// PostgreSQL does. The block then sleeps: only a streamed notice can reach the
// socket, and the unread peer keeps that Write blocked inside the statement.
func TestPGSessionNoticeStreaming(t *testing.T) {
	for _, route := range []string{"simple", "extended"} {
		t.Run(route, func(t *testing.T) {
			e := engine.New()
			engineSession := enginetest.StartSession(t, e, nil)
			enginetest.SessionSQL(t, engineSession, "CREATE TABLE ce_notice_stream(v int)")
			enginetest.SessionSQL(t, engineSession, "SET client_encoding='LATIN1'")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tr := &testTransport{}
			ps := New(Config{Session: engineSession, Context: ctx, Transport: tr})
			ps.refreshEncoding()
			source := "DO $$ BEGIN INSERT INTO ce_notice_stream VALUES(1); RAISE NOTICE USING MESSAGE='" + strings.Repeat("é", 1<<16) + "'; PERFORM pg_sleep(600); END $$"
			if route == "extended" {
				body := appendString(appendString(nil, "s"), strings.ReplaceAll(source, "é", "\xe9"))
				body = appendInt16(body, 0)
				if err := ps.extendedCommand(ctx, Message{Tag: 'P', Body: body}); err != nil {
					t.Fatal(err)
				}
				body = appendString(appendString(nil, "p"), "s")
				body = append(body, make([]byte, 6)...)
				if err := ps.extendedCommand(ctx, Message{Tag: 'B', Body: body}); err != nil {
					t.Fatal(err)
				}
			}
			server, peer := net.Pipe()
			tr.conn = server
			tr.entered = make(chan struct{})
			ps.refreshEncoding()
			done := make(chan error, 1)
			joined := false
			defer func() {
				cancel()
				peer.Close()
				server.Close()
				if !joined {
					select {
					case <-done:
					case <-time.After(testLiveness):
						t.Error("notice worker did not join")
					}
				}
			}()
			go func() {
				if route == "extended" {
					done <- ps.extendedCommand(ctx, Message{Tag: 'E', Body: appendInt32(appendString(nil, "p"), 0)})
				} else {
					done <- ps.Dispatch(ctx, Message{Tag: 'Q', Body: appendString(nil, strings.ReplaceAll(source, "é", "\xe9"))})
				}
			}()
			select {
			case <-tr.entered:
			case err := <-done:
				joined = true
				t.Fatal("DO finished before its notice reached the socket", err)
			case <-time.After(testLiveness):
				t.Fatal("notice was not streamed before the DO block finished")
			}
			admissionFree := engineSession.Transactions.Admission.TryLock()
			if admissionFree {
				engineSession.Transactions.Admission.Unlock()
			}
			replacementFree := e.ReplacementMu.TryLock()
			if replacementFree {
				e.ReplacementMu.Unlock()
			}
			engineFree := e.Mu.TryLock()
			if engineFree {
				e.Mu.Unlock()
			}
			if !admissionFree || !replacementFree || !engineFree {
				t.Errorf("streamed notice Write retained locks: admissionFree=%t replacementFree=%t engineFree=%t", admissionFree, replacementFree, engineFree)
			}
			// Disconnect fails the RAISE's own Write; the block and its INSERT roll back.
			peer.Close()
			select {
			case err := <-done:
				joined = true
				if !errors.Is(err, io.ErrClosedPipe) {
					t.Error("streamed notice disconnect lost actual transport error", err)
				}
			case <-time.After(testLiveness):
				t.Fatal("streamed notice disconnect did not join")
			}
			observer := enginetest.StartSession(t, e, nil)
			if rows := enginetest.Tuples(enginetest.SessionSQL(t, observer, "SELECT count(*) FROM ce_notice_stream")); len(rows) != 1 || len(rows[0]) != 1 || rows[0][0] != int64(0) {
				t.Fatal("disconnected DO block published its INSERT", rows)
			}
		})
	}
}
