package serverauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/sqlstate"
)

// AuthWire reads and writes bounded startup authentication messages.
type AuthWire interface {
	SendAuth(code uint32, body []byte) error // adapter emits R(code, body), flushes
	// ReadAuth must reject a non-'p' tag and lengths above maxLength before
	// reading the body. The body is borrowed until the next read.
	ReadAuth(kind string, maxLength uint32) (body []byte, err error)
}

// RoleAuth configures proof for the startup role selected by the caller.
type RoleAuth struct {
	Method, User, PasswordEncryption string
	SCRAMIterations                  int
	MockKey                          *[32]byte // random once for a cluster, immutable
	Lookup                           func() (authorization.RoleDescriptor, bool)
}

const (
	authCleartext    = 3
	authMD5          = 5
	authSASL         = 10
	authSASLContinue = 11
	authSASLFinal    = 12

	// PostgreSQL packet limits include the four-byte wire length, not the tag.
	maxPasswordLength = 65535
	maxSASLLength     = 1024
)

// AuthenticateRole proves a password for one captured principal. It does not
// admit a session or send AuthenticationOk. The caller sets wire deadlines.
func AuthenticateRole(ctx context.Context, w AuthWire, p RoleAuth) (authorization.PrincipalRef, error) {
	var zero authorization.PrincipalRef
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	a := roleAuthExchange{ctx: ctx, wire: w}
	var plaintext []byte
	if p.Method == "password" {
		var err error
		plaintext, err = a.password(authCleartext, nil)
		if err != nil {
			return zero, err
		}
	}

	// Cleartext looks up the current password after receipt; challenges use
	// the same snapshot both to choose and to finish the password exchange.
	var verifier authorization.RolePasswordVerifier
	descriptor, found := p.Lookup()
	if found {
		verifier = descriptor.PasswordVerifier()
	}

	var verified bool
	var err error
	switch p.Method {
	case "password":
		verified, err = verifier.VerifyPlaintext(ctx, p.User, string(plaintext))
	case "md5", "scram-sha-256":
		method := verifier.Method()
		if p.Method == "md5" && (method == "md5" || method == "" && p.PasswordEncryption == "md5") {
			verified, err = a.md5(verifier)
		} else {
			if method != "scram-sha-256" {
				verifier = authorization.MockRoleSCRAM(p.MockKey, p.User, p.SCRAMIterations)
			}
			verified, err = a.scram(verifier)
		}
	default:
		return zero, fmt.Errorf("stuntgres: unsupported role authentication method %q", p.Method)
	}
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if !verified {
		return zero, roleAuthError("28P01", fmt.Sprintf(`password authentication failed for user "%s"`, p.User))
	}
	return descriptor.Ref, nil
}

type roleAuthExchange struct {
	ctx  context.Context
	wire AuthWire
}

func (a roleAuthExchange) send(code uint32, body []byte) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	return a.wire.SendAuth(code, body)
}

func (a roleAuthExchange) read(kind string, maxLength uint32) ([]byte, error) {
	if err := a.ctx.Err(); err != nil {
		return nil, err
	}
	body, err := a.wire.ReadAuth(kind, maxLength)
	if err != nil {
		return nil, err
	}
	if err := a.ctx.Err(); err != nil {
		return nil, err
	}
	return body, nil
}

func (a roleAuthExchange) password(code uint32, challenge []byte) ([]byte, error) {
	if err := a.send(code, challenge); err != nil {
		return nil, err
	}
	body, err := a.read("password", maxPasswordLength)
	if err != nil {
		return nil, err
	}
	if nul := bytes.IndexByte(body, 0); nul < 0 || nul != len(body)-1 {
		return nil, roleAuthError("08P01", "invalid password packet size")
	}
	if len(body) == 1 {
		return nil, roleAuthError("28P01", "empty password returned by client")
	}
	return body[:len(body)-1], nil
}

func (a roleAuthExchange) md5(verifier authorization.RolePasswordVerifier) (bool, error) {
	var salt [4]byte
	if _, err := io.ReadFull(rand.Reader, salt[:]); err != nil {
		return false, fmt.Errorf("stuntgres: generating MD5 challenge: %w", err)
	}
	response, err := a.password(authMD5, salt[:])
	if err != nil {
		return false, err
	}
	return verifier.VerifyMD5Response(response, salt), nil
}

func roleAuthError(code, message string) *sqlstate.Error {
	return &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: message}
}
