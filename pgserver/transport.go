package pgserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"unicode"
)

func (s *Server) bindTransports() ([]net.Addr, []string, error) {
	core := s.core
	var warnings []string
	if s.cfg.Postgres {
		var err error
		warnings, err = core.bindPostgresTCP(s.parent, s.cluster.listenAddresses, s.cluster.port)
		if err != nil {
			return nil, nil, err
		}
	}
	if s.cluster != nil && s.cluster.socketDir != "" {
		unix, err := listenUnix(s.cluster.socketDir, s.cluster.port, s.cluster.socketMode)
		if err != nil {
			return nil, nil, err
		}
		core.unix = unix
	}
	if !s.cfg.Postgres && s.cfg.Listen != "" {
		listener, err := new(net.ListenConfig).Listen(s.parent, "tcp", s.cfg.Listen)
		if err != nil {
			return nil, nil, err
		}
		core.listener = listener
	}
	if core.listener == nil && core.unix == nil {
		if s.cfg.Postgres {
			return nil, nil, errors.New("no TCP or Unix socket configured")
		}
		return nil, nil, nil
	}
	addrs := make([]net.Addr, 0, len(core.extraTCP)+2)
	// Listener addresses are immutable and the listeners never escape the server.
	core.eachListener(func(listener net.Listener) { addrs = append(addrs, listener.Addr()) })
	return addrs, warnings, nil
}

func (s *server) bindPostgresTCP(ctx context.Context, value string, port int) ([]string, error) {
	hosts, err := listenHosts(value)
	if err != nil || len(hosts) == 0 {
		return nil, err
	}
	seen := make(map[netip.Addr]struct{})
	var failures []error
	var config net.ListenConfig
	for _, host := range hosts {
		var candidates []netip.Addr
		var literal [2]netip.Addr
		switch ip, err := netip.ParseAddr(host); {
		case host == "*":
			literal = [2]netip.Addr{netip.IPv4Unspecified(), netip.IPv6Unspecified()}
			candidates = literal[:]
		case err == nil:
			literal[0] = ip
			candidates = literal[:1]
		default:
			candidates, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				failures = append(failures, fmt.Errorf("could not resolve listen address %q: %w", host, err))
				continue
			}
		}
		for _, ip := range candidates {
			ip = ip.Unmap()
			if _, ok := seen[ip]; ok {
				continue
			}
			seen[ip] = struct{}{}
			network := "tcp4"
			if ip.Is6() {
				network = "tcp6"
			}
			address := netip.AddrPortFrom(ip, uint16(port)).String()
			listener, err := config.Listen(ctx, network, address)
			if err != nil {
				failures = append(failures, fmt.Errorf("could not bind TCP/IP address %q: %w", address, err))
				continue
			}
			if s.listener == nil {
				s.listener = listener
			} else {
				s.extraTCP = append(s.extraTCP, listener)
			}
		}
	}
	if s.listener == nil {
		return nil, fmt.Errorf("could not create any TCP/IP sockets for listen_addresses %q: %w", value, errors.Join(failures...))
	}
	if len(failures) == 0 {
		return nil, nil
	}
	warnings := make([]string, len(failures))
	for i, failure := range failures {
		warnings[i] = failure.Error()
	}
	return warnings, nil
}

// The GUC is a comma-separated identifier list, with optional whitespace and
// double quotes (including doubled quote escapes).
func listenHosts(value string) ([]string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	var hosts []string
	for {
		var host string
		if strings.HasPrefix(value, `"`) {
			var quoted strings.Builder
			value = value[1:]
			for {
				part, rest, closed := strings.Cut(value, `"`)
				if !closed {
					return nil, errors.New("invalid list syntax for listen_addresses")
				}
				quoted.WriteString(part)
				if !strings.HasPrefix(rest, `"`) {
					value = strings.TrimLeftFunc(rest, unicode.IsSpace)
					break
				}
				quoted.WriteByte('"')
				value = rest[1:]
			}
			host = quoted.String()
		} else {
			end := strings.IndexFunc(value, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
			if end < 0 {
				host, value = value, ""
			} else {
				host, value = value[:end], strings.TrimLeftFunc(value[end:], unicode.IsSpace)
			}
		}
		if host == "" || value != "" && value[0] != ',' {
			return nil, errors.New("invalid list syntax for listen_addresses")
		}
		hosts = append(hosts, host)
		if value == "" {
			return hosts, nil
		}
		value = strings.TrimLeftFunc(value[1:], unicode.IsSpace)
	}
}

func cloneAddr(addr net.Addr) net.Addr {
	switch addr := addr.(type) {
	case *net.TCPAddr:
		copy := *addr
		copy.IP = slices.Clone(copy.IP)
		return &copy
	case *net.UnixAddr:
		copy := *addr
		return &copy
	default:
		return addr
	}
}

func (s *server) eachListener(visit func(net.Listener)) {
	if s.listener != nil {
		visit(s.listener)
	}
	for _, listener := range s.extraTCP {
		visit(listener)
	}
	if s.unix != nil {
		visit(s.unix)
	}
}

func (s *server) acceptAll() {
	var accepts sync.WaitGroup
	s.eachListener(func(listener net.Listener) { accepts.Go(func() { s.serve(listener) }) })
	accepts.Wait()
}

func (s *server) closeListeners() {
	s.listenersOnce.Do(func() {
		s.eachListener(func(listener net.Listener) {
			if unix, ok := listener.(*unixSocketListener); ok {
				unix.stop()
			} else {
				_ = listener.Close()
			}
		})
	})
}
