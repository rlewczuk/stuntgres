package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDblinkNotifyDelivery(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		peer := notifyPeer(s)
		defer peer.db.Close()
		defer peer.c.Close()
		name := "dbname=literal"
		longKey := strings.Repeat("m", 61) + "é"
		alternate := longKey + "-alternate"
		missingLong := strings.Repeat("z", 62) + "界-not-present"
		defaultPID := notifyListen(s, nil, "dbc_notify_default")
		namedPID := notifyListen(s, &name, "dbc_notify_named")
		peerPID := notifyListen(peer, &name, "dbc_notify_peer")
		longPID := notifyListen(s, &longKey, "dbc_notify_long")
		sender := notifySender(s, defaultPID, namedPID, peerPID, longPID)
		defer sender.close()
		if s.b.PG && sender.pid == notifyLocalPID(peer) {
			s.t.Fatal("sender is the second PG caller")
		}

		aliasApp := fmt.Sprintf("dbc_notify_alias_%d", connectionSequence.Add(1))
		handler := "NO HANDLER"
		if !s.b.PG {
			handler = "HANDLER public.dbc_alias_handler"
		}
		s.exec("CREATE FOREIGN DATA WRAPPER dbc_notify_fdw " + handler + " NO VALIDATOR")
		defer s.exec("DROP FOREIGN DATA WRAPPER dbc_notify_fdw CASCADE")
		s.exec("CREATE SERVER dbc_notify_alias FOREIGN DATA WRAPPER dbc_notify_fdw OPTIONS(host '127.0.0.1',port '5432',dbname 'stuntgres_reference',application_name '" + aliasApp + "')")
		s.exec("CREATE USER MAPPING FOR CURRENT_USER SERVER dbc_notify_alias OPTIONS(user 'stuntgres',password 'stuntgres')")
		before, calls := s.activity(), s.provider.OpenCalls()
		startNotices := len(*s.notices)
		for _, missing := range []string{"dbc_notify_alias", "dbname=not_a_handle", missingLong} {
			s.notifyError(notifyMissing(notifyNamed, missing, missing))
		}
		peer.notifyError(notifyMissing(notifyNamed, longKey, longKey))
		s.unchangedActivity(before)
		if s.provider.OpenCalls() != calls || len(*s.notices) != startNotices {
			s.t.Fatal("a missing name entered Open or emitted a truncation notice")
		}
		var aliasBackends int
		if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name=$1", aliasApp).Scan(&aliasBackends); err != nil || aliasBackends != 0 {
			s.t.Fatal("foreign alias unexpectedly opened an endpoint", aliasBackends, err)
		}

		sender.exec("BEGIN; NOTIFY dbc_notify_default,'committed'; NOTIFY dbc_notify_named,'repeat'; NOTIFY dbc_notify_named,'repeat'; NOTIFY dbc_notify_named,'café—界'; NOTIFY dbc_notify_named; NOTIFY dbc_notify_peer,'peer-only'; NOTIFY dbc_notify_long,'clipped'; NOTIFY dbc_notify_unsubscribed,'never subscribed'")
		s.run(notifyStep(s, notifyDefault, nil))
		s.run(notifyStep(s, notifyNamed, nil, name))
		peer.run(notifyStep(peer, notifyDefault, nil))
		peer.run(notifyStep(peer, notifyNamed, nil, name))
		sender.exec("COMMIT")
		sender.exec("BEGIN; NOTIFY dbc_notify_named,'rolled-back'; ROLLBACK")
		sender.exec("NOTIFY dbc_notify_named,'after rollback'")
		peer.run(notifyStep(peer, notifyDefault, nil))
		notifyAwait(s, notifyDefault, notifyBatch("dbc_notify_default", sender.pid, "committed"))
		notifyAwait(s, notifyNamed, notifyBatch("dbc_notify_named", sender.pid, "repeat", "café—界", "", "after rollback"), name)
		notifyAwait(peer, notifyNamed, notifyBatch("dbc_notify_peer", sender.pid, "peer-only"), name)
		notifyAwait(s, notifyNamed, notifyBatch("dbc_notify_long", sender.pid, "clipped"), alternate)
		if len(*s.notices) != startNotices {
			s.t.Fatal("UTF-8 lookup emitted a truncation notice")
		}
		if s.provider.OpenCalls() != calls {
			s.t.Fatal("lookups/drains opened transport")
		}

		s.disconnect(&name, namedPID)
		s.notifyError(notifyMissing(notifyNamed, name, name))
		sender.exec("NOTIFY dbc_notify_default,'still default'; NOTIFY dbc_notify_peer,'still peer'")
		notifyAwait(s, notifyDefault, notifyBatch("dbc_notify_default", sender.pid, "still default"))
		s.disconnect(nil, defaultPID)
		s.run(notifyStep(s, notifyDefault, nil))
		notifyAwait(peer, notifyNamed, notifyBatch("dbc_notify_peer", sender.pid, "still peer"), name)
		peer.disconnect(&name, peerPID)
		s.disconnect(&longKey, longPID)
	}, registerConnectionAlias)
}

func TestReferenceDblinkNotifyMaterialization(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		name := "materialized"
		const namedChannel, defaultChannel = "dbc_notify_mat_named", "dbc_notify_mat_default"
		namedPID := notifyListen(s, &name, namedChannel)
		defaultPID := notifyListen(s, nil, defaultChannel)
		notifyBuffered(s, &name, namedPID, "NOTIFY "+namedChannel+",'pending one'; NOTIFY "+namedChannel+",'pending two'")
		notifyBuffered(s, nil, defaultPID, "NOTIFY "+defaultChannel+",'pending default'")

		// Prepare obtains the descriptor but does not execute the source. Closing
		// this statement and describing/executing LIMIT 0 likewise leave the batch.
		discard := notifyPrepare(s, notifyNamed)
		if err := discard.Close(); err != nil {
			s.t.Fatal(err)
		}
		held := notifyPrepare(s, notifyNamed)
		defer held.Close()
		x := fixture.HeldStatement{Executor: s.c, Statement: held, SQL: notifyNamed}
		s.run(notifyStep(s, notifyNamed+" LIMIT 0", nil, name))
		s.run(notifyStep(s, "SELECT * FROM dbc_ext.dblink_get_notify(NULL::text)", nil))
		fixture.RunStep(s.t, s.p.Ctx, x, s.b.Recorder, notifyStep(s, notifyNamed, nil, nil))
		notifyReader(s)
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		s.notifyError(notifyDenied(notifyNamed, "dblink_get_notify", name))
		s.exec("RESET SESSION AUTHORIZATION")
		fixture.RunStep(s.t, s.p.Ctx, x, s.b.Recorder, notifyStep(s, notifyNamed, notifyBatch(namedChannel, namedPID, "pending one", "pending two"), name))
		fixture.RunStep(s.t, s.p.Ctx, x, s.b.Recorder, notifyStep(s, notifyNamed, nil, name))
		s.run(notifyStep(s, notifyDefault, notifyBatch(defaultChannel, defaultPID, "pending default")))
		s.run(notifyStep(s, notifyDefault, nil))

		notifyBuffered(s, &name, namedPID, "NOTIFY "+namedChannel+",'coherent one'; NOTIFY "+namedChannel+",'coherent two'")
		s.run(notifyStep(s, "SELECT (dbc_ext.dblink_get_notify($1::text)).*", notifyBatch(namedChannel, namedPID, "coherent one", "coherent two"), name))
		s.run(notifyStep(s, notifyNamed, nil, name))

		// Two actual function source occurrences must each consume their own batch.
		notifyBuffered(s, &name, namedPID, "NOTIFY "+namedChannel+",'two sources named'")
		notifyBuffered(s, nil, defaultPID, "NOTIFY "+defaultChannel+",'two sources default'")
		s.run(fixture.Select("SELECT n.notify_name,n.be_pid,n.extra,d.notify_name AS default_name,d.be_pid AS default_pid,d.extra AS default_extra FROM dbc_ext.dblink_get_notify($1::text) AS n CROSS JOIN dbc_ext.dblink_get_notify() AS d",
			[]string{"notify_name", "be_pid", "extra", "default_name", "default_pid", "default_extra"}, []string{"TEXT", "INT4", "TEXT", "TEXT", "INT4", "TEXT"},
			[][]any{{namedChannel, int64(namedPID), "two sources named", defaultChannel, int64(defaultPID), "two sources default"}}, name))
		s.run(notifyStep(s, notifyNamed, nil, name))
		s.run(notifyStep(s, notifyDefault, nil))

		// Identical SQL text in two FROM items is still two invocations. Only
		// one can take the event, so their cross product cannot contain a row.
		notifyQueue(s, &name, namedPID, namedChannel, "identical sources")
		s.run(notifyStep(s, "SELECT a.* FROM dbc_ext.dblink_get_notify($1::text) AS a CROSS JOIN dbc_ext.dblink_get_notify($1::text) AS b", nil, name))
		s.run(notifyStep(s, notifyNamed, nil, name))

		notifyBuffered(s, &name, namedPID, "NOTIFY "+namedChannel+",'limit one'; NOTIFY "+namedChannel+",'limit two'")
		notifyPullAndClose(s, notifyNamed+" LIMIT 1", notifyBatch(namedChannel, namedPID, "limit one", "limit two"), name)
		s.run(notifyStep(s, notifyNamed, nil, name))

		notifyBuffered(s, &name, namedPID, "NOTIFY "+namedChannel+",'local rollback one'; NOTIFY "+namedChannel+",'local rollback two'")
		s.exec("BEGIN")
		s.run(notifyStep(s, notifyNamed, notifyBatch(namedChannel, namedPID, "local rollback one", "local rollback two"), name))
		s.exec("ROLLBACK")
		s.run(notifyStep(s, notifyNamed, nil, name))
		notifyBuffered(s, &name, namedPID, "NOTIFY "+namedChannel+",'after local rollback'")
		s.run(notifyStep(s, notifyNamed, notifyBatch(namedChannel, namedPID, "after local rollback"), name))
		s.run(notifyStep(s, notifyNamed, nil, name))
		s.disconnect(&name, namedPID)
		s.disconnect(nil, defaultPID)
	})
}

func TestReferenceDblinkNotifyFeatureSmoke(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		name := "smoke"
		namedPID := notifyListen(s, &name, "dbc_notify_smoke_named")
		defaultPID := notifyListen(s, nil, "dbc_notify_smoke_default")
		sender := notifySender(s, namedPID, defaultPID)
		defer sender.close()
		sender.exec("BEGIN; NOTIFY dbc_notify_smoke_named,'rollback poison'; ROLLBACK")
		sender.exec("BEGIN; NOTIFY dbc_notify_smoke_named,'smoke ✓'; NOTIFY dbc_notify_smoke_default; COMMIT")
		prepared := *s
		prepared.prepared = true
		notifyAwait(&prepared, notifyNamed, notifyBatch("dbc_notify_smoke_named", sender.pid, "smoke ✓"), name)
		direct := *s
		direct.prepared = false
		notifyAwait(&direct, notifyDefault, notifyBatch("dbc_notify_smoke_default", sender.pid, ""))
		s.disconnect(&name, namedPID)
		s.disconnect(nil, defaultPID)
		prepared.notifyError(notifyMissing(notifyNamed, name, name))
		direct.run(notifyStep(&direct, notifyDefault, nil))
	})
}

func notifyPeer(s *connectionScenario) *connectionScenario {
	s.t.Helper()
	var notices []fixture.Diagnostic
	db, c, recorder := fixture.NoticeReferencePool(s.t, s.p, s.b.PG, &notices)
	peer := *s
	peer.c, peer.db, peer.b.Recorder, peer.notices = c, db, recorder, &notices
	return &peer
}

func notifyListen(s *connectionScenario, name *string, channel string) int32 {
	s.t.Helper()
	_, pid := s.open(name)
	s.remote(name, pid, "LISTEN "+channel)
	return pid
}

func notifyBuffered(s *connectionScenario, name *string, pid int32, command string) {
	s.t.Helper()
	s.remote(name, pid, command)
	// Self-notify plus ReadyForQuery for a later command on the same wire
	// establishes the complete batch even with no network timing assumptions.
	s.remote(name, pid, "SET client_min_messages TO DEFAULT")
}

type notifyEndpointSender struct {
	s   *connectionScenario
	c   *sql.Conn
	pid int32
}

func notifySender(s *connectionScenario, listenerPIDs ...int32) *notifyEndpointSender {
	s.t.Helper()
	c, err := s.p.CopyPostgres.Conn(s.p.Ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	sender := &notifyEndpointSender{s: s, c: c}
	ready := false
	defer func() {
		if !ready {
			sender.close()
		}
	}()
	app := fmt.Sprintf("dbc_notify_sender_%d", connectionSequence.Add(1))
	sender.exec("SET application_name='" + app + "'")
	if err := c.QueryRowContext(s.p.Ctx, "SELECT pg_backend_pid()").Scan(&sender.pid); err != nil {
		s.t.Fatal("independent endpoint sender PID", err)
	}
	if observed := s.pid(app); sender.pid <= 0 || sender.pid != observed {
		s.t.Fatal("sender identity disagrees with pg_stat_activity", sender.pid, observed)
	}
	for _, listening := range listenerPIDs {
		if sender.pid == listening {
			s.t.Fatal("endpoint sender is a listener", sender.pid)
		}
	}
	if s.b.PG && sender.pid == notifyLocalPID(s) {
		s.t.Fatal("endpoint sender is the PG caller", sender.pid)
	}
	ready = true
	return sender
}

func (sender *notifyEndpointSender) exec(q string) {
	sender.s.t.Helper()
	if _, err := sender.c.ExecContext(sender.s.p.Ctx, q); err != nil {
		sender.s.t.Fatalf("endpoint sender %s: %v", q, err)
	}
}

func (sender *notifyEndpointSender) close() {
	sender.s.t.Helper()
	// On a failed assertion the sender can still be inside the uncommitted batch.
	for _, q := range []string{"ROLLBACK", "RESET application_name"} {
		if _, err := sender.c.ExecContext(sender.s.p.Ctx, q); err != nil {
			sender.s.t.Error(q, err)
		}
	}
	if err := sender.c.Close(); err != nil {
		sender.s.t.Error(err)
	}
}

func notifyLocalPID(s *connectionScenario) int32 {
	s.t.Helper()
	var pid int32
	if err := s.c.QueryRowContext(s.p.Ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil || pid <= 0 {
		s.t.Fatal("pinned caller PID", pid, err)
	}
	return pid
}

func notifyBatch(channel string, pid int32, payloads ...string) [][]any {
	rows := make([][]any, len(payloads))
	for i, payload := range payloads {
		rows[i] = []any{channel, int64(pid), payload}
	}
	return rows
}

func notifyPrepare(s *connectionScenario, q string) *sql.Stmt {
	s.t.Helper()
	stmt, err := s.c.PrepareContext(s.p.Ctx, q)
	if err != nil {
		fixture.State(s.t, err, "")
	}
	return stmt
}

func notifyQuery(s *connectionScenario, q string) (func(context.Context, ...any) (*sql.Rows, error), func()) {
	s.t.Helper()
	if !s.prepared {
		return func(ctx context.Context, args ...any) (*sql.Rows, error) { return s.c.QueryContext(ctx, q, args...) }, func() {}
	}
	stmt := notifyPrepare(s, q)
	return stmt.QueryContext, func() {
		if err := stmt.Close(); err != nil {
			s.t.Error(err)
		}
	}
}

func notifyOpenRows(s *connectionScenario, rows *sql.Rows, err error) *sql.Rows {
	s.t.Helper()
	if err != nil {
		if rows != nil {
			rows.Close()
		}
		fixture.State(s.t, err, "")
	}
	return rows
}

func notifyReadRow(s *connectionScenario, rows *sql.Rows) []any {
	s.t.Helper()
	var channel, payload string
	var pid int64
	if err := rows.Scan(&channel, &pid, &payload); err != nil {
		s.t.Fatal("non-NULL notification fields", err)
	}
	return []any{channel, pid, payload}
}

func notifyAwait(s *connectionScenario, q string, want [][]any, args ...any) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
	defer cancel()
	query, closeQuery := notifyQuery(s, q)
	defer closeQuery()
	remaining := append([][]any(nil), want...)
	for len(remaining) > 0 {
		if err := ctx.Err(); err != nil {
			s.t.Fatal("committed endpoint events did not arrive", remaining, err)
		}
		func() {
			rows, err := query(ctx, args...)
			rows = notifyOpenRows(s, rows, err)
			defer rows.Close()
			notifyMetadata(s.t, s.b.PG, rows, notifyColumns)
			for rows.Next() {
				row := notifyReadRow(s, rows)
				matched := false
				for i, expected := range remaining {
					if _, ok := fixture.CompareRows([][]any{row}, [][]any{expected}, false); ok {
						remaining = append(remaining[:i], remaining[i+1:]...)
						matched = true
						break
					}
				}
				if !matched {
					s.t.Fatalf("unexpected, duplicate or foreign endpoint event %v; remaining wanted %v", row, remaining)
				}
			}
			if err := rows.Err(); err != nil {
				s.t.Fatal(err)
			}
			if err := rows.Close(); err != nil {
				s.t.Fatal(err)
			}
		}()
		runtime.Gosched()
	}
	// Materialization can never return a previously popped event again. Use the
	// same held statement when prepared, not a second Prepare masking its reuse.
	rows, err := query(ctx, args...)
	notifyCheckEmpty(s, notifyOpenRows(s, rows, err))
}

func notifyPullAndClose(s *connectionScenario, q string, bag [][]any, args ...any) {
	s.t.Helper()
	query, closeQuery := notifyQuery(s, q)
	defer closeQuery()
	rows, err := query(s.p.Ctx, args...)
	rows = notifyOpenRows(s, rows, err)
	defer rows.Close()
	notifyMetadata(s.t, s.b.PG, rows, notifyColumns)
	if !rows.Next() {
		s.t.Fatal("LIMIT 1 did not produce a row", rows.Err())
	}
	row := notifyReadRow(s, rows)
	if err := rows.Close(); err != nil {
		s.t.Fatal("abandon pulled result", err)
	}
	for _, candidate := range bag {
		if _, ok := fixture.CompareRows([][]any{row}, [][]any{candidate}, false); ok {
			return
		}
	}
	s.t.Fatalf("unordered LIMIT 1 returned %v outside expected bag %v", row, bag)
}
