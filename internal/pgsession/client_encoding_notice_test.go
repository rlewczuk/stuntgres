package pgsession

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
)

func TestPGSessionNoticeOwnership(t *testing.T) {
	for _, route := range []string{"simple", "extended", "function"} {
		t.Run(route, func(t *testing.T) {
			e := engine.New()
			engineSession := enginetest.StartSession(t, e, nil)
			enginetest.SessionSQL(t, engineSession, "CREATE TABLE ce_notice_owner(v int)")
			enginetest.SessionSQL(t, engineSession, "SET client_encoding='LATIN1'")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tr := &testTransport{}
			ps := New(Config{Session: engineSession, Context: ctx, Transport: tr})
			ps.refreshEncoding()
			prefix := "DO $$ BEGIN INSERT INTO ce_notice_owner VALUES(1); RAISE NOTICE USING MESSAGE='"
			suffix := "'; END $$"
			source := prefix + strings.Repeat("é", 1<<18) + suffix
			var functionBody []byte
			if route == "function" {
				enginetest.SessionSQL(t, engineSession, "CREATE FUNCTION ce_notice_owner_function() RETURNS integer LANGUAGE plpgsql AS $$ BEGIN INSERT INTO ce_notice_owner VALUES(1); RAISE NOTICE USING MESSAGE='"+strings.Repeat("é", 1<<18)+"'; RETURN 1; END $$")
				values := enginetest.Tuples(enginetest.SessionSQL(t, engineSession, "SELECT 'ce_notice_owner_function()'::regprocedure::oid::text"))
				if len(values) != 1 || len(values[0]) != 1 {
					t.Fatal("function OID rows", values)
				}
				oid, err := strconv.ParseUint(fmt.Sprint(values[0][0]), 10, 32)
				if err != nil || oid == 0 {
					t.Fatal("function OID", values, err)
				}
				functionBody = appendInt32(nil, uint32(oid))
				functionBody = appendInt16(functionBody, 0) // no argument format codes
				functionBody = appendInt16(functionBody, 0) // no arguments
				functionBody = appendInt16(functionBody, 1) // binary integer result
			}
			if route == "extended" {
				body := appendString(appendString(nil, "s"), prefix+strings.Repeat("\xe9", 1<<18)+suffix)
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
					case <-time.After(10 * time.Second):
						t.Error("notice worker did not join")
					}
				}
			}()
			go func() {
				if route == "function" {
					done <- ps.functionCommand(ctx, &Input{Body: functionBody, Encoding: ps.Codec().policy(), Ctx: ctx})
				} else if route == "extended" {
					done <- ps.extendedCommand(ctx, Message{Tag: 'E', Body: appendInt32(appendString(nil, "p"), 0)})
				} else {
					done <- ps.Dispatch(ctx, Message{Tag: 'Q', Body: appendString(nil, strings.ReplaceAll(source, "é", "\xe9"))})
				}
			}()
			select {
			case <-tr.entered:
			case err := <-done:
				joined = true
				t.Fatal("notice did not reach actual socket Write", err)
			case <-time.After(15 * time.Second):
				t.Fatal("notice socket barrier not reached")
			}
			// Capture each result before disconnecting. Releasing after a failure
			// still joins the worker and prevents cleanup from hiding the finding.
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
			cancel()
			peer.Close()
			select {
			case err := <-done:
				joined = true
				if !errors.Is(err, io.ErrClosedPipe) {
					t.Error("blocked socket disconnect lost actual transport error", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("notice disconnect did not join")
			}
			if !admissionFree || !replacementFree || !engineFree {
				t.Errorf("actual notice Write retained locks: admissionFree=%t replacementFree=%t engineFree=%t", admissionFree, replacementFree, engineFree)
			}
			if !engineSession.Transactions.Admission.TryLock() {
				t.Fatal("terminal notice retained statement admission")
			}
			engineSession.Transactions.Admission.Unlock()
			engineSession.Mu.Lock()
			leases, operations := engineSession.Leases, len(engineSession.Operations)
			engineSession.Mu.Unlock()
			if leases != 0 || operations != 0 || engineSession.Transactions.CopyLease != nil || engineSession.Transactions.CopyDone != nil {
				t.Fatal("terminal notice retained operation/reservation", leases, operations)
			}
		})
	}
}
