package authorization

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"stuntgres/internal/sqltype/unicode16"
)

type PasswordNotice uint8

const (
	PasswordNoNotice PasswordNotice = iota
	PasswordEmptyNotice
	PasswordMD5Notice
)

type roleSCRAM struct {
	iterations           int
	encodedSalt          string
	salt, stored, server []byte
}

// RolePasswordVerifier is the immutable verifier captured for a password
// exchange. The zero value cannot authenticate.
type RolePasswordVerifier struct {
	md5   string
	scram roleSCRAM
	mock  bool
}

// PasswordVerifier captures the usable password, independently of LOGIN.
func (d RoleDescriptor) PasswordVerifier() RolePasswordVerifier {
	const postgresEpochUnixMicros = 946684800000000
	if d.Password == "" || d.HasValidUntil && d.ValidUntil < time.Now().UnixMicro()-postgresEpochUnixMicros {
		return RolePasswordVerifier{}
	}
	return parseRolePasswordVerifier(d.Password)
}

func parseRolePasswordVerifier(password string) RolePasswordVerifier {
	if roleMD5(password) {
		return RolePasswordVerifier{md5: password}
	}
	if scram, ok := parseRoleSCRAM(password); ok {
		return RolePasswordVerifier{scram: scram}
	}
	return RolePasswordVerifier{}
}

// Method is the stored verifier's type, or empty for an unusable password.
func (v RolePasswordVerifier) Method() string {
	if v.md5 != "" {
		return "md5"
	}
	if v.scram.stored != nil {
		return "scram-sha-256"
	}
	return ""
}

// VerifyPlaintext checks a cleartext password without performing admission.
func (v RolePasswordVerifier) VerifyPlaintext(ctx context.Context, name, password string) (bool, error) {
	if v.md5 != "" {
		digest := roleMD5Digest(password, name)
		return hmac.Equal(digest[:], []byte(v.md5)), nil
	}
	if v.scram.server == nil || v.mock {
		return false, nil
	}
	salted, err := roleSCRAMSaltedPassword(ctx, roleSASLprep(password), v.scram.salt, v.scram.iterations)
	if err != nil {
		return false, err
	}
	return hmac.Equal(roleHMAC(salted, "Server Key"), v.scram.server), nil
}

// VerifyMD5Response checks a response to an MD5 authentication challenge.
func (v RolePasswordVerifier) VerifyMD5Response(response []byte, salt [4]byte) bool {
	if v.md5 == "" {
		return false
	}
	digest := roleMD5Digest(v.md5[3:], string(salt[:]))
	return hmac.Equal(digest[:], response)
}

var mockSCRAMKey [sha256.Size]byte

// MockRoleSCRAM builds a stable per-name challenge that can never authenticate.
func MockRoleSCRAM(key *[32]byte, name string, iterations int) RolePasswordVerifier {
	salt := roleHMAC(key[:], name)
	return RolePasswordVerifier{
		scram: roleSCRAM{
			iterations:  iterations,
			encodedSalt: base64.StdEncoding.EncodeToString(salt[:16]),
			stored:      mockSCRAMKey[:],
		},
		mock: true,
	}
}

// SCRAMChallenge exposes only the public parameters of a SCRAM verifier.
func (v RolePasswordVerifier) SCRAMChallenge() (salt string, iterations int) {
	return v.scram.encodedSalt, v.scram.iterations
}

// VerifySCRAMProof verifies the exact transcript and signs it on success.
func (v RolePasswordVerifier) VerifySCRAMProof(transcript string, proof [sha256.Size]byte) ([]byte, bool) {
	clientSignature := roleHMAC(v.scram.stored, transcript)
	for i := range proof {
		proof[i] ^= clientSignature[i]
	}
	stored := sha256.Sum256(proof[:])
	if !hmac.Equal(stored[:], v.scram.stored) || v.mock {
		return nil, false
	}
	return roleHMAC(v.scram.server, transcript), true
}

func parseRoleSCRAM(s string) (roleSCRAM, bool) {
	var out roleSCRAM
	rest, ok := strings.CutPrefix(s, "SCRAM-SHA-256$")
	if !ok {
		return out, false
	}
	iterations, rest, ok := strings.Cut(rest, ":")
	if !ok {
		return out, false
	}
	salt, rest, ok := strings.Cut(rest, "$")
	if !ok {
		return out, false
	}
	stored, server, ok := strings.Cut(rest, ":")
	if !ok {
		return out, false
	}
	// Release strtol permits leading ASCII whitespace, a sign, leading zeroes,
	// and nonpositive counts. Classification is separate from key generation.
	originalIterations := iterations
	iterations = strings.TrimLeft(iterations, " \t\r\n\v\f")
	if originalIterations != "" && iterations == "" {
		return out, false
	}
	var n int64
	var err error
	if iterations != "" {
		n, err = strconv.ParseInt(iterations, 10, 64)
	}
	if err != nil {
		return out, false
	}
	out.iterations = int(int32(n))
	decode := func(s string) ([]byte, error) {
		s = strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				return -1
			}
			return r
		}, s)
		return base64.StdEncoding.DecodeString(s)
	}
	out.salt, err = decode(salt)
	if err != nil {
		return out, false
	}
	out.stored, err = decode(stored)
	if err != nil || len(out.stored) != 32 {
		return out, false
	}
	out.server, err = decode(server)
	if err != nil || len(out.server) != 32 {
		return out, false
	}
	out.encodedSalt = salt
	return out, true
}
func roleMD5(s string) bool {
	if len(s) != 35 || !strings.HasPrefix(s, "md5") {
		return false
	}
	for _, c := range s[3:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func roleMD5Digest(password, salt string) [3 + md5.Size*2]byte {
	h := md5.New()
	h.Write([]byte(password))
	h.Write([]byte(salt))
	var sum [md5.Size]byte
	var digest = [3 + md5.Size*2]byte{'m', 'd', '5'}
	hex.Encode(digest[3:], h.Sum(sum[:0]))
	return digest
}

func roleHMAC(key []byte, message string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(message))
	return h.Sum(nil)
}
func roleSCRAMSaltedPassword(ctx context.Context, password string, salt []byte, iterations int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// PostgreSQL's Hi computes U1 even when a preencoded count is <=0.
	// Reuse the keyed hash and fixed buffers so attacker-selected iteration
	// counts remain interruptible without workers or per-iteration allocation.
	h := hmac.New(sha256.New, []byte(password))
	var u, salted [sha256.Size]byte
	block := [4]byte{0, 0, 0, 1}
	h.Write(salt)
	h.Write(block[:])
	h.Sum(u[:0])
	salted = u
	for i := 1; i < iterations; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h.Reset()
		h.Write(u[:])
		h.Sum(u[:0])
		for j := range salted {
			salted[j] ^= u[j]
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return salted[:], nil
}
func roleSCRAMKeys(ctx context.Context, password string, salt []byte, iterations int) ([]byte, []byte, error) {
	salted, err := roleSCRAMSaltedPassword(ctx, password, salt, iterations)
	if err != nil {
		return nil, nil, err
	}
	client := roleHMAC(salted, "Client Key")
	stored := sha256.Sum256(client)
	return stored[:], roleHMAC(salted, "Server Key"), nil
}
func PrepareRolePassword(ctx context.Context, name, password string) (string, PasswordNotice, error) {
	return PrepareRolePasswordWithSCRAMIterations(ctx, name, password, 4096)
}

// PrepareRolePasswordWithSCRAMIterations uses the configured count for a new
// SCRAM verifier. An already encoded password keeps its original parameters.
func PrepareRolePasswordWithSCRAMIterations(ctx context.Context, name, password string, iterations int) (string, PasswordNotice, error) {
	if err := ctx.Err(); err != nil {
		return "", PasswordNoNotice, err
	}
	if password == "" {
		return "", PasswordEmptyNotice, nil
	}
	verifier := parseRolePasswordVerifier(password)
	method := verifier.Method()
	if method != "" {
		if len(password) > 512 {
			return "", PasswordNoNotice, roleDiagnostic("54000", "encrypted password is too long", "Encrypted passwords must be no longer than 512 bytes.")
		}
		empty, err := verifier.VerifyPlaintext(ctx, name, "")
		if err != nil {
			return "", PasswordNoNotice, err
		}
		if empty {
			return "", PasswordEmptyNotice, nil
		}
		if method == "md5" {
			return password, PasswordMD5Notice, nil
		}
		return password, PasswordNoNotice, nil
	}
	prepared := roleSASLprep(password)
	var salt [16]byte
	if _, err := io.ReadFull(rand.Reader, salt[:]); err != nil {
		return "", PasswordNoNotice, fmt.Errorf("stuntgres: generating role password salt: %w", err)
	}
	stored, server, err := roleSCRAMKeys(ctx, prepared, salt[:], iterations)
	if err != nil {
		return "", PasswordNoNotice, err
	}
	return "SCRAM-SHA-256$" + strconv.Itoa(iterations) + ":" + base64.StdEncoding.EncodeToString(salt[:]) +
		"$" + base64.StdEncoding.EncodeToString(stored) + ":" + base64.StdEncoding.EncodeToString(server), PasswordNoNotice, nil
}

func saslInRanges(r rune, ranges []rune) bool {
	lo, hi := 0, len(ranges)/2
	for lo < hi {
		mid := lo + (hi-lo)/2
		if r < ranges[2*mid] {
			hi = mid
		} else if r > ranges[2*mid+1] {
			lo = mid + 1
		} else {
			return true
		}
	}
	return false
}

// REL_18_0 checks mapped input, not normalized output. Failure uses original
// bytes, including invalid UTF8. Its pure-ASCII fast path includes controls.
func roleSASLprep(password string) string {
	ascii := true
	for i := range len(password) {
		if password[i] >= 128 {
			ascii = false
			break
		}
	}
	if ascii || !utf8.ValidString(password) {
		return password
	}
	mapped := make([]rune, 0, utf8.RuneCountInString(password))
	rtl := false
	left := false
	for _, r := range password {
		if saslInRanges(r, sasl_non_ascii_space_ranges[:]) {
			r = ' '
		} else if saslInRanges(r, sasl_commonly_mapped_to_nothing_ranges[:]) {
			continue
		}
		if saslInRanges(r, sasl_prohibited_output_ranges[:]) || saslInRanges(r, sasl_unassigned_codepoint_ranges[:]) {
			return password
		}
		rtl = rtl || saslInRanges(r, sasl_RandALCat_codepoint_ranges[:])
		left = left || saslInRanges(r, sasl_LCat_codepoint_ranges[:])
		mapped = append(mapped, r)
	}
	if len(mapped) == 0 ||
		rtl && (left || !saslInRanges(mapped[0], sasl_RandALCat_codepoint_ranges[:]) || !saslInRanges(mapped[len(mapped)-1], sasl_RandALCat_codepoint_ranges[:])) {
		return password
	}
	result, err := unicode16.Normalize(context.Background(), string(mapped), unicode16.NFKC)
	if err != nil {
		return password
	}
	return result
}
