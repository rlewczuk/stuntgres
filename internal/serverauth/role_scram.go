package serverauth

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/sqlstate"
)

const scramMechanism = "SCRAM-SHA-256"

func (a roleAuthExchange) scram(verifier authorization.RolePasswordVerifier) (bool, error) {
	if err := a.send(authSASL, []byte(scramMechanism+"\x00\x00")); err != nil {
		return false, err
	}
	body, err := a.read("SASL", maxSASLLength)
	if err != nil {
		return false, err
	}
	body, err = parseSASLInitial(body)
	if err != nil {
		return false, err
	}
	if body == nil {
		if err := a.send(authSASLContinue, nil); err != nil {
			return false, err
		}
		body, err = a.read("SASL", maxSASLLength)
		if err != nil {
			return false, err
		}
	}
	// Own the exact client-first bytes before the next read reuses body.
	first, err := parseSCRAMFirst(string(body))
	if err != nil {
		return false, err
	}
	var randomNonce [18]byte
	if _, err := io.ReadFull(rand.Reader, randomNonce[:]); err != nil {
		return false, fmt.Errorf("stuntgres: generating SCRAM nonce: %w", err)
	}
	nonce := first.nonce + base64.StdEncoding.EncodeToString(randomNonce[:])
	salt, iterations := verifier.SCRAMChallenge()
	serverFirst := "r=" + nonce + ",s=" + salt + ",i=" + strconv.Itoa(iterations)
	if err := a.send(authSASLContinue, []byte(serverFirst)); err != nil {
		return false, err
	}
	body, err = a.read("SASL", maxSASLLength)
	if err != nil {
		return false, err
	}
	final, proof, err := parseSCRAMFinal(string(body), first.binding, nonce)
	if err != nil {
		return false, err
	}
	signature, verified := verifier.VerifySCRAMProof(first.bare+","+serverFirst+","+final, proof)
	if !verified {
		return false, nil
	}
	return true, a.send(authSASLFinal, []byte("v="+base64.StdEncoding.EncodeToString(signature)))
}

// A nil response means absent (-1), not an explicitly empty response (0).
func parseSASLInitial(packet []byte) ([]byte, error) {
	mechanism, body, ok := bytes.Cut(packet, []byte{0})
	if !ok {
		return nil, roleAuthError("08P01", "invalid string in message")
	}
	if string(mechanism) != scramMechanism {
		return nil, roleAuthError("08P01", "client selected an invalid SASL authentication mechanism")
	}
	if len(body) >= 4 {
		n := int32(binary.BigEndian.Uint32(body))
		body = body[4:]
		if n == -1 && len(body) == 0 {
			return nil, nil
		}
		if n == int32(len(body)) {
			return body, nil
		}
	}
	return nil, roleAuthError("08P01", "invalid SASL initial response length")
}

type scramFirst struct {
	bare, nonce, binding string
}

func parseSCRAMFirst(message string) (scramFirst, error) {
	var first scramFirst
	if strings.IndexByte(message, 0) >= 0 {
		return first, malformedSCRAM()
	}
	switch {
	case strings.HasPrefix(message, "n,,"):
		first.binding = "biws"
	case strings.HasPrefix(message, "y,,"):
		first.binding = "eSws"
	case strings.HasPrefix(message, "n,a="), strings.HasPrefix(message, "y,a="):
		return first, roleAuthError("0A000", "client uses authorization identity, but it is not supported")
	default:
		return first, malformedSCRAM()
	}
	first.bare = message[3:]
	user, rest, more := strings.Cut(first.bare, ",")
	if strings.HasPrefix(user, "m=") {
		return first, roleAuthError("0A000", "client requires an unsupported SCRAM extension")
	}
	if !more || !strings.HasPrefix(user, "n=") {
		return first, malformedSCRAM()
	}
	// The n= value is deliberately ignored; the startup role owns the verifier.
	nonce, extensions, more := strings.Cut(rest, ",")
	if !strings.HasPrefix(nonce, "r=") || len(nonce) == 2 {
		return first, malformedSCRAM()
	}
	first.nonce = nonce[2:]
	for i := range len(first.nonce) {
		if c := first.nonce[i]; c < 0x21 || c > 0x7e {
			return first, roleAuthError("08P01", "non-printable characters in SCRAM nonce")
		}
	}
	if more && !validSCRAMExtensions(extensions, scramAttr('n')|scramAttr('r')) {
		return first, malformedSCRAM()
	}
	return first, nil
}

func parseSCRAMFinal(message, binding, nonce string) (string, [sha256.Size]byte, error) {
	var proof [sha256.Size]byte
	if strings.IndexByte(message, 0) >= 0 {
		return "", proof, malformedSCRAM()
	}
	last := strings.LastIndex(message, ",p=")
	if last < 0 {
		return "", proof, malformedSCRAM()
	}
	withoutProof, encodedProof := message[:last], message[last+3:]
	clientBinding, rest, more := strings.Cut(withoutProof, ",")
	if !more || !strings.HasPrefix(clientBinding, "c=") {
		return "", proof, malformedSCRAM()
	}
	if clientBinding[2:] != binding {
		return "", proof, roleAuthError("08P01", "unexpected SCRAM channel-binding attribute in client-final-message")
	}
	clientNonce, extensions, more := strings.Cut(rest, ",")
	if !strings.HasPrefix(clientNonce, "r=") || more && !validSCRAMExtensions(extensions, scramAttr('c')|scramAttr('r')|scramAttr('p')) {
		return "", proof, malformedSCRAM()
	}
	// A 44-byte Base64 string can decode to 33 bytes without padding.
	var decoded [sha256.Size + 1]byte
	if len(encodedProof) != base64.StdEncoding.EncodedLen(len(proof)) {
		return "", proof, malformedSCRAM()
	}
	if n, err := base64.StdEncoding.Strict().Decode(decoded[:], []byte(encodedProof)); err != nil || n != len(proof) {
		return "", proof, malformedSCRAM()
	}
	if clientNonce[2:] != nonce {
		err := roleAuthError("08P01", "invalid SCRAM response")
		err.Detail = "Nonce does not match."
		return "", proof, err
	}
	copy(proof[:], decoded[:])
	return withoutProof, proof, nil
}

// Unknown optional attributes stay on the signed transcript, but never shadow
// a required attribute or appear more than once. m= is reserved and unsupported.
func validSCRAMExtensions(input string, seen uint64) bool {
	seen |= scramAttr('m')
	for {
		field, rest, more := strings.Cut(input, ",")
		if len(field) < 3 || field[1] != '=' {
			return false
		}
		bit := scramAttr(field[0])
		if bit == 0 || seen&bit != 0 {
			return false
		}
		seen |= bit
		if !more {
			return true
		}
		input = rest
	}
}

func scramAttr(c byte) uint64 {
	switch {
	case c >= 'A' && c <= 'Z':
		return 1 << (c - 'A')
	case c >= 'a' && c <= 'z':
		return 1 << (c - 'a' + 26)
	default:
		return 0
	}
}

func malformedSCRAM() *sqlstate.Error {
	return roleAuthError("08P01", "malformed SCRAM message")
}
