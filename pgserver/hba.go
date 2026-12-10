package pgserver

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"runtime"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/serverauth"
)

// HBARule applies to all users and databases. Local rules use an empty Address;
// host rules use all or a CIDR prefix. The first matching rule is authoritative.
type HBARule struct{ Type, Address, Method string }

type hbaRule struct {
	local  bool
	prefix netip.Prefix // invalid means all host addresses (or a local rule)
	method string
}

func parseHBA(input []HBARule) ([]hbaRule, error) {
	if input == nil {
		return []hbaRule{{local: true, method: "scram-sha-256"}, {method: "scram-sha-256"}}, nil
	}
	rules := make([]hbaRule, len(input))
	for i, spec := range input {
		bad := func(reason string) ([]hbaRule, error) {
			return nil, fmt.Errorf("invalid HBA rule %d: %s", i+1, reason)
		}
		rule := &rules[i]
		switch spec.Type {
		case "local":
			if spec.Address != "" {
				return bad("local rules cannot have an address")
			}
			rule.local = true
		case "host":
			if spec.Address != "all" {
				prefix, err := netip.ParsePrefix(spec.Address)
				if err != nil {
					return bad("host address must be all or an IPv4/IPv6 CIDR")
				}
				rule.prefix = prefix.Masked()
			}
		default:
			return bad("type must be local or host")
		}
		switch spec.Method {
		case "trust", "password", "md5", "scram-sha-256":
		case "peer":
			if !rule.local || runtime.GOOS != "linux" {
				return bad("peer authentication requires a local rule on Linux")
			}
		default:
			return bad("method must be trust, password, md5, scram-sha-256 or peer")
		}
		rule.method = spec.Method
	}
	return rules, nil
}

func hbaMethod(rules []hbaRule, local bool, peer netip.Addr) string {
	for _, rule := range rules {
		if rule.local != local {
			continue
		}
		switch {
		case local:
			return rule.method
		case rule.prefix.IsValid():
			if rule.prefix.Contains(peer) {
				return rule.method
			}
		case peer.IsValid() || rule.method != "trust":
			// With neither an IP nor a Unix socket this is an in-memory pipe.
			// Only host all password methods are eligible for that transport.
			return rule.method
		}
	}
	return ""
}

func (c *client) authenticateCluster(ctx context.Context) (authorization.PrincipalRef, error) {
	cluster := c.server.cluster
	conn, local := c.socket.(*net.UnixConn)
	ip := acceptedTCPEndpoint(c.socket.RemoteAddr()).Addr()
	lookup := func() (authorization.RoleDescriptor, bool) { return cluster.engine.LookupClusterRole(c.user) }
	switch method := hbaMethod(cluster.hba, local, ip); method {
	case "":
		host := "[in-memory]"
		if local {
			host = "[local]"
		} else if ip.IsValid() {
			host = ip.String()
		}
		return authorization.PrincipalRef{}, startupError("28000", fmt.Sprintf(`no pg_hba.conf entry for host "%s", user "%s", database "%s", no encryption`, host, c.user, c.database))
	case "trust", "peer":
		if method == "peer" {
			peer, err := serverauth.UnixPeerUser(conn)
			if err != nil || peer != c.user {
				return authorization.PrincipalRef{}, startupError("28000", fmt.Sprintf(`Peer authentication failed for user "%s"`, c.user))
			}
		}
		// Trust/peer succeeds even for a missing role; exact admission diagnoses
		// that only after the client observes AuthenticationOk.
		role, _ := lookup()
		return role.Ref, nil
	default:
		wire := startupAuthWire{wire: c.wire}
		defer func() {
			clear(wire.body[:cap(wire.body)])
			clear(c.wire.readScratch[:])
		}()
		defs := cluster.engine.Settings.Current().Definitions()
		return serverauth.AuthenticateRole(ctx, &wire, serverauth.RoleAuth{
			Method: method, User: c.user, PasswordEncryption: defs["password_encryption"].DefaultValue().Text,
			SCRAMIterations: int(defs["scram_iterations"].DefaultValue().Number), MockKey: &cluster.mockKey, Lookup: lookup,
		})
	}
}
