package spq

import (
	"errors"
	"strings"
)

// Option describes a connection option. Nil pointers represent absent values.
// EnvVar reports compatibility metadata only; the environment is never read.
type Option struct {
	Keyword  string
	EnvVar   *string
	Compiled *string
	Val      *string
	Label    string
	DispChar string
	DispSize int
}

var optionTable = []Option{
	{Keyword: "service", EnvVar: new("PGSERVICE"), Label: "Database-Service", DispSize: 20},
	{Keyword: "user", EnvVar: new("PGUSER"), Label: "Database-User", DispSize: 20},
	{Keyword: "password", EnvVar: new("PGPASSWORD"), Label: "Database-Password", DispChar: "*", DispSize: 20},
	{Keyword: "passfile", EnvVar: new("PGPASSFILE"), Label: "Database-Password-File", DispSize: 64},
	{Keyword: "channel_binding", EnvVar: new("PGCHANNELBINDING"), Compiled: new("disable"), Label: "Channel-Binding", DispSize: 8},
	{Keyword: "connect_timeout", EnvVar: new("PGCONNECT_TIMEOUT"), Label: "Connect-timeout", DispSize: 10},
	{Keyword: "dbname", EnvVar: new("PGDATABASE"), Label: "Database-Name", DispSize: 20},
	{Keyword: "host", EnvVar: new("PGHOST"), Label: "Database-Host", DispSize: 40},
	{Keyword: "hostaddr", EnvVar: new("PGHOSTADDR"), Label: "Database-Host-IP-Address", DispSize: 45},
	{Keyword: "port", EnvVar: new("PGPORT"), Compiled: new("5432"), Label: "Database-Port", DispSize: 6},
	{Keyword: "client_encoding", EnvVar: new("PGCLIENTENCODING"), Label: "Client-Encoding", DispSize: 10},
	{Keyword: "options", EnvVar: new("PGOPTIONS"), Compiled: new(""), Label: "Backend-Options", DispSize: 40},
	{Keyword: "application_name", EnvVar: new("PGAPPNAME"), Label: "Application-Name", DispSize: 64},
	{Keyword: "fallback_application_name", Label: "Fallback-Application-Name", DispSize: 64},
	{Keyword: "keepalives", Label: "TCP-Keepalives", DispSize: 1},
	{Keyword: "keepalives_idle", Label: "TCP-Keepalives-Idle", DispSize: 10},
	{Keyword: "keepalives_interval", Label: "TCP-Keepalives-Interval", DispSize: 10},
	{Keyword: "keepalives_count", Label: "TCP-Keepalives-Count", DispSize: 10},
	{Keyword: "tcp_user_timeout", Label: "TCP-User-Timeout", DispSize: 10},
	{Keyword: "sslmode", EnvVar: new("PGSSLMODE"), Compiled: new("disable"), Label: "SSL-Mode", DispSize: 12},
	{Keyword: "sslnegotiation", EnvVar: new("PGSSLNEGOTIATION"), Compiled: new("postgres"), Label: "SSL-Negotiation", DispSize: 9},
	{Keyword: "sslcompression", EnvVar: new("PGSSLCOMPRESSION"), Compiled: new("0"), Label: "SSL-Compression", DispSize: 1},
	{Keyword: "sslcert", EnvVar: new("PGSSLCERT"), Label: "SSL-Client-Cert", DispSize: 64},
	{Keyword: "sslkey", EnvVar: new("PGSSLKEY"), Label: "SSL-Client-Key", DispSize: 64},
	{Keyword: "sslcertmode", EnvVar: new("PGSSLCERTMODE"), Label: "SSL-Client-Cert-Mode", DispSize: 8},
	{Keyword: "sslpassword", Label: "SSL-Client-Key-Password", DispChar: "*", DispSize: 20},
	{Keyword: "sslrootcert", EnvVar: new("PGSSLROOTCERT"), Label: "SSL-Root-Certificate", DispSize: 64},
	{Keyword: "sslcrl", EnvVar: new("PGSSLCRL"), Label: "SSL-Revocation-List", DispSize: 64},
	{Keyword: "sslcrldir", EnvVar: new("PGSSLCRLDIR"), Label: "SSL-Revocation-List-Dir", DispSize: 64},
	{Keyword: "sslsni", EnvVar: new("PGSSLSNI"), Compiled: new("1"), Label: "SSL-SNI", DispSize: 1},
	{Keyword: "requirepeer", EnvVar: new("PGREQUIREPEER"), Label: "Require-Peer", DispSize: 10},
	{Keyword: "require_auth", EnvVar: new("PGREQUIREAUTH"), Label: "Require-Auth", DispSize: 14},
	{Keyword: "min_protocol_version", EnvVar: new("PGMINPROTOCOLVERSION"), Label: "Min-Protocol-Version", DispSize: 6},
	{Keyword: "max_protocol_version", EnvVar: new("PGMAXPROTOCOLVERSION"), Label: "Max-Protocol-Version", DispSize: 6},
	{Keyword: "ssl_min_protocol_version", EnvVar: new("PGSSLMINPROTOCOLVERSION"), Compiled: new("TLSv1.2"), Label: "SSL-Minimum-Protocol-Version", DispSize: 8},
	{Keyword: "ssl_max_protocol_version", EnvVar: new("PGSSLMAXPROTOCOLVERSION"), Label: "SSL-Maximum-Protocol-Version", DispSize: 8},
	{Keyword: "gssencmode", EnvVar: new("PGGSSENCMODE"), Compiled: new("disable"), Label: "GSSENC-Mode", DispSize: 8},
	{Keyword: "krbsrvname", EnvVar: new("PGKRBSRVNAME"), Compiled: new("postgres"), Label: "Kerberos-service-name", DispSize: 20},
	{Keyword: "gsslib", EnvVar: new("PGGSSLIB"), Label: "GSS-library", DispSize: 7},
	{Keyword: "gssdelegation", EnvVar: new("PGGSSDELEGATION"), Compiled: new("0"), Label: "GSS-delegation", DispSize: 1},
	{Keyword: "replication", Label: "Replication", DispChar: "D", DispSize: 5},
	{Keyword: "target_session_attrs", EnvVar: new("PGTARGETSESSIONATTRS"), Compiled: new("any"), Label: "Target-Session-Attrs", DispSize: 15},
	{Keyword: "load_balance_hosts", EnvVar: new("PGLOADBALANCEHOSTS"), Compiled: new("disable"), Label: "Load-Balance-Hosts", DispSize: 8},
	{Keyword: "scram_client_key", Label: "SCRAM-Client-Key", DispChar: "D", DispSize: 64},
	{Keyword: "scram_server_key", Label: "SCRAM-Server-Key", DispChar: "D", DispSize: 64},
	{Keyword: "oauth_issuer", Label: "OAuth-Issuer", DispSize: 40},
	{Keyword: "oauth_client_id", Label: "OAuth-Client-ID", DispSize: 40},
	{Keyword: "oauth_client_secret", Label: "OAuth-Client-Secret", DispChar: "*", DispSize: 40},
	{Keyword: "oauth_scope", Label: "OAuth-Scope", DispSize: 15},
	{Keyword: "sslkeylogfile", Label: "SSL-Key-Log-File", DispChar: "D", DispSize: 64},
}

func newOptions() []Option {
	options := make([]Option, len(optionTable))
	for i, option := range optionTable {
		options[i] = option
		if option.EnvVar != nil {
			options[i].EnvVar = new(*option.EnvVar)
		}
		if option.Compiled != nil {
			options[i].Compiled = new(*option.Compiled)
		}
	}
	return options
}

// DefaultOptions returns every option with its built-in default, without reading
// environment variables or files. The default user and database are postgres.
func DefaultOptions() []Option {
	options := newOptions()
	for i := range options {
		option := &options[i]
		if option.Compiled != nil {
			option.Val = new(*option.Compiled)
		}
		if option.Keyword == "user" || option.Keyword == "dbname" {
			option.Val = new("postgres")
		}
	}
	return options
}

func invalidOption(keyword string) error {
	return errors.New("invalid connection option \"" + keyword + "\"")
}

func setOption(options []Option, keyword, value string) error {
	if keyword == "requiressl" {
		keyword = "sslmode"
		if len(value) > 0 && value[0] == '1' {
			value = "require"
		} else {
			value = "prefer"
		}
	}
	for i := range options {
		if options[i].Keyword == keyword {
			options[i].Val = new(value)
			return nil
		}
	}
	return invalidOption(keyword)
}

func isSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

// ParseConninfo parses connection options without adding defaults. Errors have
// libpq's bare message text, without a trailing newline.
func ParseConninfo(conninfo string) ([]Option, error) {
	if strings.HasPrefix(conninfo, "postgresql://") || strings.HasPrefix(conninfo, "postgres://") {
		return parseURI(conninfo)
	}
	return parseKeywordValue(conninfo)
}

func isConnectionString(value string) bool {
	return strings.HasPrefix(value, "postgresql://") || strings.HasPrefix(value, "postgres://") || strings.Contains(value, "=")
}

func parseKeywordValue(input string) ([]Option, error) {
	options := newOptions()
	for pos := 0; pos < len(input); {
		for pos < len(input) && isSpace(input[pos]) {
			pos++
		}
		if pos == len(input) {
			break
		}
		start := pos
		for pos < len(input) && input[pos] != '=' && !isSpace(input[pos]) {
			pos++
		}
		keyword := input[start:pos]
		for pos < len(input) && isSpace(input[pos]) {
			pos++
		}
		if pos == len(input) || input[pos] != '=' {
			return nil, errors.New("missing \"=\" after \"" + keyword + "\" in connection info string")
		}
		pos++
		for pos < len(input) && isSpace(input[pos]) {
			pos++
		}
		quoted := pos < len(input) && input[pos] == '\''
		if quoted {
			pos++
		}
		start = pos
		segment := pos
		var decoded strings.Builder
		escaped := false
		for pos < len(input) {
			c := input[pos]
			if (quoted && c == '\'') || (!quoted && isSpace(c)) {
				break
			}
			if c == '\\' {
				escaped = true
				decoded.WriteString(input[segment:pos])
				pos++
				if pos < len(input) {
					decoded.WriteByte(input[pos])
					pos++
				}
				segment = pos
			} else {
				pos++
			}
		}
		value := input[start:pos]
		if escaped {
			decoded.WriteString(input[segment:pos])
			value = decoded.String()
		}
		if quoted {
			if pos == len(input) {
				return nil, errors.New("unterminated quoted string in connection info string")
			}
			pos++
		}
		if err := setOption(options, keyword, value); err != nil {
			return nil, err
		}
	}
	return options, nil
}

// ParseParams merges equally sized keyword and value arrays, ignoring empty
// values. With expandDbname, only the first dbname entry can be expanded.
func ParseParams(keywords, values []string, expandDbname bool) ([]Option, error) {
	expandedIndex := -1
	var expanded []Option
	if expandDbname {
		for i, keyword := range keywords {
			if keyword != "dbname" {
				continue
			}
			if isConnectionString(values[i]) {
				var err error
				expanded, err = ParseConninfo(values[i])
				if err != nil {
					return nil, err
				}
				expandedIndex = i
			}
			break
		}
	}
	options := newOptions()
	for i, keyword := range keywords {
		if values[i] == "" {
			continue
		}
		if i == expandedIndex {
			for j := range options {
				if expanded[j].Val != nil {
					options[j].Val = expanded[j].Val
				}
			}
			continue
		}
		found := false
		for j := range options {
			if options[j].Keyword == keyword {
				options[j].Val = new(values[i])
				found = true
				break
			}
		}
		if !found {
			return nil, invalidOption(keyword)
		}
	}
	return options, nil
}
