package reference_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceDblinkNotifyControls(t *testing.T) {
	t.Run("persistent-objects", func(t *testing.T) { connectionCase(t, false, notifyPersistentControls) })
	t.Run("live-resources", func(t *testing.T) { connectionCase(t, true, notifyLiveControls) })
}

func notifyPersistentControls(s *connectionScenario) {
	const savedView = "SELECT * FROM dbc_ext.saved_notify"
	const namedView = "SELECT * FROM dbc_ext.saved_named_notify"
	const varcharView = "SELECT * FROM dbc_ext.saved_varchar_notify"
	const enumView = "SELECT * FROM dbc_ext.saved_enum_notify"
	const movedCall = "SELECT * FROM dbc_moved.read_notify()"
	const ordinary = "CREATE FUNCTION dbc_ext.dblink_get_notify() RETURNS TABLE(notify_name text,be_pid integer,extra text) LANGUAGE SQL AS $$SELECT 'ordinary'::text,77,'shadow'::text$$"
	notifyMarker(s, 73)
	s.exec("CREATE ROLE dbc_owner")
	s.exec("CREATE ROLE dbc_reader")
	s.exec("CREATE SCHEMA dbc_moved")
	s.exec("GRANT USAGE ON SCHEMA dbc_ext,dbc_moved TO dbc_reader")
	// Allocate the shadow before the view so it is already present when Dump's
	// declaration order replays the view. Its name does not compete yet.
	s.exec("CREATE FUNCTION dbc_moved.read_named_notify(varchar) RETURNS TABLE(notify_name text,be_pid integer,extra text) LANGUAGE SQL AS $$SELECT 'varchar'::text,78,'shadow'::text$$")
	s.exec("CREATE VIEW dbc_ext.saved_notify AS " + notifyDefault)
	s.exec("CREATE VIEW dbc_ext.saved_named_notify AS SELECT * FROM dbc_ext.dblink_get_notify('stored_missing')")
	s.exec("CREATE TABLE dbc_ext.notify_input(v varchar)")
	fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbc_ext.notify_input VALUES ('typed_stored_missing')", 1))
	s.exec("CREATE VIEW dbc_ext.saved_varchar_notify AS SELECT n.* FROM dbc_ext.notify_input AS input CROSS JOIN LATERAL dbc_ext.dblink_get_notify(input.v) AS n")
	s.exec("CREATE TYPE dbc_ext.notify_handle AS ENUM ('enum_stored_missing')")
	s.exec("CREATE CAST (dbc_ext.notify_handle AS text) WITH INOUT AS IMPLICIT")
	s.exec("CREATE TABLE dbc_ext.notify_enum_input(v dbc_ext.notify_handle)")
	fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbc_ext.notify_enum_input VALUES ('enum_stored_missing')", 1))
	s.exec("CREATE VIEW dbc_ext.saved_enum_notify AS SELECT n.* FROM dbc_ext.notify_enum_input AS input CROSS JOIN LATERAL dbc_ext.dblink_get_notify(input.v) AS n")
	oldStmt := notifyPrepare(s, notifyDefault)
	defer oldStmt.Close()
	old := fixture.HeldStatement{Executor: s.c, Statement: oldStmt, SQL: notifyDefault}
	fixture.RunStep(s.t, s.p.Ctx, old, s.b.Recorder, notifyStep(s, notifyDefault, nil))
	s.exec("ALTER FUNCTION dbc_ext.dblink_get_notify() RENAME TO read_notify")
	s.exec("ALTER FUNCTION dbc_ext.read_notify() SET SCHEMA dbc_moved")
	s.exec("ALTER FUNCTION dbc_ext.dblink_get_notify(text) RENAME TO read_named_notify")
	s.exec("ALTER FUNCTION dbc_ext.read_named_notify(text) SET SCHEMA dbc_moved")
	s.exec("ALTER FUNCTION dbc_moved.read_notify() OWNER TO dbc_owner")
	s.exec("REVOKE EXECUTE ON FUNCTION dbc_moved.read_notify() FROM PUBLIC")
	s.exec("ALTER FUNCTION dbc_moved.read_notify() SET application_name='dbc_notify_inside'")
	s.exec(ordinary)

	// Reanalysis of ordinary held SQL finds the shadow. The stored view is
	// instead tied to the extension routine even after its name/schema change.
	shadow := notifyBatch("ordinary", 77, "shadow")
	fixture.RunStep(s.t, s.p.Ctx, old, s.b.Recorder, fixture.Select(notifyDefault, notifyColumns, notifyTypes, shadow))
	s.run(fixture.Select(notifyDefault, notifyColumns, notifyTypes, shadow))
	s.run(fixture.Select(savedView, notifyColumns, notifyTypes, nil))

	currentStmt := notifyPrepare(s, movedCall)
	defer currentStmt.Close()
	current := fixture.HeldStatement{Executor: s.c, Statement: currentStmt, SQL: movedCall}
	currentStep := notifyStep(s, movedCall, nil)
	s.exec("SET application_name='dbc_notify_outside'")
	setting := connectionSettingText("SELECT current_setting('application_name') AS value", "dbc_notify_outside", s.b.PG)
	s.run(setting)
	s.run(currentStep)
	fixture.RunStep(s.t, s.p.Ctx, current, s.b.Recorder, currentStep)
	s.run(setting)
	s.exec("SET SESSION AUTHORIZATION dbc_reader")
	s.notifyError(notifyDenied(movedCall, "read_notify"))
	notifyExecutionError(s, currentStmt.QueryContext, notifyDenied(movedCall, "read_notify"))
	s.run(setting)
	s.exec("RESET SESSION AUTHORIZATION")
	s.exec("GRANT EXECUTE ON FUNCTION dbc_moved.read_notify() TO dbc_reader")
	s.exec("SET SESSION AUTHORIZATION dbc_reader")
	s.run(currentStep)
	fixture.RunStep(s.t, s.p.Ctx, current, s.b.Recorder, currentStep)
	s.run(setting)
	s.exec("RESET SESSION AUTHORIZATION")
	checks := []fixture.Step{
		notifyMarkerStep(73),
		fixture.Select(savedView, notifyColumns, notifyTypes, nil),
		currentStep,
		fixture.Select(`SELECT r.rolname::text AS owner,p.prosrc AS symbol,p.probin AS library,p.prorettype::bigint AS result,p.proretset AS retset,
	p.proargtypes::text AS args,p.proallargtypes::text AS outtypes,p.proargmodes::text AS modes,p.proargnames::text AS names,
	p.proconfig[1] AS setting,has_function_privilege('dbc_reader',p.oid,'EXECUTE') AS reader,has_function_privilege('public',p.oid,'EXECUTE') AS public_execute
FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner
WHERE n.nspname='dbc_moved' AND p.proname='read_notify'`,
			[]string{"owner", "symbol", "library", "result", "retset", "args", "outtypes", "modes", "names", "setting", "reader", "public_execute"},
			[]string{"TEXT", "TEXT", "TEXT", "INT8", "BOOL", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL"},
			[][]any{{"dbc_owner", "dblink_get_notify", "$libdir/dblink", int64(2249), true, "", "{25,23,25}", "{o,o,o}", "{notify_name,be_pid,extra}", "application_name=dbc_notify_inside", true, false}}),
		fixture.Select(`SELECT count(*) AS n FROM pg_depend d JOIN pg_rewrite rw ON rw.oid=d.objid JOIN pg_class v ON v.oid=rw.ev_class
JOIN pg_namespace vn ON vn.oid=v.relnamespace JOIN pg_proc p ON p.oid=d.refobjid JOIN pg_namespace pn ON pn.oid=p.pronamespace
WHERE d.classid=2618 AND d.refclassid=1255 AND vn.nspname='dbc_ext' AND v.relname='saved_notify' AND pn.nspname='dbc_moved' AND p.proname='read_notify' AND p.pronargs=0`,
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}),
		fixture.Select(`SELECT count(*) AS n FROM pg_depend d JOIN pg_proc p ON p.oid=d.objid JOIN pg_namespace pn ON pn.oid=p.pronamespace JOIN pg_extension e ON e.oid=d.refobjid
WHERE d.classid=1255 AND d.refclassid=3079 AND d.deptype='e' AND pn.nspname='dbc_moved' AND p.proname='read_notify' AND p.pronargs=0 AND e.extname='dblink'`,
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}),
		fixture.Select("SELECT * FROM dbc_moved.read_named_notify('typed_stored_missing'::varchar)", notifyColumns, notifyTypes, notifyBatch("varchar", 78, "shadow")),
		fixture.Select(`SELECT p.proargtypes::text AS args FROM pg_depend d JOIN pg_rewrite rw ON rw.oid=d.objid JOIN pg_class v ON v.oid=rw.ev_class
JOIN pg_namespace vn ON vn.oid=v.relnamespace JOIN pg_proc p ON p.oid=d.refobjid JOIN pg_namespace pn ON pn.oid=p.pronamespace
WHERE d.classid=2618 AND d.refclassid=1255 AND vn.nspname='dbc_ext' AND v.relname='saved_varchar_notify' AND pn.nspname='dbc_moved' AND p.proname='read_named_notify'`,
			[]string{"args"}, []string{"TEXT"}, [][]any{{"25"}}),
	}
	check := func(x fixture.Executor, recorder *fixture.Recorder) {
		for _, step := range checks {
			fixture.RunStep(s.t, s.p.Ctx, x, recorder, step)
			fixture.RunStep(s.t, s.p.Ctx, x, recorder, fixture.Prepared(step))
		}
	}
	check(s.c, s.b.Recorder)
	s.notifyError(notifyMissing(namedView, "stored_missing"))
	s.notifyError(notifyMissing(varcharView, "typed_stored_missing"))
	s.notifyError(notifyMissing(enumView, "enum_stored_missing"))
	if s.provider.OpenCalls() != 0 {
		s.t.Fatal("persistent-object SQL opened a remote transport")
	}
	if s.b.PG {
		return // Dump and Restore are native controls, not PostgreSQL SQL aliases.
	}
	dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
	raw, target, recorder, provider := connectionDestination(s.t, s.p, fixture.ExternalSQLFixtureVersion, true)
	for _, q := range []string{"CREATE ROLE dbc_owner", "CREATE ROLE dbc_reader"} {
		fixture.RunStep(s.t, s.p.Ctx, target, recorder, fixture.Exec(q, 0))
	}
	if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err != nil {
		s.t.Fatal(err)
	}
	check(target, recorder)
	restored := *s
	restored.c, restored.b.Recorder, restored.provider = target, recorder, provider
	restored.notifyError(notifyMissing(namedView, "stored_missing"))
	restored.notifyError(notifyMissing(varcharView, "typed_stored_missing"))
	restored.notifyError(notifyMissing(enumView, "enum_stored_missing"))
	if provider.OpenCalls() != 0 || s.provider.OpenCalls() != 0 {
		s.t.Fatal("Dump/Restore opened a transport")
	}
	s.run(setting)
}

func notifyLiveControls(s *connectionScenario) {
	const namedChannel, defaultChannel, peerChannel = "dbc_ctl_named", "dbc_ctl_default", "dbc_ctl_peer"
	name, peerName, otherName := "control_named", "control_peer", "control_other"
	namedPID := notifyListen(s, &name, namedChannel)
	defaultPID := notifyListen(s, nil, defaultChannel)
	if s.b.PG {
		notifyQueue(s, &name, namedPID, namedChannel, "oracle named")
		notifyQueue(s, nil, defaultPID, defaultChannel, "oracle default")
		notifyConsumeOne(s, &name, namedPID, namedChannel, "oracle named")
		notifyConsumeOne(s, nil, defaultPID, defaultChannel, "oracle default")
		s.disconnect(&name, namedPID)
		s.disconnect(nil, defaultPID)
		notifyAbsent(s, name)
		return
	}
	notifyMarker(s, 91)
	s.exec("CREATE VIEW dbc_ext.saved_notify AS " + notifyDefault)
	peer := notifyPeer(s)
	defer peer.db.Close()
	defer peer.c.Close()
	peerPID := notifyListen(peer, &peerName, peerChannel)
	localPID, peerLocalPID := notifyLocalPID(s), notifyLocalPID(peer)
	if localPID == peerLocalPID {
		s.t.Fatal("peer did not pin a distinct physical caller", localPID)
	}

	// Same Driver and a different database: neither replacement below owns it.
	database := fmt.Sprintf("dbc_notify_other_%d", connectionSequence.Add(1))
	s.exec("CREATE DATABASE " + database)
	otherDB, otherRecorder := fixture.RecordedNativePool(s.t, s.p.NativeConnector.WithDatabase(database))
	defer otherDB.Close()
	otherConn, err := otherDB.Conn(s.p.Ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	defer otherConn.Close()
	other := *s
	other.c, other.b.Recorder = otherConn, otherRecorder
	other.exec("CREATE SCHEMA dbc_ext")
	other.exec("CREATE EXTENSION dblink SCHEMA dbc_ext")
	otherPID := notifyListen(&other, &otherName, "dbc_ctl_other")

	queueSource := func(tag string) {
		notifyQueue(s, &name, namedPID, namedChannel, tag+" named")
		notifyQueue(s, nil, defaultPID, defaultChannel, tag+" default")
		notifyQueue(peer, &peerName, peerPID, peerChannel, tag+" peer")
	}
	consumeSource := func(tag string) {
		notifyConsumeOne(s, &name, namedPID, namedChannel, tag+" named")
		notifyConsumeOne(s, nil, defaultPID, defaultChannel, tag+" default")
		notifyConsumeOne(peer, &peerName, peerPID, peerChannel, tag+" peer")
	}
	queueSource("dump")
	before, calls := s.activity(), s.provider.OpenCalls()
	dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
	s.unchangedActivity(before)
	if calls != s.provider.OpenCalls() {
		s.t.Fatal("Dump attempted Open")
	}
	raw, target, recorder, provider := connectionDestination(s.t, s.p, fixture.ExternalSQLFixtureVersion, true)
	if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err != nil {
		s.t.Fatal(err)
	}
	destination := *s
	destination.c, destination.b.Recorder, destination.provider = target, recorder, provider
	destination.run(notifyMarkerStep(91))
	destination.run(fixture.Select("SELECT * FROM dbc_ext.saved_notify", notifyColumns, notifyTypes, nil))
	notifyAbsent(&destination, name)
	destination.notifyError(notifyMissing(notifyNamed, peerName, peerName))
	s.unchangedActivity(before)
	if provider.OpenCalls() != 0 || calls != s.provider.OpenCalls() {
		s.t.Fatal("fresh replay attempted Open")
	}
	const isolatedChannel = "dbc_ctl_independent"
	destinationPID := notifyListen(&destination, &name, isolatedChannel)
	notifyQueue(&destination, &name, destinationPID, isolatedChannel, "fresh driver")
	notifyConsumeOne(&destination, &name, destinationPID, isolatedChannel, "fresh driver")
	consumeSource("dump")

	// Successful replacement later rolls this edit back to the dumped value;
	// a failed publication must leave this newer SQL state and queue intact.
	fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("UPDATE dbc_marker SET v=92", 1))
	failed := func(tag string, restore func() error, want error) {
		queueSource(tag)
		before, calls := s.activity(), s.provider.OpenCalls()
		if err := restore(); err == nil || want != nil && !errors.Is(err, want) {
			s.t.Fatal(tag, "Restore error", err)
		}
		s.unchangedActivity(before)
		if calls != s.provider.OpenCalls() {
			s.t.Fatal(tag, "Restore attempted Open")
		}
		s.run(notifyMarkerStep(92))
		consumeSource(tag)
	}
	failed("malformed", func() error { return stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump+"\nINVALID SQL;")) }, nil)
	failed("canceled", func() error {
		ctx, cancel := context.WithCancel(s.p.Ctx)
		defer cancel()
		return stuntgres.Restore(ctx, s.p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel})
	}, context.Canceled)
	notifyIncompatibleRestore(s, dump)

	queueSource("discard on restore")
	notifyQueue(&destination, &name, destinationPID, isolatedChannel, "driver survives restore")
	notifyQueue(&other, &otherName, otherPID, "dbc_ctl_other", "database survives restore")
	if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
		s.t.Fatal(err)
	}
	for _, pid := range []int32{namedPID, defaultPID, peerPID} {
		s.assertClosed(pid)
	}
	s.run(notifyMarkerStep(91))
	notifyAbsent(s, name)
	notifyAbsent(peer, peerName)
	notifyConsumeOne(&destination, &name, destinationPID, isolatedChannel, "driver survives restore")
	notifyConsumeOne(&other, &otherName, otherPID, "dbc_ctl_other", "database survives restore")

	namedPID = notifyListen(s, &name, namedChannel)
	defaultPID = notifyListen(s, nil, defaultChannel)
	peerPID = notifyListen(peer, &peerName, peerChannel)
	if notifyLocalPID(s) != localPID || notifyLocalPID(peer) != peerLocalPID {
		s.t.Fatal("Restore replaced a pinned local owner")
	}
	queueSource("fresh after restore")
	consumeSource("fresh after restore")
	queueSource("discard on reset")
	notifyQueue(&destination, &name, destinationPID, isolatedChannel, "driver survives reset")
	notifyQueue(&other, &otherName, otherPID, "dbc_ctl_other", "database survives reset")
	if err := stuntgres.Reset(s.p.Ctx, s.p.Native); err != nil {
		s.t.Fatal(err)
	}
	for _, pid := range []int32{namedPID, defaultPID, peerPID} {
		s.assertClosed(pid)
	}
	s.exec("CREATE SCHEMA dbc_ext")
	s.exec("CREATE EXTENSION dblink SCHEMA dbc_ext")
	notifyAbsent(s, name)
	notifyAbsent(peer, peerName)
	if notifyLocalPID(s) != localPID || notifyLocalPID(peer) != peerLocalPID {
		s.t.Fatal("Reset replaced a pinned local owner")
	}
	namedPID = notifyListen(s, &name, namedChannel)
	defaultPID = notifyListen(s, nil, defaultChannel)
	peerPID = notifyListen(peer, &peerName, peerChannel)
	queueSource("fresh after reset")
	consumeSource("fresh after reset")
	s.disconnect(&name, namedPID)
	s.disconnect(nil, defaultPID)
	peer.disconnect(&peerName, peerPID)
	notifyConsumeOne(&destination, &name, destinationPID, isolatedChannel, "driver survives reset")
	notifyConsumeOne(&other, &otherName, otherPID, "dbc_ctl_other", "database survives reset")
	destination.disconnect(&name, destinationPID)
	other.disconnect(&otherName, otherPID)
}

func notifyIncompatibleRestore(s *connectionScenario, dump string) {
	s.t.Helper()
	raw, target, recorder, provider := connectionDestination(s.t, s.p, "incompatible-version", true)
	old := *s
	old.c, old.b.Recorder, old.provider = target, recorder, provider
	old.exec("CREATE SCHEMA dbc_ext")
	old.exec("CREATE EXTENSION dblink SCHEMA dbc_ext")
	notifyMarker(&old, 19)
	name := "retained"
	const channel = "dbc_ctl_incompatible"
	pid := notifyListen(&old, &name, channel)
	notifyQueue(&old, &name, pid, channel, "old incompatible target")
	before, calls := old.activity(), provider.OpenCalls()
	if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err == nil {
		s.t.Fatal("incompatible binding accepted")
	}
	old.unchangedActivity(before)
	if calls != provider.OpenCalls() {
		s.t.Fatal("incompatible replay attempted Open")
	}
	old.run(notifyMarkerStep(19))
	notifyConsumeOne(&old, &name, pid, channel, "old incompatible target")
	old.disconnect(&name, pid)
}

func notifyMarker(s *connectionScenario, marker int64) {
	s.t.Helper()
	s.exec("CREATE TABLE dbc_marker(v integer)")
	fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbc_marker VALUES($1::integer)", 1, marker))
}

func notifyMarkerStep(marker int64) fixture.Step {
	return fixture.Select("SELECT v FROM dbc_marker", []string{"v"}, []string{"INT4"}, [][]any{{marker}})
}

func notifyAbsent(s *connectionScenario, name string) {
	s.t.Helper()
	s.run(notifyStep(s, notifyDefault, nil))
	s.notifyError(notifyMissing(notifyNamed, name, name))
}

func notifyQueue(s *connectionScenario, name *string, pid int32, channel, payload string) {
	s.t.Helper()
	notifyBuffered(s, name, pid, "NOTIFY "+channel+","+fixture.PreparedReferenceLiteral(payload))
}

func notifyConsumeOne(s *connectionScenario, name *string, pid int32, channel, payload string) {
	s.t.Helper()
	q, args := notifyDefault, []any(nil)
	if name != nil {
		q, args = notifyNamed, []any{*name}
	}
	s.run(notifyStep(s, q, notifyBatch(channel, pid, payload), args...))
	s.run(notifyStep(s, q, nil, args...))
}
