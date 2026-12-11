package pgcrypto

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"testing"

	"stuntgres/internal/sqlstate"
)

func pgpKeyTestMPI(dst []byte, n *big.Int) []byte {
	return append(binary.BigEndian.AppendUint16(dst, uint16(n.BitLen())), n.Bytes()...)
}

func pgpKeyTestBody(t *testing.T) (prefix, secret []byte, n, d *big.Int) {
	t.Helper()
	// The fixed test-only 512-bit RSA export also anchors the reference size witness.
	p, _ := new(big.Int).SetString("e213fff65a53a11fe25dfc1435537912fa283fd5a684a443c317e6760efe729d", 16)
	q, _ := new(big.Int).SetString("c0f7d2be4d11676e195f636f22c0355421a30103bf593bd7ea3af55effe2b3d1", 16)
	e, one := big.NewInt(65537), big.NewInt(1)
	n = new(big.Int).Mul(p, q)
	phi := new(big.Int).Mul(new(big.Int).Sub(p, one), new(big.Int).Sub(q, one))
	d = new(big.Int).ModInverse(e, phi)
	u := new(big.Int).ModInverse(p, q)
	if n.BitLen() != 512 || d == nil || u == nil {
		t.Fatal("invalid fixed key fixture")
	}
	prefix = pgpKeyTestMPI([]byte{4, 0xd1, 0x39, 0x23, 0x43, 1}, n)
	prefix = pgpKeyTestMPI(prefix, e)
	for _, m := range []*big.Int{d, p, q, u} {
		secret = pgpKeyTestMPI(secret, m)
	}
	return prefix, secret, n, d
}

func pgpKeyTestFrame(tag byte, body []byte) []byte {
	// Old-format two-octet definite form (for tags below 16).
	return append(binary.BigEndian.AppendUint16([]byte{0x81 | tag<<2}, uint16(len(body))), body...)
}

func pgpKeyTestPartial(tag byte, body []byte) []byte {
	wire := []byte{0xc0 | tag}
	for len(body) > 8 {
		wire = append(wire, 0xe3)
		wire = append(wire, body[:8]...)
		body = body[8:]
	}
	return append(append(wire, byte(len(body))), body...)
}

func pgpKeyTestID(prefix []byte) string {
	wire := binary.BigEndian.AppendUint16([]byte{0x99}, uint16(len(prefix)))
	sum := sha1.Sum(append(wire, prefix...))
	return fmt.Sprintf("%X", sum[12:])
}

func TestPgcryptoPGPPublicRSAKeyPackets(t *testing.T) {
	ctx := context.Background()
	prefix, secret, n, d := pgpKeyTestBody(t)
	withPrimary := append(pgpKeyTestFrame(5, []byte{255}), pgpKeyTestPartial(14, prefix)...)
	pub, err := pgpReadPublicKey(ctx, string(withPrimary), false, "", false)
	if err != nil {
		t.Fatal("public subkey with skipped primary", err)
	}
	defer pub.clear()
	if pub.public.N.Cmp(n) != 0 || pub.public.E != 65537 || pub.algorithm != 1 || pub.private != nil {
		t.Fatal("incorrect RSA public components")
	}
	clearBody := pgpKeyTestProtect(t, prefix, secret, "", 0, 0, 0, 0, nil)
	key, err := pgpReadPublicKey(ctx, string(pgpKeyTestFrame(7, clearBody)), true, "", false)
	if err != nil {
		t.Fatal("standalone clear private subkey", err)
	}
	defer key.clear()
	if key.private == nil || key.private.N.Cmp(n) != 0 || key.private.D.Cmp(d) != 0 || key.id != pub.id {
		t.Fatal("incorrect private key import")
	}
	owned := []*big.Int{key.private.N, key.private.D, key.private.Primes[0], key.private.Primes[1], key.private.Precomputed.Qinv}
	key.clear()
	for _, i := range owned {
		if i == nil || i.Sign() != 0 {
			t.Fatal("key cleanup did not erase an owned integer")
		}
	}
	if key.private != nil || key.public.N != nil {
		t.Fatal("key cleanup retained a reference")
	}

	badWidth := bytes.Clone(prefix)
	binary.BigEndian.PutUint16(badWidth[6:8], 511) // Same 64 octets, different wire fingerprint.
	if got, err := pgpKeyID(ctx, string(pgpKeyTestFrame(14, badWidth))); err != nil || got != pgpKeyTestID(badWidth) {
		t.Fatal("observer interpreted a noncanonical RSA MPI as a number", err)
	}
	badD := bytes.Clone(secret)
	dWidth := binary.BigEndian.Uint16(badD)
	if dWidth%8 == 1 {
		dWidth++
	} else {
		dWidth--
	}
	binary.BigEndian.PutUint16(badD, dWidth)
	for _, tc := range []struct {
		name, primary string
		wire          []byte
		secret        bool
	}{
		{"need_secret_before_version", "Cannot decrypt with public key", pgpKeyTestFrame(14, nil), true},
		{"need_public_before_version", "Refusing to encrypt with secret key", pgpKeyTestFrame(7, nil), false},
		{"second_primary", "Several keys given - pgcrypto does not handle keyring", append(pgpKeyTestFrame(5, nil), pgpKeyTestFrame(6, nil)...), false},
		{"unsupported_version_before_body_eof", "Only V4 key packets are supported", pgpKeyTestFrame(14, []byte{3}), false},
		{"public_mpi_width", "Math operation failed", pgpKeyTestFrame(14, badWidth), false},
		{"private_mpi_width", "Math operation failed", pgpKeyTestFrame(7, pgpKeyTestProtect(t, prefix, badD, "", 0, 0, 0, 0, nil)), true},
		{"duplicate_before_later_framing", "Several subkeys not supported", append(append(withPrimary, pgpKeyTestFrame(14, prefix)...), 0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pgpReadPublicKey(ctx, string(tc.wire), tc.secret, "", false)
			if got != nil {
				got.clear()
				t.Fatal("unexpected RSA key")
			}
			pgpUnitError(t, err, tc.primary)
		})
	}
	t.Run("factor_bounds", func(t *testing.T) {
		for i, factor := range []*big.Int{n, new(big.Int).Lsh(n, 8)} {
			private := pgpKeyTestMPI(nil, d)
			for j := range 2 {
				p := big.NewInt(3)
				if i == j {
					p = factor
				}
				private = pgpKeyTestMPI(private, p)
			}
			private = pgpKeyTestMPI(private, big.NewInt(1))
			body := pgpKeyTestProtect(t, prefix, private, "", 0, 0, 0, 0, nil)
			got, err := pgpReadPublicKey(ctx, string(pgpKeyTestFrame(7, body)), true, "", false)
			if got != nil {
				got.clear()
				t.Fatal("imported key with a factor at least as large as its modulus")
			}
			pgpUnitError(t, err, "Math operation failed")
		}
	})
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := pgpReadPublicKey(canceled, string(withPrimary), false, "", false); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("key parse did not stop on cancel", err)
	}
}

func pgpKeyTestProtect(t *testing.T, prefix, secret []byte, password string, usage, cipherID, mode, digest byte, newHash func() hash.Hash) []byte {
	t.Helper()
	packet := append(bytes.Clone(prefix), usage)
	plain := bytes.Clone(secret)
	if usage == 254 {
		sum := sha1.Sum(secret)
		plain = append(plain, sum[:]...)
	} else {
		var sum uint16
		for _, c := range secret {
			sum += uint16(c)
		}
		plain = binary.BigEndian.AppendUint16(plain, sum)
	}
	if usage == 0 {
		return append(packet, plain...)
	}
	packet = append(packet, cipherID, mode, digest)
	salted := []byte(password)
	if mode != 0 {
		salt := []byte{8, 7, 6, 5, 4, 3, 2, 1}
		salted = append(bytes.Clone(salt), password...)
		packet = append(packet, salt...)
	}
	material := salted
	if mode == 3 {
		packet = append(packet, 0) // Encodes 1024 octets, more than this fixture's salt+password.
		material = bytes.Repeat(salted, (1024+len(salted)-1)/len(salted))[:1024]
	}
	keySize := 16 + int(cipherID-7)*8
	var key []byte
	for round := 0; len(key) < keySize; round++ {
		h := newHash()
		h.Write(make([]byte, round))
		h.Write(material)
		key = h.Sum(key)
	}
	b, err := aes.NewCipher(key[:keySize])
	if err != nil {
		t.Fatal("fixture cipher", err)
	}
	iv := []byte("test IV 16 bytes")
	cipher.NewCFBEncrypter(b, iv).XORKeyStream(plain, plain)
	return append(append(packet, iv...), plain...)
}

func TestPgcryptoPGPPublicRSASecretUnlock(t *testing.T) {
	ctx := context.Background()
	prefix, secret, _, d := pgpKeyTestBody(t)
	for _, tc := range []struct {
		name, password                string
		usage, cipherID, mode, digest byte
		hash                          func() hash.Hash
	}{
		{"empty_simple_sha256", "", 254, 7, 0, 8, sha256.New},
		{"empty_salted_sha1", "", 255, 7, 1, 2, sha1.New},
		{"salted_md5_aes192", "example", 255, 8, 1, 1, md5.New},
		{"iterated_sha1_aes256", "example", 254, 9, 3, 2, sha1.New},
		{"iterated_sha384", "example", 254, 9, 3, 9, sha512.New384},
		{"simple_sha512", "example", 255, 9, 0, 10, sha512.New},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := pgpKeyTestProtect(t, prefix, secret, tc.password, tc.usage, tc.cipherID, tc.mode, tc.digest, tc.hash)
			wire := string(pgpKeyTestPartial(7, body))
			key, err := pgpReadPublicKey(ctx, wire, true, tc.password, true)
			if err != nil {
				t.Fatal("unlock protected subkey", err)
			}
			defer key.clear()
			if key.private == nil || key.private.D.Cmp(d) != 0 {
				t.Fatal("wrong private exponent after unlock")
			}
			_, err = pgpReadPublicKey(ctx, wire, true, "", false)
			pgpUnitError(t, err, "Need password for secret key")

			body[len(body)-1] ^= 1 // Alter the encrypted trailer, not an MPI.
			_, err = pgpReadPublicKey(ctx, string(pgpKeyTestFrame(7, body)), true, tc.password, true)
			pgpUnitError(t, err, "Corrupt key packet")
			_, err = pgpReadPublicKey(ctx, string(pgpKeyTestFrame(7, body[:len(body)-1])), true, tc.password, true)
			pgpUnitError(t, err, "Wrong key or corrupt data")
		})
	}

	badMode := append(bytes.Clone(prefix), 254, 127, 2, 8)
	for _, tc := range []struct {
		body    []byte
		present bool
		primary string
	}{
		{badMode, false, "Need password for secret key"},
		{badMode, true, "Bad S2K mode"},
		{append(bytes.Clone(prefix), 254, 127, 0, 8), true, "Unsupported cipher algorithm"},
		{append(bytes.Clone(prefix), 254, 7, 0, 127), true, "Wrong key or corrupt data"},
		{append(bytes.Clone(prefix), 253), true, "Corrupt key packet"},
	} {
		_, err := pgpReadPublicKey(ctx, string(pgpKeyTestFrame(7, tc.body)), true, "", tc.present)
		pgpUnitError(t, err, tc.primary)
	}
	badMode[5] = 3 // A sign-only secret subkey still demands a protected passphrase.
	_, err := pgpReadPublicKey(ctx, string(pgpKeyTestFrame(7, badMode)), true, "", false)
	pgpUnitError(t, err, "Need password for secret key")
}

func TestPgcryptoPGPPublicRSASession(t *testing.T) {
	ctx := context.Background()
	prefix, secret, _, _ := pgpKeyTestBody(t)
	key := string(pgpKeyTestFrame(7, pgpKeyTestProtect(t, prefix, secret, "", 0, 0, 0, 0, nil)))
	const want = "RSA auth at EOF"
	digest := sha1.Sum(nil) // Public decrypt does not pass its key password to S2K.
	block, err := aes.NewCipher(digest[:16])
	if err != nil {
		t.Fatal(err)
	}
	inner := append([]byte{203, 6 + byte(len(want)), 't', 0, 0, 0, 0, 0}, want...)
	plain := append(make([]byte, 18), inner...)
	plain = append(plain, 211, 20)
	sum := sha1.Sum(plain)
	plain = append(plain, sum[:]...)
	body := make([]byte, 1+len(plain))
	body[0] = 1
	cipher.NewCFBEncrypter(block, make([]byte, 16)).XORKeyStream(body[1:], plain)
	if len(body) != 64 {
		t.Fatal("fixture must fill one 64-byte partial chunk")
	}
	skesk := []byte{195, 4, 4, 7, 0, 2}
	knownUnavailable := []byte{195, 4, 4, 10, 0, 2}
	badMode := []byte{195, 4, 4, 127, 2, 8}
	badMDC := bytes.Clone(body)
	badMDC[len(badMDC)-1] ^= 1
	for _, tc := range []struct {
		name, primary string
		packets       []byte
	}{
		{"definite_eof", "", append([]byte{210, 65}, body...)},
		{"partial_eof", "", append([]byte{210, 231}, body...)},
		{"partial_with_terminator", "", append(append([]byte{210, 230}, body...), 0)},
		{"missing_partial_terminator", "Wrong key or corrupt data", append([]byte{210, 230}, body...)},
		{"bad_mdc_at_eof", "Wrong key or corrupt data", append([]byte{210, 65}, badMDC...)},
		{"incomplete_mdc_at_eof", "Wrong key or corrupt data", append([]byte{210, 65}, body[:len(body)-1]...)},
		{"malformed_outer_suffix", "Wrong key or corrupt data", append(append([]byte{210, 64}, body...), 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := string(append(bytes.Clone(skesk), tc.packets...))
			got, err := pgpDecrypt(ctx, PgcryptoPGPInvocation{input: input, key: key, public: true, password: "unused", passwordPresent: true})
			if tc.primary != "" {
				if got != "" {
					t.Fatal("invalid data published plaintext")
				}
				pgpUnitError(t, err, tc.primary)
			} else if err != nil || got != want {
				t.Fatal("public data packet", err)
			}
		})
	}
	for _, tc := range []struct {
		name, primary string
		wire          []byte
	}{
		{"version_before_cipher", "Wrong key or corrupt data", append(bytes.Clone(knownUnavailable), 210, 1, 2)},
		{"known_unavailable_cipher", "Unsupported cipher algorithm", append(bytes.Clone(knownUnavailable), 210, 1, 1)},
		{"mode_before_cipher", "Bad S2K mode", badMode},
		{"mode_before_continuation", "Bad S2K mode", append([]byte{195, 226}, badMode[2:]...)},
		{"skip_s2k_after_key", "Wrong key or corrupt data", append(bytes.Clone(skesk), badMode...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pgpDecrypt(ctx, PgcryptoPGPInvocation{input: string(tc.wire), key: key, public: true})
			if got != "" {
				t.Fatal("invalid packet published plaintext")
			}
			pgpUnitError(t, err, tc.primary)
		})
	}
	_, err = pgpDecrypt(ctx, PgcryptoPGPInvocation{input: string(badMode), password: "unused"})
	pgpUnitError(t, err, "Unsupported cipher algorithm")
	_, err = pgpDecrypt(ctx, PgcryptoPGPInvocation{input: string(append(bytes.Clone(skesk), append([]byte{210, 65}, body...)...))})
	pgpUnitError(t, err, "Wrong key or corrupt data")
}

func TestPgcryptoPGPPublicRSAEntropy(t *testing.T) {
	prefix, _, n, d := pgpKeyTestBody(t)
	call := PgcryptoPGPInvocation{
		input: "entropy", key: string(pgpKeyTestFrame(14, prefix)), public: true,
		options: pgpOptions{cipher: pgpAES128},
	}
	const paddingSize = 42 // 512-bit modulus, three framing bytes and a 19-byte AES128 session.
	for _, outcome := range []string{"success", "late_failure", "late_cancel"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var borrowed [5][]byte
			calls := 0
			wire, err := PgcryptoPGPEncrypt(ctx, call, func(dst []byte) error {
				if calls >= len(borrowed) || len(dst) != [...]int{32, paddingSize, 1, 1, 1}[calls] {
					t.Fatalf("unexpected entropy request %d (%d bytes)", calls, len(dst))
				}
				borrowed[calls] = dst
				calls++
				switch calls {
				case 1:
					for i := range dst {
						dst[i] = 0xa1
					}
				case 2:
					for i := range dst {
						dst[i] = 0x6d
					}
					dst[0], dst[len(dst)-1] = 0, 0
				case 3:
					dst[0] = 0 // Retry the same slot, then visit the final zero.
				case 4:
					dst[0] = 0x71
				case 5:
					dst[0] = 0x72
					switch outcome {
					case "late_failure":
						return errors.New("late entropy failure")
					case "late_cancel":
						cancel()
					}
				}
				return nil
			})
			if calls != len(borrowed) {
				t.Fatalf("entropy did not reach the late refill: %d requests", calls)
			}
			if &borrowed[2][0] != &borrowed[1][0] || &borrowed[3][0] != &borrowed[1][0] || &borrowed[4][0] != &borrowed[1][paddingSize-1] {
				t.Fatal("refills did not target the zero padding slots")
			}
			for i, owned := range borrowed {
				if !bytes.Equal(owned, make([]byte, len(owned))) {
					t.Fatalf("invocation left entropy in owned buffer %d", i)
				}
			}
			switch outcome {
			case "late_failure":
				var diagnostic *sqlstate.Error
				if wire != "" || !errors.As(err, &diagnostic) || *diagnostic != (sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "XX000", Message: "could not generate a random number"}) {
					t.Fatal("unexpected late entropy failure result", err)
				}
			case "late_cancel":
				if wire != "" || !errors.Is(err, context.Canceled) {
					t.Fatal("unexpected late entropy cancellation result", err)
				}
			case "success":
				if err != nil || len(wire) < 14 || wire[0] != 193 || len(wire) < 2+int(wire[1]) {
					t.Fatal("missing emitted PKESK", err)
				}
				packet := []byte(wire[2 : 2+int(wire[1])])
				if len(packet) <= 12 || int(binary.BigEndian.Uint16(packet[10:12])) != new(big.Int).SetBytes(packet[12:]).BitLen() {
					t.Fatal("bad emitted MPI")
				}
				encoded := new(big.Int).Exp(new(big.Int).SetBytes(packet[12:]), d, n).FillBytes(make([]byte, 64))
				session := append([]byte{0, 7}, bytes.Repeat([]byte{0xa1}, 16)...)
				session = binary.BigEndian.AppendUint16(session, 16*0xa1)
				expected := append([]byte{0, 2, 0x71}, bytes.Repeat([]byte{0x6d}, paddingSize-2)...)
				expected = append(append(expected, 0x72), session...)
				if !bytes.Equal(encoded, expected) {
					t.Fatal("refill did not produce the expected nonzero padding and session")
				}
			}
		})
	}
}

func TestPgcryptoPGPPublicRSASelectors(t *testing.T) {
	ctx := context.Background()
	prefix, _, _, _ := pgpKeyTestBody(t)
	id := pgpKeyTestID(prefix)
	pub := pgpKeyTestPartial(14, prefix)
	protectedTail := pgpKeyTestFrame(7, append(bytes.Clone(prefix), 254, 127))
	elgamal := []byte{4, 0, 0, 0, 0, 16, 0, 1, 1, 0, 2, 2, 0, 2, 3}
	dsa := []byte{4, 0, 0, 0, 0, 17, 0, 1, 1, 0, 2, 2, 0, 2, 3, 0, 3, 4}
	pk := pgpKeyTestFrame(1, []byte{3, 0, 0, 1, 2, 3, 4, 5, 0xab})
	pkZero := pgpKeyTestFrame(1, []byte{3, 0, 0, 0, 0, 0, 0, 0, 0})
	sk := pgpKeyTestFrame(3, nil)
	pkChunk := append([]byte{0xc1, 0xe4}, pk[3:]...)
	pkChunk = append(pkChunk, make([]byte, 7)...)
	const bad = "Wrong key or corrupt data"
	const duplicate = "Several keys given - pgcrypto does not handle keyring"
	for _, tc := range []struct {
		name, id, primary string
		wire              []byte
	}{
		{"partial_prefix", id, "", pub},
		{"opaque_protected_tail", id, "", protectedTail},
		{"elgamal_public_prefix", pgpKeyTestID(elgamal), "", pgpKeyTestFrame(14, elgamal)},
		{"dsa_sign_only", "", "No encryption key found", pgpKeyTestFrame(14, dsa)},
		{"anonymous", "ANYKEY", "", pkZero},
		{"symmetric_only", "SYMKEY", "", bytes.Join([][]byte{sk, sk}, nil)},
		{"public_over_symmetric", "00000102030405AB", "", bytes.Join([][]byte{pk, sk}, nil)},
		{"stop_at_partial_data_header", "00000102030405AB", "", bytes.Join([][]byte{pk, {0xd2, 0xf8}}, nil)},
		{"incomplete_data_length", "", bad, bytes.Join([][]byte{pk, {0xd2, 0xff, 0}}, nil)},
		{"early_eof_inside_skipped_chunk", "00000102030405AB", "", pkChunk[:len(pkChunk)-1]},
		{"missing_length_after_full_chunk", "", bad, pkChunk},
		{"duplicate_subkeys", "", duplicate, bytes.Join([][]byte{pub, protectedTail}, nil)},
		{"parse_failure_before_duplicate_sanity", "", bad, bytes.Join([][]byte{pub, protectedTail, {0}}, nil)},
		{"primary_failure_is_immediate", "", duplicate, []byte{0xc6, 0, 0xc5, 0, 0}},
		{"mixed_singletons", "", bad, bytes.Join([][]byte{pub, pk}, nil)},
		{"duplicate_before_mixed_sanity", "", duplicate, bytes.Join([][]byte{pub, pk, pkZero}, nil)},
		{"pkesk_version_before_recipient", "", "Bad error code", pgpKeyTestFrame(1, []byte{2})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pgpKeyID(ctx, string(tc.wire))
			if tc.primary != "" {
				pgpUnitError(t, err, tc.primary)
			} else if err != nil {
				t.Fatal("selector", err)
			}
			if got != tc.id {
				t.Fatalf("selector = %q, want %q", got, tc.id)
			}
		})
	}
}
