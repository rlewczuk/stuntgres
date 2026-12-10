package serverauth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"strconv"
	"strings"
	"testing"

	"stuntgres/internal/engine/authorization"
)

func TestRoleAuthSCRAMVector(t *testing.T) {
	// RFC 7677 §3 fixes both the client proof and the server signature.
	const (
		nonce       = "rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0"
		salt        = "W22ZaJ0SNY7soEsUEjb6gQ=="
		serverFirst = "r=" + nonce + ",s=" + salt + ",i=4096"
		clientFinal = "c=biws,r=" + nonce + ",p=dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ="
	)
	first, err := parseSCRAMFirst("n,,n=user,r=rOprNGfwEbeRWgbNEkqO")
	if err != nil {
		t.Fatal(err)
	}
	bareFinal, proof, err := parseSCRAMFinal(clientFinal, first.binding, nonce)
	if err != nil {
		t.Fatal(err)
	}
	rawSalt, err := base64.StdEncoding.DecodeString(salt)
	if err != nil {
		t.Fatal(err)
	}
	descriptor := authorization.RoleDescriptor{Password: independentSCRAMSecret(t, "pencil", rawSalt, 4096)}
	verifier := descriptor.PasswordVerifier()
	signature, verified := verifier.VerifySCRAMProof(first.bare+","+serverFirst+","+bareFinal, proof)
	if !verified || base64.StdEncoding.EncodeToString(signature) != "6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=" {
		t.Fatal("did not verify and sign the RFC transcript")
	}
}

func TestRoleAuthSCRAMTranscript(t *testing.T) {
	const (
		firstBare = "n=ignored,r=clientNonce,x=client extension"
		password  = "pencil"
	)
	domain := new(authorization.Domain)
	ref := domain.Principal(42)
	salt := []byte("0123456789abcdef")
	secret := independentSCRAMSecret(t, password, salt, 17)
	var wantSignature string
	w := &roleAuthTestWire{replies: []authReply{
		func(request authRequest) []byte {
			if request.code != 10 || string(request.body) != "SCRAM-SHA-256\x00\x00" {
				t.Fatal("expected only the unbound SCRAM mechanism")
			}
			return testSASLInitial("SCRAM-SHA-256", -1, "")
		},
		func(request authRequest) []byte {
			if request.code != 11 || len(request.body) != 0 {
				t.Fatal("expected an empty continuation for absent client-first")
			}
			return []byte("y,," + firstBare)
		},
		func(request authRequest) []byte {
			nonce, suffix := testSCRAMChallenge(t, request)
			if !strings.HasPrefix(nonce, "clientNonce") || nonce == "clientNonce" || suffix != base64.StdEncoding.EncodeToString(salt)+",i=17" {
				t.Fatal("server-first did not combine the client nonce with stored challenge parameters")
			}
			bareFinal := "c=eSws,r=" + nonce + ",z=final extension"
			transcript := firstBare + "," + string(request.body) + "," + bareFinal
			clientKey, serverKey := independentSCRAMKeys(t, password, salt, 17)
			stored := sha256.Sum256(clientKey)
			clientSignature := independentSCRAMMAC(stored[:], transcript)
			for i := range clientKey {
				clientKey[i] ^= clientSignature[i]
			}
			wantSignature = "v=" + base64.StdEncoding.EncodeToString(independentSCRAMMAC(serverKey, transcript))
			return []byte(bareFinal + ",p=" + base64.StdEncoding.EncodeToString(clientKey))
		},
	}}
	got, err := AuthenticateRole(t.Context(), w, RoleAuth{Method: "md5", User: "role", Lookup: func() (authorization.RoleDescriptor, bool) {
		return authorization.RoleDescriptor{Ref: ref, Password: secret}, true
	}})
	if got != ref || err != nil {
		t.Fatalf("valid proof for the startup role did not authenticate: %v, %v", got, err)
	}
	if len(w.requests) != 4 || w.requests[3].code != 12 || string(w.requests[3].body) != wantSignature {
		t.Fatal("expected only the transcript's server signature after proof")
	}
}

func TestRoleAuthSCRAMMalformed(t *testing.T) {
	validFirst := string(testSASLInitial("SCRAM-SHA-256", int32(len("n,,n=,r=client")), "n,,n=,r=client"))
	domain := new(authorization.Domain)
	role := authorization.RoleDescriptor{Ref: domain.Principal(42), Password: independentSCRAMSecret(t, "pencil", []byte("0123456789abcdef"), 17)}
	params := RoleAuth{Method: "scram-sha-256", User: "role", Lookup: func() (authorization.RoleDescriptor, bool) {
		return role, true
	}}
	for _, tc := range []struct {
		name, body, code, message string
	}{
		{"missing mechanism terminator", "SCRAM-SHA-256", "08P01", "invalid string in message"},
		{"wrong mechanism", string(testSASLInitial("SCRAM-SHA-256-PLUS", -1, "")), "08P01", "client selected an invalid SASL authentication mechanism"},
		{"negative size", string(testSASLInitial("SCRAM-SHA-256", -2, "")), "08P01", "invalid SASL initial response length"},
		{"short size", string(testSASLInitial("SCRAM-SHA-256", 2, "x")), "08P01", "invalid SASL initial response length"},
		{"absent with trailing bytes", string(testSASLInitial("SCRAM-SHA-256", -1, "x")), "08P01", "invalid SASL initial response length"},
		{"empty is not absent", string(testSASLInitial("SCRAM-SHA-256", 0, "")), "08P01", "malformed SCRAM message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &roleAuthTestWire{replies: []authReply{authResponse(tc.body)}}
			ref, err := AuthenticateRole(t.Context(), w, params)
			assertRoleAuthError(t, ref, err, tc.code, tc.message)
		})
	}
	for _, tc := range []struct{ name, first string }{
		{"embedded NUL", "n,,n=,r=client\x00x=trailing"},
		{"required binding", "p=tls-server-end-point,,n=,r=client"},
		{"misordered attributes", "n,,r=client,n="},
		{"duplicate nonce", "n,,n=,r=client,r=other"},
		{"duplicate extension", "n,,n=,r=client,x=1,x=2"},
		{"trailing comma", "n,,n=,r=client,"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initial := testSASLInitial("SCRAM-SHA-256", int32(len(tc.first)), tc.first)
			w := &roleAuthTestWire{replies: []authReply{authResponse(string(initial))}}
			ref, err := AuthenticateRole(t.Context(), w, params)
			assertRoleAuthError(t, ref, err, "08P01", "malformed SCRAM message")
		})
	}

	const wrongProof = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" // 32 zero bytes
	for _, tc := range []struct{ name, final, code, message string }{
		{"wrong binding", "c=eSws,r={},p=" + wrongProof, "08P01", "unexpected SCRAM channel-binding attribute in client-final-message"},
		{"wrong nonce", "c=biws,r={}extra,p=" + wrongProof, "08P01", "invalid SCRAM response"},
		{"duplicate nonce", "c=biws,r={},r={},p=" + wrongProof, "08P01", "malformed SCRAM message"},
		{"duplicate proof", "c=biws,r={},p=" + wrongProof + ",p=" + wrongProof, "08P01", "malformed SCRAM message"},
		{"short proof", "c=biws,r={},p=YQ==", "08P01", "malformed SCRAM message"},
		{"long proof", "c=biws,r={},p=" + strings.Repeat("A", 44), "08P01", "malformed SCRAM message"},
		{"trailing attribute", "c=biws,r={},p=" + wrongProof + ",x=1", "08P01", "malformed SCRAM message"},
		{"well-formed wrong proof", "c=biws,r={},p=" + wrongProof, "28P01", `password authentication failed for user "role"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &roleAuthTestWire{replies: []authReply{authResponse(validFirst), func(request authRequest) []byte {
				nonce, _ := testSCRAMChallenge(t, request)
				return []byte(strings.ReplaceAll(tc.final, "{}", nonce))
			}}}
			ref, err := AuthenticateRole(t.Context(), w, params)
			assertRoleAuthError(t, ref, err, tc.code, tc.message)
			if len(w.requests) != 2 {
				t.Fatal("failed proof sent another authentication frame")
			}
		})
	}
}

func TestRoleAuthSCRAMMockChallenge(t *testing.T) {
	mockKey := &[32]byte{1, 2, 3}
	const first = "n,,n=ignored,r=client"
	initial := testSASLInitial("SCRAM-SHA-256", int32(len(first)), first)
	challenge := func(name, method string, role authorization.RoleDescriptor, found bool) string {
		w := &roleAuthTestWire{replies: []authReply{authResponse(string(initial)), func(request authRequest) []byte {
			nonce, _ := testSCRAMChallenge(t, request)
			return []byte("c=biws,r=" + nonce + ",p=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
		}}}
		params := RoleAuth{Method: method, User: name, MockKey: mockKey, SCRAMIterations: 19, Lookup: func() (authorization.RoleDescriptor, bool) {
			return role, found
		}}
		ref, err := AuthenticateRole(t.Context(), w, params)
		assertRoleAuthError(t, ref, err, "28P01", `password authentication failed for user "`+name+`"`)
		if len(w.requests) != 2 || w.requests[0].code != 10 || string(w.requests[0].body) != "SCRAM-SHA-256\x00\x00" {
			t.Fatal("unusable verifier did not complete the mock SCRAM challenge")
		}
		_, suffix := testSCRAMChallenge(t, w.requests[1])
		return suffix
	}
	missing := authorization.RoleDescriptor{}
	md5 := authorization.RoleDescriptor{Password: independentMD5("secretrole")}
	expired := md5
	expired.HasValidUntil = true
	expired.ValidUntil = -1
	a := challenge("role", "scram-sha-256", missing, false)
	salt, count, _ := strings.Cut(a, ",i=")
	raw, err := base64.StdEncoding.DecodeString(salt)
	if err != nil || len(raw) != 16 || count != "19" ||
		a != challenge("role", "scram-sha-256", md5, true) || a != challenge("role", "md5", expired, true) ||
		a == challenge("another", "scram-sha-256", missing, false) {
		t.Fatal("mock challenges must match the configured cost and use a stable, per-role salt")
	}
}

func testSASLInitial(mechanism string, n int32, body string) []byte {
	packet := append([]byte(mechanism), 0)
	packet = binary.BigEndian.AppendUint32(packet, uint32(n))
	return append(packet, body...)
}

func testSCRAMChallenge(t *testing.T, request authRequest) (nonce, suffix string) {
	t.Helper()
	attributes, prefix := strings.CutPrefix(string(request.body), "r=")
	nonce, suffix, salt := strings.Cut(attributes, ",s=")
	if request.code != 11 || !prefix || !salt || nonce == "" {
		t.Fatal("expected SCRAM continuation with nonce and salt")
	}
	return nonce, suffix
}

func independentSCRAMSecret(t *testing.T, password string, salt []byte, iterations int) string {
	t.Helper()
	client, server := independentSCRAMKeys(t, password, salt, iterations)
	stored := sha256.Sum256(client)
	b64 := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$" + strconv.Itoa(iterations) + ":" + b64(salt) + "$" + b64(stored[:]) + ":" + b64(server)
}

func independentSCRAMKeys(t *testing.T, password string, salt []byte, iterations int) ([]byte, []byte) {
	t.Helper()
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		t.Fatal(err)
	}
	return independentSCRAMMAC(salted, "Client Key"), independentSCRAMMAC(salted, "Server Key")
}

func independentSCRAMMAC(key []byte, message string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(message))
	return h.Sum(nil)
}
