package serverauth

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"io"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/sqlstate"
)

func TestRoleAuthPasswordFraming(t *testing.T) {
	domain := new(authorization.Domain)
	for _, tc := range []struct {
		name, body, code, message string
	}{
		{"unterminated", "secret", "08P01", "invalid password packet size"},
		{"trailing bytes", "secret\x00extra\x00", "08P01", "invalid password packet size"},
		{"empty", "\x00", "28P01", "empty password returned by client"},
		{"empty packet", "", "08P01", "invalid password packet size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &roleAuthTestWire{replies: []authReply{authResponse(tc.body)}}
			ref, err := AuthenticateRole(t.Context(), w, RoleAuth{Method: "password", User: "role", Lookup: func() (authorization.RoleDescriptor, bool) {
				return authorization.RoleDescriptor{Ref: domain.Principal(10), Password: independentMD5("secretrole")}, true
			}})
			assertRoleAuthError(t, ref, err, tc.code, tc.message)
		})
	}

	t.Run("clean EOF", func(t *testing.T) {
		w := &roleAuthTestWire{}
		ref, err := AuthenticateRole(t.Context(), w, RoleAuth{Method: "password", User: "role", Lookup: func() (authorization.RoleDescriptor, bool) {
			return authorization.RoleDescriptor{Ref: domain.Principal(10), Password: independentMD5("secretrole")}, true
		}})
		if ref != (authorization.PrincipalRef{}) || err != io.EOF {
			t.Fatalf("clean EOF became an authentication result: %v, %v", ref, err)
		}
	})
}

func TestRoleAuthPasswordSnapshot(t *testing.T) {
	domain := new(authorization.Domain)
	oldRole := authorization.RoleDescriptor{Ref: domain.Principal(20), Password: independentMD5("oldrole")}
	newRole := authorization.RoleDescriptor{Ref: domain.Principal(21), Password: independentMD5("newrole")}
	for _, method := range []string{"password", "md5"} {
		t.Run(method, func(t *testing.T) {
			current := oldRole
			w := &roleAuthTestWire{replies: []authReply{func(request authRequest) []byte {
				// Simulate a replacement committed while the client supplies proof.
				current = newRole
				if method == "password" {
					if request.code != 3 || len(request.body) != 0 {
						t.Fatal("expected cleartext challenge")
					}
					return []byte("new\x00")
				}
				if request.code != 5 || len(request.body) != 4 {
					t.Fatal("expected MD5 challenge with four raw salt bytes")
				}
				response := independentMD5(independentMD5("oldrole")[3:] + string(request.body))
				return []byte(response + "\x00")
			}}}
			ref, err := AuthenticateRole(t.Context(), w, RoleAuth{Method: method, User: "role", Lookup: func() (authorization.RoleDescriptor, bool) {
				return current, true
			}})
			want := newRole.Ref
			if method == "md5" {
				want = oldRole.Ref
			}
			// Proof is independent of LOGIN. Neither snapshot has that attribute.
			if ref != want || err != nil {
				t.Fatalf("proof bound to the wrong principal: %v, %v", ref, err)
			}
		})
	}
}

func TestRoleAuthPasswordCancellation(t *testing.T) {
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &roleAuthCancelContext{Context: base, cancel: cancel}
	secret := independentSCRAMSecret(t, "secret", []byte("0123456789abcdef"), 17)
	domain := new(authorization.Domain)
	w := &roleAuthTestWire{replies: []authReply{authResponse("secret\x00")}}
	ref, err := AuthenticateRole(ctx, w, RoleAuth{Method: "password", User: "role", Lookup: func() (authorization.RoleDescriptor, bool) {
		// The first two checks permit U1 and U2; cancel before U3.
		ctx.remaining = 3
		return authorization.RoleDescriptor{Ref: domain.Principal(20), Password: secret}, true
	}})
	if ref != (authorization.PrincipalRef{}) || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled derivation must not authenticate or emit a credential diagnostic: %v, %v", ref, err)
	}
}

func independentMD5(s string) string {
	digest := md5.Sum([]byte(s))
	return "md5" + hex.EncodeToString(digest[:])
}

type roleAuthCancelContext struct {
	context.Context
	remaining int
	cancel    context.CancelFunc
}

func (c *roleAuthCancelContext) Err() error {
	if c.remaining > 0 {
		c.remaining--
		if c.remaining == 0 {
			c.cancel()
		}
	}
	return c.Context.Err()
}

func assertRoleAuthError(t *testing.T, ref authorization.PrincipalRef, err error, code, message string) {
	t.Helper()
	var diagnostic *sqlstate.Error
	if ref != (authorization.PrincipalRef{}) || !errors.As(err, &diagnostic) ||
		diagnostic.Code != code || diagnostic.Message != message || diagnostic.Severity != "FATAL" || diagnostic.SeverityUnlocalized != "FATAL" {
		t.Fatalf("auth result = (%v, %v), want FATAL %s: %s", ref, err, code, message)
	}
	if code == "28P01" && diagnostic.Detail != "" {
		t.Fatal("credential failure exposed internal detail")
	}
}

type authRequest struct {
	code uint32
	body []byte
}

type authReply func(authRequest) []byte

type roleAuthTestWire struct {
	requests []authRequest
	replies  []authReply
	borrowed []byte
}

func (w *roleAuthTestWire) SendAuth(code uint32, body []byte) error {
	w.requests = append(w.requests, authRequest{code, append([]byte(nil), body...)})
	return nil
}

func (w *roleAuthTestWire) ReadAuth(string, uint32) ([]byte, error) {
	if len(w.replies) == 0 {
		return nil, io.EOF
	}
	body := w.replies[0](w.requests[len(w.requests)-1])
	w.replies = w.replies[1:]
	clear(w.borrowed)
	w.borrowed = append(w.borrowed[:0], body...)
	return w.borrowed, nil
}

func authResponse(data string) authReply {
	return func(authRequest) []byte { return []byte(data) }
}
