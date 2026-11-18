package pgserver

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"stuntgres/internal/serverauth"
	"stuntgres/internal/serverref"
	"time"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

const (
	protocolVersion3      = 196608
	protocolVersionLatest = 196610
	cancelRequestCode     = 80877102
	sslRequestCode        = 80877103
	gssRequestCode        = 80877104
)

type parameterValue struct{ name, value string }

func startupError(code, message string) error {
	return &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: message}
}

// Startup errors are returned to the connection owner, which sends the fatal
// diagnostic and retires any session/registration created during admission.
func (c *client) startup() (bool, error) {
	if err := c.socket.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return false, err
	}
	var sslSeen, gssSeen bool
	var packet []byte
	for {
		var err error
		packet, err = c.wire.readStartup()
		if err != nil {
			if errors.Is(err, errInvalidFrame) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, nil
			}
			return false, err
		}
		if len(packet) < 4 {
			return false, startupError("08P01", "invalid startup packet")
		}
		code := binary.BigEndian.Uint32(packet)
		switch code {
		case sslRequestCode, gssRequestCode:
			if len(packet) != 4 || code == sslRequestCode && sslSeen || code == gssRequestCode && gssSeen {
				return false, startupError("08P01", "invalid encryption request")
			}
			if code == sslRequestCode {
				sslSeen = true
			} else {
				gssSeen = true
			}
			if err := c.wire.flush(); err != nil {
				return false, err
			}
			n, err := c.socket.Write([]byte{'N'})
			if err != nil {
				return false, err
			}
			if n != 1 {
				return false, io.ErrShortWrite
			}
			continue
		case cancelRequestCode:
			if len(packet) < 9 || len(packet) > 264 {
				return false, nil
			}
			c.server.cancelCommand(binary.BigEndian.Uint32(packet[4:8]), packet[8:])
			return false, nil
		}
		if code>>16 != 3 {
			return false, startupError("0A000", fmt.Sprintf("unsupported frontend protocol %d.%d: server supports 3.0 to 3.2", code>>16, code&65535))
		}
		break
	}

	version := binary.BigEndian.Uint32(packet)
	negotiated := min(version, uint32(protocolVersionLatest))
	if negotiated >= protocolVersionLatest {
		c.keyLength = 32
	}
	pairs, unsupported, err := parseStartupParameters(packet[4:])
	if err != nil {
		return false, err
	}
	c.user = pairs["user"]
	if c.user == "" {
		return false, startupError("28000", "no PostgreSQL user name specified in startup packet")
	}
	c.database = pairs["database"]
	if c.database == "" {
		c.database = c.user
	}
	if version > protocolVersionLatest || len(unsupported) != 0 {
		body := appendInt32(nil, negotiated)
		body = appendInt32(body, uint32(len(unsupported)))
		for _, name := range unsupported {
			body = appendString(body, name)
		}
		if err := c.wire.send('v', body); err != nil {
			return false, err
		}
	}
	if replication, ok := pairs["replication"]; ok && replication != "false" {
		return false, startupError("0A000", "replication connections are not supported")
	}
	if err := c.wire.send('R', appendInt32(nil, 3)); err != nil {
		return false, err
	}
	if err := c.wire.flush(); err != nil {
		return false, err
	}
	message, err := c.wire.readMessage(nil)
	if err != nil {
		return false, err
	}
	if message.tag != 'p' {
		return false, startupError("08P01", "expected password response")
	}
	password, err := pgsession.ConsumeString(&message.body)
	if err != nil {
		return false, err
	}
	if len(message.body) != 0 {
		return false, startupError("08P01", "trailing bytes in password response")
	}
	a, exists := c.server.users[c.user]
	verifier := a
	if !exists {
		verifier = c.server.dummy
	}
	verified := serverauth.VerifyPassword(verifier, password)
	if !exists || !verified {
		authErr := startupError("28P01", fmt.Sprintf("password authentication failed for user \"%s\"", c.user))
		if c.server.logs != nil {
			if err := c.server.logs.operational(c.ctx, slog.LevelError, "authentication failure", "connection_id", c.id, "user", c.user, "database", c.database); err != nil {
				return false, errors.Join(authErr, err)
			}
		}
		return false, authErr
	}
	db, exists := c.server.databases[c.database]
	if !exists {
		return false, startupError("3D000", fmt.Sprintf("database \"%s\" does not exist", c.database))
	}
	if !allowed(a, c.database) {
		return false, startupError("42501", fmt.Sprintf("permission denied for database %q", c.database))
	}
	defaults, err := startupOptions(pairs["options"])
	if err != nil {
		return false, err
	}
	for name, value := range pairs {
		switch name {
		case "user", "database", "options", "replication":
			continue
		}
		if strings.HasPrefix(name, "_pq_.") {
			continue
		}
		defaults[startupSettingName(name)] = value
	}
	c.db = db
	var applicationNotice *sqlstate.Error
	c.session, applicationNotice, err = pgsession.Start(c.ctx, pgsession.StartConfig{Engine: db.engine, ID: ids.SessionID(c.id), Role: c.user, Defaults: defaults, Known: db.settings})
	if applicationNotice != nil {
		if writeErr := c.wire.notice(*applicationNotice); writeErr != nil {
			return false, writeErr
		}
	}
	if err != nil {
		return false, err
	}
	c.ps = pgsession.New(pgsession.Config{Session: c.session, Context: c.ctx, Transport: c, Observer: c})
	c.wire.text = c.ps.Codec()
	if db.reference != nil {
		c.startReference(db.reference, pairs, negotiated)
	}
	if err := c.server.register(c); err != nil {
		return false, err
	}
	if err := c.wire.send('R', appendInt32(nil, 0)); err != nil {
		return false, err
	}
	values, err := c.settingsSnapshot()
	if err != nil {
		return false, err
	}
	if err := c.sendSettings(values); err != nil {
		return false, err
	}
	body := appendInt32(nil, c.id)
	body = append(body, c.key[:c.keyLength]...)
	if err := c.wire.send('K', body); err != nil {
		return false, err
	}
	if err := c.sendReady(); err != nil {
		return false, err
	}
	if err := c.wire.flush(); err != nil {
		return false, err
	}
	if err := c.socket.SetDeadline(time.Time{}); err != nil {
		return false, err
	}
	c.wire.authenticated = true
	return true, nil
}

// Every key/value is terminated, followed by exactly one empty key. Keep wire
// order for unsupported protocol options; never retain sensitive packet bodies.
func parseStartupParameters(body []byte) (map[string]string, []string, error) {
	pairs := make(map[string]string)
	latest := make(map[string]string)
	var unsupported []string
	for {
		name, err := pgsession.ConsumeString(&body)
		if err != nil {
			return nil, nil, startupError("08P01", "invalid startup packet layout: expected terminator as last byte")
		}
		if name == "" {
			if len(body) != 0 {
				return nil, nil, startupError("08P01", "invalid startup packet layout: expected terminator as last byte")
			}
			return pairs, unsupported, nil
		}
		value, err := pgsession.ConsumeString(&body)
		if err != nil {
			return nil, nil, startupError("08P01", "invalid startup packet layout: expected terminator as last byte")
		}
		if (name == "user" || name == "database") && len(value) > 63 {
			value = value[:63]
		}
		// PostgreSQL accepts repeated startup fields. Reserved fields are exact
		// names; ordinary GUC names are case-insensitive and the last wins.
		canonical := "setting:" + startupSettingName(name)
		switch name {
		case "user", "database", "options", "replication":
			canonical = name
		}
		if prior, ok := latest[canonical]; ok {
			delete(pairs, prior)
		}
		latest[canonical] = name
		pairs[name] = value
		if strings.HasPrefix(name, "_pq_.") {
			unsupported = append(unsupported, name)
		}
	}
}

func startupSettingName(name string) string {
	for i := range len(name) {
		if name[i] >= 'A' && name[i] <= 'Z' {
			folded := []byte(name)
			for j := i; j < len(folded); j++ {
				if folded[j] >= 'A' && folded[j] <= 'Z' {
					folded[j] += 'a' - 'A'
				}
			}
			return string(folded)
		}
	}
	return name
}

// PostgreSQL options use backslash escaping, not shell quoting. An escaped
// whitespace byte remains part of its token; a terminal backslash is malformed.
func startupOptionTokens(options string) ([]string, error) {
	var tokens []string
	var token []byte
	started := false
	for i := 0; i < len(options); i++ {
		b := options[i]
		if b == '\\' {
			i++
			if i == len(options) {
				return nil, startupError("08P01", "unterminated escape in startup options")
			}
			token = append(token, options[i])
			started = true
		} else if b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f' {
			if started {
				tokens = append(tokens, string(token))
				token = token[:0]
				started = false
			}
		} else {
			token = append(token, b)
			started = true
		}
	}
	if started {
		tokens = append(tokens, string(token))
	}
	return tokens, nil
}

func startupOptions(options string) (startupDefaults, error) {
	tokens, err := startupOptionTokens(options)
	if err != nil {
		return nil, err
	}
	defaults := make(startupDefaults)
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		var assignment string
		switch {
		case token == "-c":
			i++
			if i == len(tokens) {
				return nil, startupError("08P01", "missing setting in startup options")
			}
			assignment = tokens[i]
		case strings.HasPrefix(token, "-c"):
			assignment = token[2:]
		case strings.HasPrefix(token, "--"):
			assignment = token[2:]
		default:
			return nil, startupError("08P01", "unsupported startup option")
		}
		name, value, ok := strings.Cut(assignment, "=")
		if !ok || name == "" {
			return nil, startupError("08P01", "invalid setting in startup options")
		}
		defaults[startupSettingName(name)] = value
	}
	return defaults, nil
}

// startReference logs in to the database's reference with the client's
// startup settings. A failure is logged; the connection still serves.
func (c *client) startReference(config *serverref.Config, pairs map[string]string, version uint32) {
	settings := make(map[string]string, len(pairs))
	for name, value := range pairs {
		switch name {
		case "user", "database", "replication":
			continue
		}
		if !strings.HasPrefix(name, "_pq_.") {
			settings[name] = value
		}
	}
	warn := func(message string, args ...any) {
		c.server.log(slog.LevelWarn, message, append([]any{"connection_id", c.id, "database", c.database, "user", c.user}, args...)...)
	}
	// PostgreSQL implements 3.0 and 3.2 only; 3.1 shares 3.0's messages.
	protocol := uint32(protocolVersion3)
	if version >= protocolVersionLatest {
		protocol = protocolVersionLatest
	}
	var err error
	c.reference, err = startReference(c.ctx, config, c.server.referenceTimeout, referenceStartup{version: protocol, settings: settings}, warn)
	if err != nil {
		warn("reference connection failed", "reference", config.Display(), "error", err.Error())
	}
}

func (c *client) settingsSnapshot() ([]parameterValue, error) {
	var values []parameterValue
	for _, name := range []string{"server_version", "integer_datetimes", "application_name", "client_encoding", "server_encoding", "DateStyle", "IntervalStyle", "TimeZone", "standard_conforming_strings", "search_path"} {
		if value, ok := c.session.Setting(name); ok {
			values = append(values, parameterValue{name, value})
		}
	}
	name, superuser, retired, err := c.db.engine.ProtocolAuthorizationStatus(c.session)
	if err != nil {
		return nil, err
	}
	if !retired {
		privilege := "off"
		if superuser {
			privilege = "on"
		}
		values = append(values, parameterValue{"session_authorization", name}, parameterValue{"is_superuser", privilege})
	}
	return values, nil
}

// Startup and readyBoundary are the only report boundaries. Final current
// values coalesce intra-message changes and reflect rollback before reporting;
// Flush and individual extended commands must not publish transient settings.
func (c *client) sendSettings(values []parameterValue) error {
	if c.lastSettings == nil {
		c.lastSettings = make(map[string]string, len(values))
	}
	for _, value := range values {
		if previous, exists := c.lastSettings[value.name]; exists && previous == value.value {
			continue
		}
		body, err := c.wire.text.AppendText(c.ctx, nil, value.name)
		if err == nil {
			body, err = c.wire.text.AppendText(c.ctx, body, value.value)
		}
		if err != nil {
			return err
		}
		if err := c.wire.send('S', body); err != nil {
			return err
		}
		c.lastSettings[value.name] = value.value
	}
	return nil
}

func (c *client) sendReady() error {
	if err := c.session.Check(c.ctx); err != nil {
		fatal := *pgsession.Diagnostic(err)
		fatal.Severity, fatal.SeverityUnlocalized = "FATAL", "FATAL"
		return &fatal
	}
	var state byte
	switch c.session.TransactionState() {
	case session.TxIdle:
		state = 'I'
	case session.TxActive, session.TxImplicit:
		state = 'T'
	case session.TxAborted:
		state = 'E'
	default:
		return errors.New("stuntgres: unfinished implicit transaction at ReadyForQuery")
	}
	return c.wire.send('Z', []byte{state})
}
