package pgserver

import (
	"net/netip"
	"testing"
)

func TestServerClusterHBAMatching(t *testing.T) {
	rules, err := parseHBA([]HBARule{
		{Type: "local", Method: "trust"},
		{Type: "host", Address: "::ffff:127.0.0.0/104", Method: "trust"},
		{Type: "host", Address: "127.0.0.77/24", Method: "password"},
		{Type: "host", Address: "::1/128", Method: "md5"},
		{Type: "host", Address: "all", Method: "trust"},
		{Type: "host", Address: "all", Method: "scram-sha-256"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, address, want string
		local               bool
	}{
		{"local only", "", "trust", true},
		{"IPv4 skips IPv6-form trust and matches masked IPv4 CIDR", "127.0.0.1", "password", false},
		{"independent IPv6 loopback", "::1", "md5", false},
		{"off loopback native transport", "192.0.2.1", "trust", false},
		{"pipe skips both trust and CIDR", "", "scram-sha-256", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var addr netip.Addr
			if tc.address != "" {
				addr = netip.MustParseAddr(tc.address)
			}
			if got := hbaMethod(rules, tc.local, addr); got != tc.want {
				t.Fatalf("selected method %q, want %q", got, tc.want)
			}
		})
	}
	for _, input := range []struct {
		rules []HBARule
		want  string
	}{
		{nil, "scram-sha-256"}, {[]HBARule{}, ""},
	} {
		rules, err := parseHBA(input.rules)
		if err != nil {
			t.Fatal(err)
		}
		if got := hbaMethod(rules, false, netip.MustParseAddr("127.0.0.1")); got != input.want {
			t.Fatalf("nil versus empty HBA selected %q, want %q", got, input.want)
		}
	}
}
