package spq

import (
	"reflect"
	"stuntgres/internal/sqlstate"
	"testing"
)

func literalOptions(values map[string]string) []Option {
	var options []Option
	for key, value := range values {
		v := value
		options = append(options, Option{Keyword: key, Val: &v})
	}
	return options
}

func TestSPQConninfoResolve(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values map[string]string
		want   target
	}{
		{"defaults", nil, target{user: "postgres", database: "postgres", host: "localhost", port: "5432", cluster: "localhost:5432"}},
		{"user_database", map[string]string{"user": "alice"}, target{user: "alice", database: "alice", host: "localhost", port: "5432", cluster: "localhost:5432"}},
		{"empty_database", map[string]string{"user": "alice", "dbname": ""}, target{user: "alice", database: "alice", host: "localhost", port: "5432", cluster: "localhost:5432"}},
		{"explicit_database", map[string]string{"user": "alice", "dbname": "app"}, target{user: "alice", database: "app", host: "localhost", port: "5432", cluster: "localhost:5432"}},
		{"empty_user", map[string]string{"user": ""}, target{user: "postgres", database: "postgres", host: "localhost", port: "5432", cluster: "localhost:5432"}},
		{"first_entries/address", map[string]string{"hostaddr": "addr1,addr2", "port": "5433,5434"}, target{user: "postgres", database: "postgres", host: "addr1", port: "5433", cluster: "addr1:5433"}},
		{"first_entries/host_priority", map[string]string{"host": "h1,h2", "hostaddr": "addr"}, target{user: "postgres", database: "postgres", host: "h1", port: "5432", cluster: "h1:5432"}},
		{"first_entries/empty_host", map[string]string{"host": "", "hostaddr": "addr"}, target{user: "postgres", database: "postgres", host: "addr", port: "5432", cluster: "addr:5432"}},
		{"first_entries/both_empty", map[string]string{"host": "", "hostaddr": ""}, target{user: "postgres", database: "postgres", host: "localhost", port: "5432", cluster: "localhost:5432"}},
		{"first_entries/selected_empty", map[string]string{"host": ",h2", "hostaddr": "addr", "port": ",5434"}, target{user: "postgres", database: "postgres", host: "", port: "5432", cluster: ":5432"}},
		{"first_entries/address_empty", map[string]string{"hostaddr": ",addr2"}, target{user: "postgres", database: "postgres", host: "", port: "5432", cluster: ":5432"}},
		{"leading_zero", map[string]string{"port": "05432"}, target{user: "postgres", database: "postgres", host: "localhost", port: "05432", cluster: "localhost:05432"}},
		{"minimum_port", map[string]string{"port": "1"}, target{user: "postgres", database: "postgres", host: "localhost", port: "1", cluster: "localhost:1"}},
		{"maximum_port", map[string]string{"port": "65535"}, target{user: "postgres", database: "postgres", host: "localhost", port: "65535", cluster: "localhost:65535"}},
		{"opaque_options", map[string]string{"password": " secret ", "options": "-x opaque", "sslmode": "invalid", "connect_timeout": "invalid"}, target{user: "postgres", database: "postgres", host: "localhost", port: "5432", cluster: "localhost:5432", password: " secret ", optionsText: "-x opaque"}},
		{"utf8_clip/user", map[string]string{"user": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaé"}, target{user: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", database: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", host: "localhost", port: "5432", cluster: "localhost:5432"}},
		{"utf8_clip/database", map[string]string{"dbname": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbé"}, target{user: "postgres", database: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", host: "localhost", port: "5432", cluster: "localhost:5432"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := literalOptions(tc.values)
			before := append([]Option(nil), options...)
			saved := make([]string, len(options))
			for i := range options {
				saved[i] = *options[i].Val
			}
			got, err := resolve(options)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("target = %#v; want %#v", got, tc.want)
			}
			if !reflect.DeepEqual(options, before) {
				t.Fatal("resolve mutated option records")
			}
			for i := range options {
				if *options[i].Val != saved[i] {
					t.Fatal("resolve mutated option values")
				}
			}
		})
	}
	t.Run("port_errors", func(t *testing.T) {
		for _, tc := range []struct{ input, want string }{
			{"0", `invalid port number: "0"`}, {"65536", `invalid port number: "65536"`}, {"abc", `invalid port number: "abc"`}, {"+1", `invalid port number: "+1"`}, {"-1", `invalid port number: "-1"`}, {" 1", `invalid port number: " 1"`}, {"1 ", `invalid port number: "1 "`},
		} {
			t.Run(tc.input, func(t *testing.T) {
				_, err := resolve(literalOptions(map[string]string{"port": tc.input}))
				if err == nil || err.Error() != tc.want {
					t.Fatalf("error = %v; want %q", err, tc.want)
				}
			})
		}
	})
	t.Run("helpers", func(t *testing.T) {
		for _, tc := range []struct{ input, want string }{{"", `""`}, {"alice", `"alice"`}, {`a"b`, `"a""b"`}} {
			if got := quoteIdent(tc.input); got != tc.want {
				t.Fatalf("quoteIdent(%q) = %q; want %q", tc.input, got, tc.want)
			}
		}
		for _, tc := range []struct{ input, want string }{
			{"short", "short"},
			{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
			{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaé", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaé"},
			{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaé", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		} {
			if got := clipName(tc.input); got != tc.want {
				t.Fatalf("clipName(%q) = %q; want %q", tc.input, got, tc.want)
			}
		}
	})
}

func TestSPQStartupSettings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values map[string]string
		want   map[string]string
	}{
		{"token_forms/separate", map[string]string{"options": "-c a=b"}, map[string]string{"a": "b"}},
		{"token_forms/attached", map[string]string{"options": "-ca=b"}, map[string]string{"a": "b"}},
		{"token_forms/long", map[string]string{"options": "--a=b"}, map[string]string{"a": "b"}},
		{"token_forms/all_whitespace", map[string]string{"options": " --a=1\t--b=2\n--c=3\r--d=4\v--e=5\f--f=6 "}, map[string]string{"a": "1", "b": "2", "c": "3", "d": "4", "e": "5", "f": "6"}},
		{"escapes", map[string]string{"options": `-c A=first --a=last --application_name=a\ b --path=a\\b`}, map[string]string{"a": "last", "application_name": "a b", "path": `a\b`}},
		{"escapes/tab", map[string]string{"options": "--a=x\\\ty"}, map[string]string{"a": "x\ty"}},
		{"literal_quotes_equals_empty", map[string]string{"options": "--a='literal' --b=x=y --c="}, map[string]string{"a": "'literal'", "b": "x=y", "c": ""}},
		{"ascii_only_case", map[string]string{"options": "--ÄBC=VaL"}, map[string]string{"Äbc": "VaL"}},
		{"missing_options", nil, map[string]string{}},
		{"empty_options", map[string]string{"options": ""}, map[string]string{}},
		{"override_order/explicit", map[string]string{"options": "--application_name=option --client_encoding=LATIN1", "application_name": "explicit", "fallback_application_name": "fallback", "client_encoding": "auto"}, map[string]string{"application_name": "explicit", "client_encoding": "UTF8"}},
		{"override_order/fallback", map[string]string{"options": "--application_name=option", "application_name": "", "fallback_application_name": "fallback"}, map[string]string{"application_name": "fallback"}},
		{"override_order/empty_keywords", map[string]string{"options": "--application_name=option --client_encoding=LATIN1", "application_name": "", "fallback_application_name": "", "client_encoding": ""}, map[string]string{"application_name": "option", "client_encoding": "LATIN1"}},
		{"override_order/encoding_verbatim", map[string]string{"client_encoding": "autoX"}, map[string]string{"client_encoding": "autoX"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := StartupSettings(literalOptions(tc.values))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("settings = %#v; want %#v", got, tc.want)
			}
			for k, v := range tc.want {
				actual, ok := got[k]
				if !ok || actual != v {
					t.Fatalf("settings = %#v; want %#v", got, tc.want)
				}
			}
		})
	}
	t.Run("diagnostics", func(t *testing.T) {
		for _, tc := range []struct{ name, input, want string }{
			{"escape", `--a=x\`, "unterminated escape in startup options"},
			{"missing", "-c", "missing setting in startup options"},
			{"unsupported", "-x", "unsupported startup option"},
			{"no_equals", "--a", "invalid setting in startup options"},
			{"empty_name", "--=x", "invalid setting in startup options"},
			{"tokenization_first", `-x --a=x\`, "unterminated escape in startup options"},
			{"no_partial", "--a=b -x", "unsupported startup option"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := StartupSettings(literalOptions(map[string]string{"options": tc.input}))
				diagnostic, ok := err.(*sqlstate.Error)
				if !ok {
					t.Fatalf("error = %T %v; want *sqlstate.Error", err, err)
				}
				want := &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "08P01", Message: tc.want}
				if !reflect.DeepEqual(diagnostic, want) || diagnostic.SQLState() != "08P01" {
					t.Fatalf("diagnostic = %#v; want %#v", diagnostic, want)
				}
				if len(got) != 0 {
					t.Fatalf("partial settings: %#v", got)
				}
			})
		}
	})
}
