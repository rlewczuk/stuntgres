package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqlstate"
)

func TestConfiguredClusterBootstrapOwnership(t *testing.T) {
	name := `Cluster "owner"/` + strings.Repeat("x", 46) // 62 bytes; the following é cannot fit.
	e, err := engine.NewConfiguredCluster(t.Context(), core.Startup{BootstrapUser: name + "é-end", BootstrapPassword: "fixture bootstrap password"})
	if err != nil {
		t.Fatal(err)
	}
	roles := e.Roles()
	bootstrap := roles.BootstrapRef()
	d, err := roles.Descriptor(bootstrap)
	if err != nil || bootstrap.ID() != 10 || d.Name != name || !d.Login || !d.Superuser || !d.CreateDB || !d.CreateRole || !d.Replication || !d.Inherit || !d.BypassRLS {
		t.Fatalf("bootstrap identity: OID %d, name %q: %v", bootstrap.ID(), d.Name, err)
	}
	if !strings.HasPrefix(d.Password, "SCRAM-SHA-256$") {
		t.Fatal("root bootstrap did not retain a SCRAM verifier")
	}
	if _, ok := roles.Lookup("postgres"); ok {
		t.Fatal("found a separate postgres role")
	}
	assertBootstrapCatalogOwner(t, e, bootstrap)
	legacy := engine.New()
	defaultBootstrap, ok := legacy.Roles().Lookup("postgres")
	if !ok || defaultBootstrap.Ref == bootstrap || defaultBootstrap.Ref.ID() != 10 || defaultBootstrap.Password != "" {
		t.Fatal("ordinary engine lacks its own passwordless postgres role")
	}
	assertBootstrapCatalogOwner(t, legacy, defaultBootstrap.Ref)

	admin, end := enginetest.RoleOperation(t, e, name)
	defer end()
	enginetest.RoleExecute(t, e, admin, `CREATE ROLE postgres`)
	enginetest.RoleExecute(t, e, admin, `GRANT pg_monitor TO postgres`)
	roles = e.Roles()
	member, ok := roles.Lookup("postgres")
	if !ok || member.Ref == bootstrap {
		t.Fatal("ordinary postgres role did not get a distinct identity")
	}
	monitor := roles.LookupRef("pg_monitor")
	found := false
	for _, edge := range roles.Memberships() {
		if edge.Role == monitor && edge.Member == member.Ref {
			found = true
			if edge.Grantor != bootstrap {
				t.Fatalf("membership grantor is OID %d, want 10", edge.Grantor.ID())
			}
		}
	}
	if !found {
		t.Fatal("missing pg_monitor membership")
	}
	enginetest.RoleExecute(t, e, admin, `CREATE ROLE other_admin LOGIN SUPERUSER`)
	enginetest.RoleExecute(t, e, admin, `CREATE DATABASE first_clone`)
	seedRoles := e.Cluster.TemplateSeed.Engine.Roles()
	seed, err := seedRoles.Descriptor(seedRoles.BootstrapRef())
	if err != nil || seed.Name != name || seed.Ref == bootstrap || seed.Password != "" {
		t.Fatal("hidden template did not keep the bootstrap identity in its own passwordless domain", err)
	}

	other, endOther := enginetest.RoleOperation(t, e, "other_admin")
	defer endOther()
	oldName := catalog.QuoteIdentifier(name)
	enginetest.RoleExecute(t, e, other, `ALTER ROLE `+oldName+` RENAME TO renamed_admin`)
	enginetest.RoleExecute(t, e, other, `CREATE ROLE `+oldName)
	enginetest.RoleExecute(t, e, other, `CREATE DATABASE second_clone OWNER renamed_admin`)
	target, err := e.SelectDatabase(t.Context(), "second_clone")
	if err != nil {
		t.Fatal(err)
	}
	assertBootstrapCatalogOwner(t, target, bootstrap)
}

func assertBootstrapCatalogOwner(t *testing.T, e *core.Engine, bootstrap authorization.PrincipalRef) {
	t.Helper()
	read := e.CatalogRead()
	database := read.State().MustDatabase(e.Catalog.DatabaseAddress())
	namespace := read.MustNamespace(ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID})
	settingsView, ok := read.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.ConfigOID})
	if database.Owner != bootstrap || namespace.Owner != bootstrap || !ok || settingsView.Owner != bootstrap {
		t.Fatal("catalog owners do not match the database's bootstrap principal")
	}
	if entries := settingsView.Security.ACL.Entries; len(entries) == 0 || entries[0].Grantor != bootstrap {
		t.Fatal("pg_settings ACL did not retain its bootstrap grantor")
	}
}

func TestConfiguredClusterStartupSettingsOwnership(t *testing.T) {
	legacy := engine.New()
	// Warm the ordinary registry's reset cache before creating configured engines.
	defaultValues := legacy.Settings.SessionDefaults()
	assignments := []string{"MAX_CONNECTIONS=124", "max_connections=125", "shared_buffers=16MB", "fsync=off", "track_commit_timestamp=on", "Demo.Key=x=y"}
	first, err := engine.NewConfiguredCluster(t.Context(), core.Startup{Settings: assignments})
	if err != nil {
		t.Fatal(err)
	}
	assignments[1] = "max_connections=200"
	assignments[5] = "demo.key=changed"
	second, err := engine.NewConfiguredCluster(t.Context(), core.Startup{Settings: assignments})
	if err != nil {
		t.Fatal(err)
	}
	checkConnections := func(e *core.Engine, value int, source string) {
		t.Helper()
		d, err := e.Settings.Lookup("max_connections")
		if err != nil || d.BootValue().Number != 100 || d.DefaultValue().Number != float64(value) {
			t.Fatalf("max_connections boot/default = %v/%v, want 100/%d (%v)", d.BootValue().Number, d.DefaultValue().Number, value, err)
		}
		if source == "" {
			if d.NativeStartup != nil {
				t.Fatal("ordinary engine unexpectedly acquired a startup assignment")
			}
		} else if d.NativeStartup == nil || d.NativeStartup.Source != source || d.NativeStartup.ResetNull {
			t.Fatalf("max_connections startup source/reset = %+v, want %q/non-null", d.NativeStartup, source)
		}
	}
	checkConnections(first, 125, "command line")
	checkConnections(second, 200, "command line")
	checkConnections(legacy, 100, "")
	buffers, err := first.Settings.Lookup("shared_buffers")
	if err != nil || buffers.DefaultValue().Number != 2048 || buffers.Format(buffers.DefaultValue()) != "16MB" {
		t.Fatalf("shared_buffers did not capture 16MB as 2048 blocks: %v", err)
	}
	track, _ := first.Settings.Lookup("track_commit_timestamp")
	if track.BootValue().Boolean || !first.Visibility.TracksCommitTimestamps() || legacy.Visibility.TracksCommitTimestamps() {
		t.Fatal("track_commit_timestamp did not affect runtime without changing the boot value")
	}
	if _, err := first.Settings.Lookup("demo.key"); err == nil {
		t.Fatal("startup placeholder became a registered GUC definition")
	}
	if _, ok := defaultValues.Text["demo.key"]; ok || defaultValues.Typed["max_connections"].Number != 100 {
		t.Fatal("cluster startup mutated the ordinary reset cache")
	}

	op, end := enginetest.RoleOperation(t, first, "postgres")
	defer end()
	enginetest.RoleExecute(t, first, op, `CREATE DATABASE startup_clone`)
	target, err := first.SelectDatabase(t.Context(), "startup_clone")
	if err != nil {
		t.Fatal(err)
	}
	checkConnections(target, 125, "command line")
	if !target.Visibility.TracksCommitTimestamps() {
		t.Fatal("startup clone did not enable commit-timestamp tracking")
	}
	provider := clusterUnitDefaultProvider{"work_mem": "5MB"}
	s, err := enginetest.OpenSession(t.Context(), target, session.SessionStart{ID: enginetest.NextSessionID(), Defaults: provider}, target.Roles().BootstrapRef())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.RequestEnd(session.CleanClose)
		if err := s.WaitEnd(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	if s.Settings.Defaults["demo.key"] != "x=y" || !s.Settings.Placeholders["demo.key"] || s.Settings.Defaults["work_mem"] != "5MB" {
		t.Fatal("provider-backed target lost its independent command-line reset image")
	}
	if op.Session.Settings.Defaults["demo.key"] != "x=y" || second.Settings.SessionDefaults().Text["demo.key"] != "changed" {
		t.Fatal("other startup assignments mutated the first cluster's placeholder")
	}

	for _, test := range []struct{ assignment, code, message string }{
		{"max_connections=abc", "22023", `invalid value for parameter "max_connections": "abc"`},
		{"foo=bar", "42704", `unrecognized configuration parameter "foo"`},
		{"bad..key=value", "42602", `invalid configuration parameter name "bad..key"`},
		{"server_version=1", "55P02", `parameter "server_version" cannot be changed`},
	} {
		// An invalid assignment cannot be hidden by a later valid occurrence.
		rejected, err := engine.NewConfiguredCluster(t.Context(), core.Startup{Settings: []string{"max_connections=207", "demo.key=reject", test.assignment, "max_connections=150"}})
		var diagnostic *sqlstate.Error
		if rejected != nil || !errors.As(err, &diagnostic) || diagnostic.Code != test.code || diagnostic.Message != test.message {
			t.Errorf("startup of %q returned %v, want %s %q and no engine", test.assignment, err, test.code, test.message)
		}
	}
	checkConnections(first, 125, "command line")
	checkConnections(legacy, 100, "")
}

func TestConfiguredClusterConnectionReserves(t *testing.T) {
	for _, test := range []struct {
		options []string
		message string
	}{
		{[]string{"max_connections=3"}, `"superuser_reserved_connections" (3) plus "reserved_connections" (0) must be less than "max_connections" (3)`},
		{[]string{"max_connections=7", "superuser_reserved_connections=2", "reserved_connections=5"}, `"superuser_reserved_connections" (2) plus "reserved_connections" (5) must be less than "max_connections" (7)`},
	} {
		e, err := engine.NewConfiguredCluster(t.Context(), core.Startup{Settings: test.options})
		if e != nil || err == nil || err.Error() != test.message {
			t.Errorf("startup %v: got %v, want %q without a cluster", test.options, err, test.message)
		}
	}
	// Each typed assignment is valid, but only the final total is admissible.
	options := []string{"max_connections=3", "reserved_connections=2", "max_connections=6"}
	if _, err := engine.NewConfiguredCluster(t.Context(), core.Startup{Settings: options}); err != nil {
		t.Fatal(err)
	}
}

func TestConfiguredClusterStatementStatisticsCapacity(t *testing.T) {
	e, err := engine.NewConfiguredCluster(t.Context(), core.Startup{Settings: []string{"pg_stat_statements.max=100"}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1, 0)
	for _, test := range []struct {
		stats *statistics.Statements
		evict bool
	}{{e.Cluster.StatementStatistics, true}, {engine.New().Cluster.StatementStatistics, false}} {
		for i := int64(1); i <= 101; i++ {
			key := statistics.StatementKey{UserID: 10, QueryID: i, TopLevel: true}
			token := test.stats.Begin(key, key, "SELECT", at)
			test.stats.RecordExecution(token, statistics.StatementRecord{Key: key, At: at, Rows: 1})
			test.stats.Release(token)
		}
		count, dealloc := len(test.stats.Snapshot()), test.stats.Info().Dealloc
		if test.evict && (count > 100 || dealloc != 1) || !test.evict && (count != 101 || dealloc != 0) {
			t.Fatalf("configured=%v: got %d stored statements and %d evictions", test.evict, count, dealloc)
		}
	}
}

func TestConfiguredClusterSQLRoleSCRAMIterations(t *testing.T) {
	e, err := engine.NewConfiguredCluster(t.Context(), core.Startup{Settings: []string{"scram_iterations=1234"}})
	if err != nil {
		t.Fatal(err)
	}
	admin, end := enginetest.RoleOperation(t, e, "postgres")
	defer end()
	checkIterations := func(want string) {
		t.Helper()
		role, ok := e.Roles().Lookup("fresh")
		if !ok || !strings.HasPrefix(role.Password, "SCRAM-SHA-256$"+want+":") {
			t.Fatalf("fresh role verifier did not use %s SCRAM iterations", want)
		}
	}
	enginetest.RoleExecute(t, e, admin, `CREATE ROLE fresh PASSWORD 'first fixture password'`)
	checkIterations("1234")
	enginetest.RoleExecute(t, e, admin, `SET scram_iterations = 2345`)
	enginetest.RoleExecute(t, e, admin, `ALTER ROLE fresh PASSWORD 'second fixture password'`)
	checkIterations("2345")
}

func TestConfiguredClusterDeferredClientSettingAuthority(t *testing.T) {
	const pgcrypto = settings.PgcryptoBuiltinCrypto
	const autoExplain = "auto_explain.log_min_duration"
	e, err := engine.NewConfiguredCluster(t.Context(), core.Startup{
		Settings: []string{pgcrypto + "=off", autoExplain + "=41ms"},
	})
	if err != nil {
		t.Fatal(err)
	}
	admin, end := enginetest.RoleOperation(t, e, "postgres")
	defer end()
	for _, setup := range []string{
		`CREATE ROLE placeholder_denied LOGIN`,
		`CREATE ROLE placeholder_granted LOGIN`,
		`CREATE ROLE placeholder_loader SUPERUSER`,
		`GRANT placeholder_loader TO placeholder_denied, placeholder_granted`,
		`ALTER ROLE placeholder_denied SET auto_explain.log_min_duration = '37ms'`,
	} {
		enginetest.RoleExecute(t, e, admin, setup)
	}
	for _, test := range []struct {
		role, crypto      string
		duration          float64
		cryptoSource      session.DefaultSource
		autoExplainSource session.DefaultSource
	}{
		{"placeholder_denied", "off", 37, session.DefaultSourceCommandLine, session.DefaultSourceUser},
		{"placeholder_granted", "on", 7, session.DefaultSourceClient, session.DefaultSourceClient},
	} {
		t.Run(test.role, func(t *testing.T) {
			ref, err := e.ResolveLogin(test.role)
			if err != nil {
				t.Fatal(err)
			}
			provider := clusterUnitClientPlaceholders{
				custom: map[string]string{pgcrypto: "on", autoExplain: "7ms"},
			}
			s, err := enginetest.OpenSession(t.Context(), e, session.SessionStart{ID: enginetest.NextSessionID(), Defaults: provider}, ref)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				s.RequestEnd(session.CleanClose)
				if err := s.WaitEnd(context.Background()); err != nil {
					t.Error(err)
				}
			})
			client, err := s.Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer client.Done()
			// Loading as a superuser must not supply authority on behalf of
			// a different authenticated principal. A grant after login but
			// before registration must authorize that original principal.
			enginetest.RoleExecute(t, e, client, `SET ROLE placeholder_loader`)
			if test.cryptoSource == session.DefaultSourceClient {
				enginetest.RoleExecute(t, e, admin, `GRANT SET ON PARAMETER pgcrypto.builtin_crypto_enabled TO placeholder_granted`)
				enginetest.RoleExecute(t, e, admin, `GRANT SET ON PARAMETER auto_explain.log_min_duration TO placeholder_granted`)
			}
			s.Transactions.Mu.Lock()
			e.Mu.Lock()
			cryptoErr := e.InitializePgcryptoLocked(client, "")
			warnings, explainErr := e.ActivateAutoExplainLocked(client)
			e.Mu.Unlock()
			s.Transactions.Mu.Unlock()
			if cryptoErr != nil || explainErr != nil {
				t.Fatal(cryptoErr, explainErr)
			}
			if test.cryptoSource == session.DefaultSourceClient {
				if len(warnings) != 0 {
					t.Fatal("authorized client assignment was warned about", warnings)
				}
			} else if len(warnings) != 1 || warnings[0].Code != "42501" {
				t.Fatal("auto_explain did not reject the login's unprivileged assignment", warnings)
			}
			s.Settings.Mu.Lock()
			crypto := s.Settings.TypedValue(pgcrypto)
			duration := s.Settings.TypedValue(autoExplain)
			cryptoSource, autoExplainSource := s.Settings.DefaultSources[pgcrypto], s.Settings.DefaultSources[autoExplain]
			s.Settings.Mu.Unlock()
			if crypto.Text != test.crypto || duration.Number != test.duration ||
				cryptoSource != test.cryptoSource || autoExplainSource != test.autoExplainSource {
				t.Fatalf("promoted defaults: crypto %q from %v, duration %v from %v", crypto.Text, cryptoSource, duration.Number, autoExplainSource)
			}
			var diagnostic *sqlstate.Error
			err = s.Settings.CheckPgcryptoBuiltinCrypto(false)
			if test.crypto == "off" {
				if !errors.As(err, &diagnostic) || diagnostic.Code != "XX000" || diagnostic.Message != "use of built-in crypto functions is disabled" {
					t.Fatal("denied startup value relaxed the trusted crypto policy", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConfiguredClusterDeferredClientResetReplay(t *testing.T) {
	const pgcrypto = settings.PgcryptoBuiltinCrypto
	const autoExplain = "auto_explain.log_min_duration"
	e, err := engine.NewConfiguredCluster(t.Context(), core.Startup{
		Settings: []string{pgcrypto + "=off", autoExplain + "=41ms"},
	})
	if err != nil {
		t.Fatal(err)
	}
	admin, end := enginetest.RoleOperation(t, e, "postgres")
	defer end()
	enginetest.RoleExecute(t, e, admin, `CREATE ROLE placeholder_reset LOGIN`)
	login, err := e.ResolveLogin("placeholder_reset")
	if err != nil {
		t.Fatal(err)
	}
	provider := clusterUnitClientPlaceholders{
		custom: map[string]string{pgcrypto: "on", autoExplain: "7ms"},
	}
	s, err := enginetest.OpenSession(t.Context(), e, session.SessionStart{ID: enginetest.NextSessionID(), Defaults: provider}, login)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.RequestEnd(session.CleanClose)
		if err := s.WaitEnd(context.Background()); err != nil {
			t.Error(err)
		}
	})
	op, err := s.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	exec := func(statement string) {
		t.Helper()
		enginetest.RoleExecute(t, e, op, statement)
	}
	expect := func(name, want string) {
		t.Helper()
		if got, ok := s.Setting(name); !ok || got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	exec("BEGIN")
	exec("RESET " + pgcrypto)
	exec("RESET " + autoExplain)
	exec("SET LOCAL " + pgcrypto + " = 'fips'")
	exec("SET LOCAL " + autoExplain + " = '11ms'")
	expect(pgcrypto, "fips")
	expect(autoExplain, "11ms")
	exec("SAVEPOINT before_registration")

	s.Transactions.Mu.Lock()
	e.Mu.Lock()
	cryptoErr := e.InitializePgcryptoLocked(op, "")
	_, explainErr := e.ActivateAutoExplainLocked(op)
	e.Mu.Unlock()
	s.Transactions.Mu.Unlock()
	if cryptoErr != nil || explainErr != nil {
		t.Fatal(cryptoErr, explainErr)
	}
	exec("ROLLBACK TO SAVEPOINT before_registration")
	expect(pgcrypto, "off")
	expect(autoExplain, "41ms")
	exec("COMMIT")
	expect(pgcrypto, "off")
	expect(autoExplain, "41ms")

	enginetest.RoleExecute(t, e, admin, "GRANT SET ON PARAMETER "+pgcrypto+" TO placeholder_reset")
	enginetest.RoleExecute(t, e, admin, "GRANT SET ON PARAMETER "+autoExplain+" TO placeholder_reset")
	exec("SET " + pgcrypto + " = 'on'")
	exec("SET " + autoExplain + " = '13ms'")
	expect(pgcrypto, "on")
	expect(autoExplain, "13ms")
	exec("RESET " + pgcrypto)
	exec("RESET " + autoExplain)
	expect(pgcrypto, "off")
	expect(autoExplain, "41ms")
	var diagnostic *sqlstate.Error
	if err := s.Settings.CheckPgcryptoBuiltinCrypto(false); !errors.As(err, &diagnostic) || diagnostic.Code != "XX000" {
		t.Fatal("RESET revived unauthorized builtin crypto", err)
	}
}

type clusterUnitClientPlaceholders struct {
	clusterUnitDefaultProvider
	custom map[string]string
}

func (p clusterUnitClientPlaceholders) SessionDefaultPlaceholders() map[string]string {
	return p.custom
}

type clusterUnitDefaultProvider map[string]string

func (p clusterUnitDefaultProvider) SessionDefault(_ context.Context, d settings.Definition) (string, bool, error) {
	v, ok := p[d.Name]
	return v, ok, nil
}
