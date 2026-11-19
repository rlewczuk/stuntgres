package spq_test

import (
	"reflect"
	"strings"
	"testing"

	"stuntgres/bindings/libspq/spq"
)

// Independently transcribed from the design's fixed no-TLS/no-GSS table.
func goldenOptions() []spq.Option {
	return []spq.Option{
		{"service", new("PGSERVICE"), nil, nil, "Database-Service", "", 20},
		{"user", new("PGUSER"), nil, nil, "Database-User", "", 20},
		{"password", new("PGPASSWORD"), nil, nil, "Database-Password", "*", 20},
		{"passfile", new("PGPASSFILE"), nil, nil, "Database-Password-File", "", 64},
		{"channel_binding", new("PGCHANNELBINDING"), new("disable"), nil, "Channel-Binding", "", 8},
		{"connect_timeout", new("PGCONNECT_TIMEOUT"), nil, nil, "Connect-timeout", "", 10},
		{"dbname", new("PGDATABASE"), nil, nil, "Database-Name", "", 20},
		{"host", new("PGHOST"), nil, nil, "Database-Host", "", 40},
		{"hostaddr", new("PGHOSTADDR"), nil, nil, "Database-Host-IP-Address", "", 45},
		{"port", new("PGPORT"), new("5432"), nil, "Database-Port", "", 6},
		{"client_encoding", new("PGCLIENTENCODING"), nil, nil, "Client-Encoding", "", 10},
		{"options", new("PGOPTIONS"), new(""), nil, "Backend-Options", "", 40},
		{"application_name", new("PGAPPNAME"), nil, nil, "Application-Name", "", 64},
		{"fallback_application_name", nil, nil, nil, "Fallback-Application-Name", "", 64},
		{"keepalives", nil, nil, nil, "TCP-Keepalives", "", 1},
		{"keepalives_idle", nil, nil, nil, "TCP-Keepalives-Idle", "", 10},
		{"keepalives_interval", nil, nil, nil, "TCP-Keepalives-Interval", "", 10},
		{"keepalives_count", nil, nil, nil, "TCP-Keepalives-Count", "", 10},
		{"tcp_user_timeout", nil, nil, nil, "TCP-User-Timeout", "", 10},
		{"sslmode", new("PGSSLMODE"), new("disable"), nil, "SSL-Mode", "", 12},
		{"sslnegotiation", new("PGSSLNEGOTIATION"), new("postgres"), nil, "SSL-Negotiation", "", 9},
		{"sslcompression", new("PGSSLCOMPRESSION"), new("0"), nil, "SSL-Compression", "", 1},
		{"sslcert", new("PGSSLCERT"), nil, nil, "SSL-Client-Cert", "", 64},
		{"sslkey", new("PGSSLKEY"), nil, nil, "SSL-Client-Key", "", 64},
		{"sslcertmode", new("PGSSLCERTMODE"), nil, nil, "SSL-Client-Cert-Mode", "", 8},
		{"sslpassword", nil, nil, nil, "SSL-Client-Key-Password", "*", 20},
		{"sslrootcert", new("PGSSLROOTCERT"), nil, nil, "SSL-Root-Certificate", "", 64},
		{"sslcrl", new("PGSSLCRL"), nil, nil, "SSL-Revocation-List", "", 64},
		{"sslcrldir", new("PGSSLCRLDIR"), nil, nil, "SSL-Revocation-List-Dir", "", 64},
		{"sslsni", new("PGSSLSNI"), new("1"), nil, "SSL-SNI", "", 1},
		{"requirepeer", new("PGREQUIREPEER"), nil, nil, "Require-Peer", "", 10},
		{"require_auth", new("PGREQUIREAUTH"), nil, nil, "Require-Auth", "", 14},
		{"min_protocol_version", new("PGMINPROTOCOLVERSION"), nil, nil, "Min-Protocol-Version", "", 6},
		{"max_protocol_version", new("PGMAXPROTOCOLVERSION"), nil, nil, "Max-Protocol-Version", "", 6},
		{"ssl_min_protocol_version", new("PGSSLMINPROTOCOLVERSION"), new("TLSv1.2"), nil, "SSL-Minimum-Protocol-Version", "", 8},
		{"ssl_max_protocol_version", new("PGSSLMAXPROTOCOLVERSION"), nil, nil, "SSL-Maximum-Protocol-Version", "", 8},
		{"gssencmode", new("PGGSSENCMODE"), new("disable"), nil, "GSSENC-Mode", "", 8},
		{"krbsrvname", new("PGKRBSRVNAME"), new("postgres"), nil, "Kerberos-service-name", "", 20},
		{"gsslib", new("PGGSSLIB"), nil, nil, "GSS-library", "", 7},
		{"gssdelegation", new("PGGSSDELEGATION"), new("0"), nil, "GSS-delegation", "", 1},
		{"replication", nil, nil, nil, "Replication", "D", 5},
		{"target_session_attrs", new("PGTARGETSESSIONATTRS"), new("any"), nil, "Target-Session-Attrs", "", 15},
		{"load_balance_hosts", new("PGLOADBALANCEHOSTS"), new("disable"), nil, "Load-Balance-Hosts", "", 8},
		{"scram_client_key", nil, nil, nil, "SCRAM-Client-Key", "D", 64},
		{"scram_server_key", nil, nil, nil, "SCRAM-Server-Key", "D", 64},
		{"oauth_issuer", nil, nil, nil, "OAuth-Issuer", "", 40},
		{"oauth_client_id", nil, nil, nil, "OAuth-Client-ID", "", 40},
		{"oauth_client_secret", nil, nil, nil, "OAuth-Client-Secret", "*", 40},
		{"oauth_scope", nil, nil, nil, "OAuth-Scope", "", 15},
		{"sslkeylogfile", nil, nil, nil, "SSL-Key-Log-File", "D", 64},
	}
}

func assertOptions(t *testing.T, got []spq.Option, values map[string]string) {
	t.Helper()
	want := goldenOptions()
	for i := range want {
		if v, ok := values[want[i].Keyword]; ok {
			want[i].Val = new(v)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %#v; want literal metadata and values %v", got, values)
	}
}

func assertParseError(t *testing.T, got []spq.Option, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v; want %q", err, want)
	}
	if len(got) != 0 {
		t.Fatalf("error returned partial options: %#v", got)
	}
}

func TestSPQConninfoKeywordValue(t *testing.T) {
	cases := []struct {
		name, input string
		values      map[string]string
	}{
		{"empty", "", nil},
		{"whitespace", " \t\n\v\f\r", nil},
		{"long_uri", "postgresql://x", map[string]string{"host": "x"}},
		{"short_uri", "postgres://x", map[string]string{"host": "x"}},
		{"plain", "host=h1 user=u1", map[string]string{"host": "h1", "user": "u1"}},
		{"around_equals", "host \t=\n h1", map[string]string{"host": "h1"}},
		{"all_separators", " \thost\v=\fh1\ruser\n=\tu1\n", map[string]string{"host": "h1", "user": "u1"}},
		{"escaped_space", `host=a\ b`, map[string]string{"host": "a b"}},
		{"quoted_escapes", `password='a\'b\\c'`, map[string]string{"password": `a'b\c`}},
		{"equals_in_value", "host=a=b", map[string]string{"host": "a=b"}},
		{"replacement", "host=h1 host=h2", map[string]string{"host": "h2"}},
		{"empty_unquoted", "host=", map[string]string{"host": ""}},
		{"empty_quoted", "host='' user=alice", map[string]string{"host": "", "user": "alice"}},
		{"skip_after_equals", "host= user=alice", map[string]string{"host": "user=alice"}},
		{"alias_one", "requiressl=1", map[string]string{"sslmode": "require"}},
		{"alias_prefix", "requiressl=10", map[string]string{"sslmode": "require"}},
		{"alias_zero", "requiressl=0", map[string]string{"sslmode": "prefer"}},
		{"alias_empty", "requiressl=", map[string]string{"sslmode": "prefer"}},
		{"alias_then_mode", "requiressl=1 sslmode=disable", map[string]string{"sslmode": "disable"}},
		{"mode_then_alias", "sslmode=disable requiressl=1", map[string]string{"sslmode": "require"}},
		{"unicode_not_space", "host=\u00a0", map[string]string{"host": "\u00a0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := spq.ParseConninfo(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			assertOptions(t, got, tc.values)
		})
	}
	for _, tc := range []struct{ input, errorText string }{
		{"host", `missing "=" after "host" in connection info string`},
		{"host='x", "unterminated quoted string in connection info string"},
		{"bogus=x", `invalid connection option "bogus"`},
		{"POSTGRES://x", `missing "=" after "POSTGRES://x" in connection info string`},
	} {
		t.Run(tc.input, func(t *testing.T) {
			got, err := spq.ParseConninfo(tc.input)
			assertParseError(t, got, err, tc.errorText)
		})
	}
}

func TestSPQConninfoParams(t *testing.T) {
	cases := []struct {
		name         string
		keys, values []string
		expand       bool
		want         map[string]string
		errorText    string
	}{
		{name: "empty"},
		{name: "empty_keeps_prior", keys: []string{"host", "host"}, values: []string{"h1", ""}, want: map[string]string{"host": "h1"}},
		{name: "empty_unknown", keys: []string{"bogus"}, values: []string{""}},
		{name: "unknown", keys: []string{"bogus"}, values: []string{"x"}, errorText: `invalid connection option "bogus"`},
		{name: "expanded_middle", keys: []string{"host", "dbname", "user"}, values: []string{"h0", "host=h1 user=u1", "u2"}, expand: true, want: map[string]string{"host": "h1", "user": "u2"}},
		{name: "expanded_reverse", keys: []string{"user", "dbname", "host"}, values: []string{"u0", "host=h1 user=u1", "h2"}, expand: true, want: map[string]string{"host": "h2", "user": "u1"}},
		{name: "plain_database", keys: []string{"dbname"}, values: []string{"literal"}, expand: true, want: map[string]string{"dbname": "literal"}},
		{name: "disabled", keys: []string{"dbname"}, values: []string{"host=h1"}, want: map[string]string{"dbname": "host=h1"}},
		{name: "later_literal_after_expansion", keys: []string{"dbname", "dbname"}, values: []string{"host=h1", "user=u2"}, expand: true, want: map[string]string{"host": "h1", "dbname": "user=u2"}},
		{name: "later_literal_after_plain", keys: []string{"dbname", "dbname"}, values: []string{"plain", "host=h1"}, expand: true, want: map[string]string{"dbname": "host=h1"}},
		{name: "empty_first_blocks", keys: []string{"dbname", "dbname"}, values: []string{"", "host=h1"}, expand: true, want: map[string]string{"dbname": "host=h1"}},
		{name: "expanded_empty_overwrites", keys: []string{"host", "dbname"}, values: []string{"h0", "host=''"}, expand: true, want: map[string]string{"host": ""}},
		{name: "expanded_unset_preserves", keys: []string{"host", "dbname"}, values: []string{"h0", "user=u1"}, expand: true, want: map[string]string{"host": "h0", "user": "u1"}},
		{name: "prescan_error_precedence", keys: []string{"bogus", "dbname"}, values: []string{"x", "host='x"}, expand: true, errorText: "unterminated quoted string in connection info string"},
		{name: "raw_alias_rejected", keys: []string{"requiressl"}, values: []string{"1"}, errorText: `invalid connection option "requiressl"`},
		{name: "empty_alias_skipped", keys: []string{"requiressl"}, values: []string{""}},
		{name: "expanded_alias", keys: []string{"dbname"}, values: []string{"requiressl=1"}, expand: true, want: map[string]string{"sslmode": "require"}},
		{name: "expanded_long_uri", keys: []string{"dbname"}, values: []string{"postgresql://x"}, expand: true, want: map[string]string{"host": "x"}},
		{name: "expanded_short_uri", keys: []string{"dbname"}, values: []string{"postgres://x"}, expand: true, want: map[string]string{"host": "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := spq.ParseParams(tc.keys, tc.values, tc.expand)
			if tc.errorText != "" {
				assertParseError(t, got, err, tc.errorText)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertOptions(t, got, tc.want)
		})
	}
}

func defaultValues() map[string]string {
	return map[string]string{"user": "postgres", "dbname": "postgres", "channel_binding": "disable", "port": "5432", "options": "", "sslmode": "disable", "sslnegotiation": "postgres", "sslcompression": "0", "sslsni": "1", "ssl_min_protocol_version": "TLSv1.2", "gssencmode": "disable", "krbsrvname": "postgres", "gssdelegation": "0", "target_session_attrs": "any", "load_balance_hosts": "disable"}
}

func TestSPQConninfoOptionTable(t *testing.T) {
	if spq.Version != "0.1.0" || spq.LibVersion != 180006 {
		t.Fatalf("versions = %q, %d", spq.Version, spq.LibVersion)
	}
	factories := []struct {
		name   string
		make   func() []spq.Option
		values map[string]string
	}{
		{"defaults", spq.DefaultOptions, defaultValues()},
		{"conninfo", func() []spq.Option {
			v, err := spq.ParseConninfo("host=h1")
			if err != nil {
				t.Fatal(err)
			}
			return v
		}, map[string]string{"host": "h1"}},
		{"params", func() []spq.Option {
			v, err := spq.ParseParams([]string{"host"}, []string{"h1"}, false)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}, map[string]string{"host": "h1"}},
	}
	// Check every returned pointer cell, including equal-text metadata/defaults,
	// is unique within and across API results.
	seen := make(map[*string]string)
	for _, factory := range factories {
		for range 2 {
			got := factory.make()
			assertOptions(t, got, factory.values)
			for _, row := range got {
				for category, p := range map[string]*string{"EnvVar": row.EnvVar, "Compiled": row.Compiled, "Val": row.Val} {
					if p == nil {
						continue
					}
					if prior, ok := seen[p]; ok {
						t.Fatalf("%s %s %s aliases %s", factory.name, row.Keyword, category, prior)
					}
					seen[p] = factory.name + "/" + row.Keyword + "/" + category
				}
			}
		}
	}
	for _, factory := range factories {
		t.Run(factory.name+"_mutation", func(t *testing.T) {
			// Change one field at a time and compare the entire result to an
			// independent literal expectation: no other row or field may change.
			for i := range goldenOptions() {
				for field := range 7 {
					got := factory.make()
					want := goldenOptions()
					for j := range want {
						if v, ok := factory.values[want[j].Keyword]; ok {
							want[j].Val = new(v)
						}
					}
					switch field {
					case 0:
						got[i].Keyword = "changed"
						want[i].Keyword = "changed"
					case 1:
						if got[i].EnvVar == nil {
							continue
						}
						*got[i].EnvVar = "changed"
						*want[i].EnvVar = "changed"
					case 2:
						if got[i].Compiled == nil {
							continue
						}
						*got[i].Compiled = "changed"
						*want[i].Compiled = "changed"
					case 3:
						if got[i].Val == nil {
							continue
						}
						*got[i].Val = "changed"
						*want[i].Val = "changed"
					case 4:
						got[i].Label = "changed"
						want[i].Label = "changed"
					case 5:
						got[i].DispChar = "changed"
						want[i].DispChar = "changed"
					case 6:
						got[i].DispSize = -1
						want[i].DispSize = -1
					}
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("row %d field %d mutation changed another field", i, field)
					}
					for _, other := range factories {
						assertOptions(t, other.make(), other.values)
					}
				}
			}
		})
	}
	empty, err := spq.ParseConninfo("")
	if err != nil {
		t.Fatal(err)
	}
	assertOptions(t, empty, nil)
}

func TestSPQConninfoEffective(t *testing.T) {
	long := strings.Repeat("a", 62) + "éz"
	clipped := strings.Repeat("a", 62)
	for _, tc := range []struct{ name, input, user, db string }{
		{"defaults", "", "postgres", "postgres"},
		{"empty", "user='' dbname=''", "postgres", "postgres"},
		{"explicit", "user=alice dbname=app", "alice", "app"},
		{"database_defaults_to_user", "user=alice", "alice", "alice"},
		{"clipped_user", "user=" + long, clipped, clipped},
		{"clipped_database", "user=alice dbname=" + long, "alice", clipped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := "conninfo-effective-" + tc.name
			t.Cleanup(func() {
				if err := spq.DropCluster(host, "5432"); err != nil {
					t.Error(err)
				}
			})
			input := "host=" + host + " " + tc.input
			raw, err := spq.ParseConninfo(input)
			if err != nil {
				t.Fatal(err)
			}
			conn := spq.Connect(input)
			t.Cleanup(conn.Close)
			if conn.Status() != spq.ConnectionOK {
				t.Fatal(conn.ErrorMessage())
			}
			want := defaultValues()
			want["host"], want["user"], want["dbname"] = host, tc.user, tc.db
			first, second := conn.Conninfo(), conn.Conninfo()
			assertOptions(t, first, want)
			assertOptions(t, second, want)
			for i := range first {
				for _, p := range []*string{first[i].EnvVar, first[i].Compiled, first[i].Val} {
					if p != nil {
						*p = "mutated"
					}
				}
				first[i].Keyword = "mutated"
			}
			assertOptions(t, second, want)
			assertOptions(t, conn.Conninfo(), want)
			again, err := spq.ParseConninfo(input)
			if err != nil || !reflect.DeepEqual(raw, again) {
				t.Fatalf("raw parsing changed: %v, %v", again, err)
			}
			rawValues := map[string]string{"host": host}
			switch tc.name {
			case "empty":
				rawValues["user"], rawValues["dbname"] = "", ""
			case "explicit":
				rawValues["user"], rawValues["dbname"] = "alice", "app"
			case "database_defaults_to_user":
				rawValues["user"] = "alice"
			case "clipped_user":
				rawValues["user"] = long
			case "clipped_database":
				rawValues["user"], rawValues["dbname"] = "alice", long
			}
			assertOptions(t, raw, rawValues)
			conn.Close()
			assertOptions(t, second, want)
		})
	}
}
