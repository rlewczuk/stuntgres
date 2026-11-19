package spq_test

import (
	"stuntgres/bindings/libspq/spq"
	"testing"
)

func TestSPQConninfoURI(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        map[string]string
	}{
		{"prefix_only/long", "postgresql://", nil},
		{"prefix_only/short", "postgres://", nil},
		{"userinfo", "postgres://alice@h", map[string]string{"user": "alice", "host": "h"}},
		{"full", "postgresql://alice:secret@h:5433/db", map[string]string{"user": "alice", "password": "secret", "host": "h", "port": "5433", "dbname": "db"}},
		{"host", "postgresql://h", map[string]string{"host": "h"}},
		{"port", "postgresql://h:5433", map[string]string{"host": "h", "port": "5433"}},
		{"multihost", "postgresql://h1:1,h2,h3:3/db", map[string]string{"host": "h1,h2,h3", "port": "1,,3", "dbname": "db"}},
		{"ipv6", "postgresql://[::1]:5433/db", map[string]string{"host": "::1", "port": "5433", "dbname": "db"}},
		{"database", "postgresql:///db", map[string]string{"dbname": "db"}},
		{"query_settings", "postgresql://h/db?application_name=app&client_encoding=UTF8&ssl=true", map[string]string{"host": "h", "dbname": "db", "application_name": "app", "client_encoding": "UTF8", "sslmode": "require"}},
		{"percent_components", "postgresql://u%20x:p%40x@h%2Fx/d%3Fx?application_name=a%20b", map[string]string{"user": "u x", "password": "p@x", "host": "h/x", "dbname": "d?x", "application_name": "a b"}},
		{"percent_port_key", "postgresql://h%31:%35%34%33%33/d?%75ser=alice", map[string]string{"host": "h1", "port": "5433", "dbname": "d", "user": "alice"}},
		{"query_override", "postgresql://h/db?host=other&host=last", map[string]string{"host": "last", "dbname": "db"}},
		{"empty_hierarchy", "postgresql://:@/", nil},
		{"empty_password", "postgresql://alice:@h/", map[string]string{"user": "alice", "host": "h"}},
		{"empty_user", "postgresql://:secret@/", map[string]string{"password": "secret"}},
		{"query_empty", "postgresql://u:p@h/db?user=&password=&host=&port=&dbname=", map[string]string{"user": "", "password": "", "host": "", "port": "", "dbname": ""}},
		{"plus", "postgresql://a+b/p+q?application_name=x+y", map[string]string{"host": "a+b", "dbname": "p+q", "application_name": "x+y"}},
		{"trim_spaces", "postgresql:// h / db ?application_name= app ", map[string]string{"host": "h", "dbname": "db", "application_name": "app"}},
		{"encoded_spaces", "postgresql://%20h%20", map[string]string{"host": " h "}},
		{"non_space_bytes", "postgresql://\th\t/\u00a0db\u00a0", map[string]string{"host": "\th\t", "dbname": "\u00a0db\u00a0"}},
		{"trailing_ampersand", "postgresql://?user=alice&", map[string]string{"user": "alice"}},
		{"requiressl", "postgresql://?requiressl=1", map[string]string{"sslmode": "require"}},
		{"requiressl_zero", "postgresql://?requiressl=0", map[string]string{"sslmode": "prefer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := spq.ParseConninfo(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			assertOptions(t, got, tc.want)
		})
	}
	t.Run("diagnostics", func(t *testing.T) {
		for _, tc := range []struct{ name, input, want string }{
			{"missing_bracket", "postgresql://[", `end of string reached when looking for matching "]" in IPv6 host address in URI: "postgresql://["`},
			{"empty_ipv6", "postgresql://[]", `IPv6 host address may not be empty in URI: "postgresql://[]"`},
			{"after_bracket", "postgresql://[::1]x", `unexpected character "x" at position 19 in URI (expected ":" or "/"): "postgresql://[::1]x"`},
			{"extra_equals", "postgresql://?user=a=b", `extra key/value separator "=" in URI query parameter: "user"`},
			{"missing_equals", "postgresql://?user", `missing key/value separator "=" in URI query parameter: "user"`},
			{"unknown", "postgresql://?bogus=x", `invalid URI query parameter: "bogus"`},
			{"percent", "postgresql://h%", `invalid percent-encoded token: "h%"`},
			{"percent_short", "postgresql://h%2", `invalid percent-encoded token: "h%2"`},
			{"percent_nonhex", "postgresql://h%GG", `invalid percent-encoded token: "h%GG"`},
			{"nul", "postgresql://h%00", `forbidden value %00 in percent-encoded value: "h%00"`},
			{"space", "postgresql://a b", `unexpected spaces found in "a b", use percent-encoded spaces (%20) instead`},
			{"ssl_false", "postgresql://?ssl=false", `invalid URI query parameter: "ssl"`},
			{"empty_pair", "postgresql://?user=a&&host=h", `missing key/value separator "=" in URI query parameter: ""`},
			{"decode_before_unknown", "postgresql://?bogus=h%", `invalid percent-encoded token: "h%"`},
			{"decode_key_before_unknown", "postgresql://?bog%us=x", `invalid percent-encoded token: "bog%us"`},
		} {
			t.Run(tc.name, func(t *testing.T) { got, err := spq.ParseConninfo(tc.input); assertParseError(t, got, err, tc.want) })
		}
	})
}
