package reference_test

import (
	"bytes"
	"crypto/cipher"
	"crypto/rsa"
	"crypto/sha1"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const rsaReleasedPlaintext = "Secret message."

func rsaWireDecrypt(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, packet, secret []byte, text bool, want any, trailing ...any) {
	t.Helper()
	name, typ := "pgp_pub_decrypt_bytea", "BYTEA"
	if text {
		name, typ = "pgp_pub_decrypt", "TEXT"
	}
	q := "SELECT " + name + "($1::bytea,$2::bytea"
	if len(trailing) > 0 {
		q += ",$3::text"
	}
	if len(trailing) > 1 {
		q += ",$4::text"
	}
	s := fixture.Select(q+")", []string{name}, []string{typ}, [][]any{{want}}, append([]any{packet, secret}, trailing...)...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) { pgpMetadata(t, rows, name, typ, false, false) }
	pgpBoth(t, p, c, r, s)
}

func TestReferencePgcryptoPGPPublicRSAVectors(t *testing.T) {
	f := rsaFixtures(t)
	pub := f.subkey(t, false)
	id := rsaTestKeyID(t, pub)
	if strings.ToUpper(hex.EncodeToString(id[:])) != rsaKnownID {
		t.Fatal("released RSA fingerprint anchor")
	}
	// The exact value is published in REL_18_6 expected/pgp-pubkey-decrypt.out,
	// keytbl.id=6 and encdata.id=4. Pin it independently in both the wire reader
	// and the SQL return values.
	d := rsaTestOpen(t, f, f.message)
	if string(d.data) != rsaReleasedPlaintext || d.profile.cipher != 7 || d.keySize != 16 {
		t.Fatal("published GnuPG AES128 message anchor")
	}
	session := append([]byte{7}, bytes.Repeat([]byte{0x46}, 16)...)
	anonymous := rsaTestMessage(t, f, [8]byte{}, session, pgpRFCLiteral("anonymous recipient", "old1", 't'))
	binaryData := rsaTestMessage(t, f, id, session, pgpRFCLiteral("\x00\x80\xff", "old1", 'b'))
	crlf := rsaTestMessage(t, f, id, session, pgpRFCLiteral("é\r\nx", "", 'u'))
	invalidUTF8 := rsaTestMessage(t, f, id, session, pgpRFCLiteral("\xff", "old1", 't'))
	shortSession := []byte{9, 0x46, 0x73, 0xa1}
	shortPayload := binary.BigEndian.AppendUint16(bytes.Clone(shortSession), rsaTestChecksum(shortSession[1:]))
	var padded [16]byte
	copy(padded[:], shortSession[1:])
	shortMessage := append(rsaTestPKESK(t, f, id, shortPayload),
		rsaTestData(t, padded[:], pgpRFCLiteral("wire key determines AES width", "", 't'))...)
	marker := pgpRFCFrame(10, []byte("PGP"), "old1")
	marked := append(append(bytes.Clone(marker), f.message...), marker...)

	// Algorithm 2 is encryption-capable. The 512-byte partial chunk splits a
	// secret MPI; the PKESK separately uses a definite old-format length.
	pub2, sec2 := bytes.Clone(pub), bytes.Clone(f.subkey(t, true))
	pub2[5], sec2[5] = 2, 2
	alg2 := rsaFixture{public: pgpRFCFrame(14, pub2, "old2"), secret: pgpRFCPartialFrame(7, sec2, 9, 1)}
	wire2 := rsaTestMessage(t, alg2, rsaTestKeyID(t, pub2), session, pgpRFCLiteral("RSA encrypt-only", "", 't'))
	wire2PKESK, wire2Data, err := pgpRFCRead(wire2, false)
	if err != nil {
		t.Fatal("authored algorithm 2 framing", err)
	}
	wire2 = append(pgpRFCFrame(1, wire2PKESK.body, "old2"), wire2Data...)

	// A framed MPI with extra leading zeroes is readable, but the release's
	// numeric conversion checks that its actual width equals its encoded bits.
	pkesk, data, err := pgpRFCRead(anonymous, false)
	if err != nil {
		t.Fatal("authored anonymous framing", err)
	}
	_, mpi, _ := rsaTestMPI(t, pkesk.body[10:])
	wide := binary.BigEndian.AppendUint16(bytes.Clone(pkesk.body[:10]), uint16(8*len(mpi)+1))
	wide = append(append(wide, 0), mpi...)
	wideMessage := append(pgpRFCFrame(1, wide, "five"), data...)

	// A separate valid modulus from the released test key's primary component,
	// placed in a synthetic secret subkey frame for the anonymous negative case.
	// An all-zero recipient reaches RSA, so invalid padding is "Wrong key",
	// not a result of an early nonzero key-ID mismatch (pgp-pubdec.c).
	unrelated := pgpRFCFrame(7, rsaTestPacket(t, f.secret, 5), "old2")
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, _ bool) {
		t.Run("released", func(t *testing.T) {
			rsaWireDecrypt(t, p, c, r, f.message, f.secret, true, rsaReleasedPlaintext)
			rsaWireDecrypt(t, p, c, r, f.message, f.secret, false, rsaReleasedPlaintext)
			rsaWireDecrypt(t, p, c, r, marked, f.secret, true, rsaReleasedPlaintext)
		})
		t.Run("anonymous", func(t *testing.T) {
			rsaWireDecrypt(t, p, c, r, anonymous, f.secret, true, "anonymous recipient")
			for _, prepared := range []bool{false, true} {
				pgpNoLeak(t, p, c, prepared, "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)", "Wrong key", anonymous, unrelated)
			}
		})
		t.Run("algorithm_2_partial_secret", func(t *testing.T) {
			rsaWireDecrypt(t, p, c, r, wire2, alg2.secret, true, "RSA encrypt-only")
		})
		t.Run("wider_mpi", func(t *testing.T) {
			for _, prepared := range []bool{false, true} {
				pgpNoLeak(t, p, c, prepared, "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)", "Math operation failed", wideMessage, f.secret)
			}
		})
		t.Run("short_recovered_aes_key", func(t *testing.T) {
			rsaWireDecrypt(t, p, c, r, shortMessage, f.secret, true, "wire key determines AES width")
		})
		t.Run("binary_and_crlf", func(t *testing.T) {
			rsaWireDecrypt(t, p, c, r, binaryData, f.secret, false, "\x00\x80\xff")
			rsaWireDecrypt(t, p, c, r, crlf, f.secret, true, "é\r\nx")
			rsaWireDecrypt(t, p, c, r, crlf, f.secret, true, "é\nx", "", "convert-crlf=1")
			rsaWireDecrypt(t, p, c, r, crlf, f.secret, false, "é\r\nx", "", "convert-crlf=1")
			rsaWireDecrypt(t, p, c, r, invalidUTF8, f.secret, false, "\xff")
			encoded := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22021", Message: `invalid byte sequence for encoding "UTF8": 0xff`}
			const q = "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)"
			for _, prepared := range []bool{false, true} {
				pgpNoLeak(t, p, c, prepared, q, "Not text data", binaryData, f.secret)
				symError(t, p, c, prepared, q, encoded, invalidUTF8, f.secret)
			}
		})
	})
}

func rsaWireEncrypt(t *testing.T, p *fixture.Pair, c *sql.Conn, f rsaFixture, prepared, bytea bool, input []byte, options string) []byte {
	t.Helper()
	fn, first, value := "pgp_pub_encrypt", "text", any(string(input))
	if bytea {
		fn, first, value = "pgp_pub_encrypt_bytea", "bytea", input
	}
	q := "SELECT " + fn + "($1::" + first + ",$2::bytea"
	args := []any{value, f.public}
	if options != "" {
		q += ",$3::text"
		args = append(args, options)
	}
	rows := pgpQuery(t, p, c, prepared, q+")", args...)
	defer rows.Close()
	pgpMetadata(t, rows, fn, "BYTEA", false, false)
	if !rows.Next() {
		t.Fatal("missing RSA ciphertext", rows.Err())
	}
	var packet []byte
	if err := rows.Scan(&packet); err != nil {
		t.Fatal(err)
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("unexpected RSA ciphertext tail", rows.Err())
	}
	return packet
}

// Recover the first AES CFB block of a validated emission, separately from
// ciphertext and session key, to assert fresh data prefix entropy as well.
func rsaWirePrefix(t *testing.T, algo byte, key, rest []byte) []byte {
	t.Helper()
	p, _, err := pgpRFCRead(rest, false)
	if err != nil || p.tag != 18 || len(p.body) < 17 {
		t.Fatal("missing RSA tag 18 entropy witness", err)
	}
	block, err := symBlock(algo, key)
	if err != nil {
		t.Fatal("RSA CFB entropy witness", err)
	}
	prefix := bytes.Clone(p.body[1:17])
	cipher.NewCFBDecrypter(block, make([]byte, 16)).XORKeyStream(prefix, prefix)
	return prefix
}

func TestReferencePgcryptoPGPPublicRSAEncrypt(t *testing.T) {
	f := rsaFixtures(t)
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	arbitrary := []byte{0, 0x80, 0xff}
	for _, tc := range []struct {
		name, options             string
		bytea, noMDC              bool
		input, wire               []byte
		cipher, compression, kind byte
	}{
		{"text_default", "", false, false, []byte("Secret msg"), []byte("Secret msg"), 7, 0, 't'},
		{"bytea_default", "", true, false, arbitrary, arbitrary, 7, 0, 'b'},
		{"zlib_unicode_sess_key_zero", "cipher-algo=aes256,compress-algo=2,unicode-mode=1,convert-crlf=1,sess-key=0,s2k-mode=3,s2k-count=1024,s2k-digest-algo=md5,s2k-cipher-algo=aes192", false, false, []byte("é\nx"), []byte{0xc3, 0xa9, '\r', '\n', 'x'}, 9, 2, 'u'},
		{"zip_binary_no_mdc", "cipher-algo=aes192,compress-algo=1,disable-mdc=1,unicode-mode=1,convert-crlf=1", true, true, arbitrary, arbitrary, 8, 1, 'b'},
		{"all_octets", "cipher-algo=aes256,compress-algo=2,unicode-mode=1,convert-crlf=1", true, false, all, all, 9, 2, 'b'},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, _ *fixture.Recorder, _ bool) {
				inspect := func(t *testing.T, prepared bool) []byte {
					t.Helper()
					packet := rsaWireEncrypt(t, p, c, f, prepared, tc.bytea, tc.input, tc.options)
					d := rsaTestOpen(t, f, packet)
					want := symProfile{cipher: tc.cipher, session: true, compression: tc.compression, noMDC: tc.noMDC}
					if d.profile != want || d.keySize != symKeySize(tc.cipher) || d.filenameLength != 0 || !bytes.Equal(d.formats, []byte{tc.kind}) || !bytes.Equal(d.data, tc.wire) {
						t.Fatalf("RSA emission profile=%+v want=%+v, key size=%d, formats=%v, filename length=%d, payloadEqual=%t", d.profile, want, d.keySize, d.formats, d.filenameLength, bytes.Equal(d.data, tc.wire))
					}
					return packet
				}
				for _, prepared := range []bool{false, true} {
					t.Run(symRouteName(prepared), func(t *testing.T) { inspect(t, prepared) })
				}
				if tc.name == "zlib_unicode_sess_key_zero" {
					t.Run("fresh_session_and_prefix", func(t *testing.T) {
						one, two := inspect(t, true), inspect(t, true)
						a, key1, data1 := rsaTestSession(t, f, one)
						b, key2, data2 := rsaTestSession(t, f, two)
						defer clear(key1)
						defer clear(key2)
						prefix1 := rsaWirePrefix(t, a, key1, data1)
						prefix2 := rsaWirePrefix(t, b, key2, data2)
						if bytes.Equal(one, two) || bytes.Equal(key1, key2) || bytes.Equal(prefix1, prefix2) {
							t.Fatal("repeated RSA encryption reused ciphertext, session key or data prefix")
						}
					})
				}
			})
		})
	}
}

func rsaWireProtectedAnchor(t *testing.T, f rsaFixture) {
	t.Helper()
	_, prefix, clearTail := rsaTestPublicPrefix(t, f.subkey(t, true))
	_, protectedPrefix, tail := rsaTestPublicPrefix(t, rsaTestPacket(t, f.protected, 7))
	const header = 4 + 8 + 1
	const start = header + 16
	if !bytes.Equal(prefix, protectedPrefix) || len(tail) < start+sha1.Size || !bytes.Equal(tail[:4], []byte{254, 7, 3, 8}) || len(clearTail) < 3 || clearTail[0] != 0 {
		t.Fatal("released secret protection header")
	}
	key := symKey(rsaPass, tail[4:12], 3, 8, pgpRFCCount(tail[12]), 16)
	defer clear(key)
	block, err := symBlock(7, key)
	if err != nil {
		t.Fatal("released secret protection cipher", err)
	}
	plain := bytes.Clone(tail[start:])
	defer clear(plain)
	cipher.NewCFBDecrypter(block, tail[header:start]).XORKeyStream(plain, plain)
	secret, trailer := plain[:len(plain)-sha1.Size], plain[len(plain)-sha1.Size:]
	sum := sha1.Sum(secret)
	if !bytes.Equal(secret, clearTail[1:len(clearTail)-2]) || !bytes.Equal(trailer, sum[:]) {
		t.Fatal("released protected key differs from its clear MPI/SHA-1 fixture")
	}
}

func TestReferencePgcryptoPGPPublicRSASecretProtection(t *testing.T) {
	f := rsaFixtures(t)
	rsaWireProtectedAnchor(t, f)
	clearBody := f.subkey(t, true)
	clearExport := pgpRFCFrame(7, rsaTestProtect(t, clearBody, "", 0, 0, 0, 0, false), "old2")
	const authoredPass = "pgp-private-password"
	const conflicting = "cipher-algo=aes256,s2k-mode=0,s2k-digest-algo=md5,s2k-cipher-algo=aes192,compress-algo=2,disable-mdc=1,sess-key=0,ignore-cipher-failure=1"
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, _ bool) {
		t.Run("released", func(t *testing.T) {
			rsaWireDecrypt(t, p, c, r, f.message, f.protected, true, rsaReleasedPlaintext, rsaPass)
			rsaWireDecrypt(t, p, c, r, f.message, f.protected, false, rsaReleasedPlaintext, rsaPass)
			rsaWireDecrypt(t, p, c, r, f.message, f.protected, false, rsaReleasedPlaintext, rsaPass, conflicting)
			rsaWireDecrypt(t, p, c, r, f.message, f.protected, true, nil, nil)
			rsaWireDecrypt(t, p, c, r, f.message, f.protected, false, nil, nil)
		})
		t.Run("authored_clear", func(t *testing.T) {
			rsaWireDecrypt(t, p, c, r, f.message, clearExport, true, rsaReleasedPlaintext)
		})
		for _, tc := range []struct {
			name, pass                string
			usage, algo, mode, digest byte
		}{
			{"usage_254_mode_0_sha256", authoredPass, 254, 7, 0, 8},
			{"usage_255_mode_1_md5", authoredPass, 255, 8, 1, 1},
			{"usage_254_mode_3_sha1", authoredPass, 254, 9, 3, 2},
			{"usage_255_mode_1_ripemd160", authoredPass, 255, 7, 1, 3},
			{"usage_254_mode_0_sha384", authoredPass, 254, 7, 0, 9},
			{"usage_254_mode_3_sha512", authoredPass, 254, 9, 3, 10},
			{"explicit_empty_password", "", 255, 7, 1, 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := rsaTestProtect(t, clearBody, tc.pass, tc.usage, tc.algo, tc.mode, tc.digest, false)
				rsaWireDecrypt(t, p, c, r, f.message, pgpRFCFrame(7, body, ""), true, rsaReleasedPlaintext, tc.pass)
			})
		}
		_, prefix, _ := rsaTestPublicPrefix(t, clearBody)
		withHeader := func(header ...byte) []byte { return pgpRFCFrame(7, append(bytes.Clone(prefix), header...), "") }
		withBadTrailer := func(usage byte) []byte {
			return pgpRFCFrame(7, rsaTestProtect(t, clearBody, authoredPass, usage, 7, 3, 2, true), "")
		}
		// REL_18_6 pgp-pubkey.c process_secret_key, pgp-s2k.c pgp_s2k_read /
		// pgp_s2k_process, and pgp.c pgp_load_digest choose these primaries.
		// The published wrong-password diagnostic also appears in the release's
		// expected/pgp-pubkey-decrypt.out (keytbl.id=7, encdata.id=4, '123').
		for _, tc := range []struct {
			name, primary string
			secret        []byte
			trailing      []any
		}{
			{"released_wrong", "Wrong key or corrupt data", f.protected, []any{"123"}},
			{"released_empty", "Wrong key or corrupt data", f.protected, []any{""}},
			{"released_omitted", "Need password for secret key", f.protected, nil},
			{"clear_bad_checksum", "Corrupt key packet", withBadTrailer(0), nil},
			{"sha1_bad_trailer", "Corrupt key packet", withBadTrailer(254), []any{authoredPass}},
			{"protected_bad_checksum", "Corrupt key packet", withBadTrailer(255), []any{authoredPass}},
			{"bad_usage", "Corrupt key packet", withHeader(253), nil},
			{"bad_s2k_mode", "Bad S2K mode", withHeader(254, 7, 2, 2), []any{authoredPass}},
			{"omitted_before_bad_mode", "Need password for secret key", withHeader(254, 7, 2, 2), nil},
			{"unknown_s2k_cipher_even_if_ignored", "Unsupported cipher algorithm", withHeader(254, 127, 0, 2), []any{authoredPass, "ignore-cipher-failure=1"}},
			{"unknown_s2k_digest", "Wrong key or corrupt data", withHeader(254, 7, 0, 127), []any{authoredPass}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				q := "SELECT pgp_pub_decrypt($1::bytea,$2::bytea"
				if len(tc.trailing) > 0 {
					q += ",$3::text"
				}
				if len(tc.trailing) > 1 {
					q += ",$4::text"
				}
				for _, prepared := range []bool{false, true} {
					pgpNoLeak(t, p, c, prepared, q+")", tc.primary, append([]any{f.message, tc.secret}, tc.trailing...)...)
				}
			})
		}
	})
}

func TestReferencePgcryptoPGPPublicRSALegacySize(t *testing.T) {
	f := rsaTestLegacyFixture(t)
	id := rsaTestKeyID(t, f.subkey(t, false))
	const want = "legacy RSA fixture"
	packet := rsaTestMessage(t, f, id, append([]byte{7}, bytes.Repeat([]byte{0x8f}, 16)...), pgpRFCLiteral(want, "old1", 't'))
	// REL_18_6 pgp-mpi-openssl.c uses BN_mod_exp with no general RSA size
	// floor. This is a valid small historical key and successful plaintext is
	// the SQL contract, not a Go-origin size error.
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, _ bool) {
		rsaWireDecrypt(t, p, c, r, packet, f.secret, true, want)
	})
}

func TestPgcryptoPGPPublicRSALegacyLibraryFloor(t *testing.T) {
	f := rsaTestLegacyFixture(t)
	key := rsaTestPrivate(t, f.subkey(t, true))
	payload := []byte{7, 1, 9, 2, 8, 3, 7, 4, 6, 5, 5, 6, 4, 7, 3, 8, 2}
	payload = binary.BigEndian.AppendUint16(payload, rsaTestChecksum(payload[1:]))
	pkesk := rsaTestPKESK(t, f, rsaTestKeyID(t, f.subkey(t, false)), payload)
	_, mpi, _ := rsaTestMPI(t, rsaTestPacket(t, pkesk, 1)[10:])
	ciphertext := new(big.Int).SetBytes(mpi).FillBytes(make([]byte, key.Size()))
	plain, err := rsa.DecryptPKCS1v15(nil, key, ciphertext)
	const want = "crypto/rsa: 512-bit keys are insecure (see https://go.dev/pkg/crypto/rsa#hdr-Minimum_key_size)"
	if len(plain) != 0 || err == nil || err.Error() != want {
		t.Fatal("Go default RSA private-operation admission did not report the expected legacy-size error", err)
	}
}

func TestReferencePgcryptoPGPPublicRSAEnvelope(t *testing.T) {
	f := rsaFixtures(t)
	id := rsaTestKeyID(t, f.subkey(t, false))
	dataKey := bytes.Repeat([]byte{0x91}, 16)
	const text = "outside payload" // 15 bytes; gives a 64-byte tag-18 body.
	data := rsaTestData(t, dataKey, pgpRFCLiteral(text, "", 't'))
	p, tail, err := pgpRFCRead(data, false)
	if err != nil || len(tail) != 0 || len(p.body) != 64 {
		t.Fatal("independent RSA envelope boundary fixture", err)
	}
	wrap := func(algo byte, key []byte, badChecksum bool) []byte {
		checksum := rsaTestChecksum(key)
		if badChecksum {
			checksum++
		}
		m := binary.BigEndian.AppendUint16(append([]byte{algo}, key...), checksum)
		return rsaTestPKESK(t, f, id, m)
	}
	pk := wrap(7, dataKey, false)
	pkBody := rsaTestPacket(t, pk, 1)
	header := func(version, algorithm byte, wrongID, missingAlgorithm bool) []byte {
		b := bytes.Clone(pkBody[:10])
		b[0], b[9] = version, algorithm
		if wrongID {
			b[8] ^= 1
		}
		if missingAlgorithm {
			b = b[:9]
		}
		return pgpRFCFrame(1, b, "")
	}
	const (
		corrupt = "Wrong key or corrupt data"
		q       = "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)"
	)
	withData := func(keyPacket []byte) []byte { return bytes.Join([][]byte{keyPacket, data}, nil) }
	badVersion := bytes.Clone(p.body)
	badVersion[0] = 2
	cipher10 := wrap(10, dataKey, false)
	partialShort := append([]byte{0xd2, 231}, p.body...) // 128 declared, 64 actual
	partialExact := append([]byte{0xd2, 230}, p.body...) // full 64 requires a next length
	shortDefinite := append([]byte{0xd2, 255, 0, 0, 0, 65}, p.body...)
	binaryData := rsaTestData(t, dataKey, pgpRFCLiteral("\x00\xff", "", 'b'))
	wideMDC := rsaTestDataWithMDC(t, dataKey, pgpRFCLiteral(text, "", 't'), []byte{0xd3, 0xff, 0, 0, 0, 20}, false)
	wideMDCBody := rsaTestPacket(t, wideMDC, 18)
	wideMDCEOF := append([]byte{0xd2, 255, 0, 0, 0, byte(len(wideMDCBody) + 1)}, wideMDCBody...)
	badPrefix := rsaTestDataWithMDC(t, dataKey, pgpRFCLiteral(text, "", 't'), []byte{0xd3, 20}, true)
	contextLiteral := pgpRFCLiteral(text, "context", 't')
	contextCanonical := rsaTestData(t, dataKey, contextLiteral)
	contextWide := rsaTestDataWithMDC(t, dataKey, contextLiteral, []byte{0xd3, 0xff, 0, 0, 0, 20}, false)

	// Independent fixture generated once using OpenSSL 3 CAST_set_key at
	// 80 bits, checked against RFC 2144 Appendix B.1's eb6a711a2c02271b
	// block vector, then ordinary CFB with zero IV and an RFC 4880 SHA1 MDC.
	castKey, err := hex.DecodeString("01234567123456782345")
	if err != nil {
		t.Fatal(err)
	}
	castData, err := hex.DecodeString("d24001e6db756994bdaf4bc60d91c75cec4fa74a23e7d63fc4f7636573be1a6e721f4e54ba35dcf204f74cae8ae39d2b1f59a6fcfa8bf4dedeb3b7831e3076ca405e")
	if err != nil {
		t.Fatal(err)
	}
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, _ bool) {
		for _, tc := range []struct {
			name, want string
			parts      [][]byte
		}{
			{"repeated_session_before_data", text, [][]byte{pk, pk, data}},
			{"session_after_data", text, [][]byte{pk, data, pk}},
			{"authenticated_definite_body_eof", text, [][]byte{pk, shortDefinite}},
			{"authenticated_five_octet_mdc_eof", text, [][]byte{pk, wideMDCEOF}},
			{"authenticated_partial_body_eof", text, [][]byte{pk, partialShort}},
			{"short_cast5", "Short CAST5 session key", [][]byte{wrap(3, castKey, false), castData}},
			{"context_length_canonical_mdc", text, [][]byte{pk, contextCanonical}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rsaWireDecrypt(t, p, c, r, bytes.Join(tc.parts, nil), f.secret, true, tc.want)
			})
		}
		for _, tc := range []struct {
			name, diagnostic string
			packet           []byte
		}{
			{"pkesk_version_before_recipient", corrupt, withData(header(2, 127, true, true))},
			{"recipient_before_missing_algorithm", "Wrong key", withData(header(3, 127, true, true))},
			{"recipient_before_bad_algorithm", "Wrong key", withData(header(3, 127, true, false))},
			{"unrecognized_public_algorithm", "Unknown public-key encryption algorithm", withData(header(3, 127, false, false))},
			{"missing_mpi", corrupt, withData(header(3, 1, false, false))},
			{"session_checksum", "Wrong key", withData(wrap(7, dataKey, true))},
			{"session_length", "Session key too big", withData(wrap(9, bytes.Repeat([]byte{0x42}, 33), false))},
			{"unrecognized_data_cipher", corrupt, withData(wrap(127, dataKey, false))},
			{"unavailable_data_cipher", "Unsupported cipher algorithm", withData(cipher10)},
			{"data_version_before_cipher", corrupt, bytes.Join([][]byte{cipher10, pgpRFCFrame(18, badVersion, "")}, nil)},
			{"initial_skesk_unavailable_cipher", "Unsupported cipher algorithm", withData(pgpRFCFrame(3, []byte{4, 10, 0, 2}, ""))},
			{"initial_skesk_width_before_unavailable_wrap", corrupt, withData(pgpRFCFrame(3, append([]byte{4, 10, 0, 2}, dataKey...), ""))},
			{"initial_skesk_unavailable_wrap", "Unsupported cipher algorithm", withData(pgpRFCFrame(3, append([]byte{4, 10, 0, 2, 7}, dataKey...), ""))},
			{"initial_skesk_mode_before_cipher", "Bad S2K mode", withData(pgpRFCFrame(3, []byte{4, 127, 2, 2}, ""))},
			{"complete_partial_requires_next_length", corrupt, bytes.Join([][]byte{pk, partialExact}, nil)},
			{"incomplete_mdc", corrupt, bytes.Join([][]byte{pk, shortDefinite[:len(shortDefinite)-1]}, nil)},
			{"trailing_session_beats_binary_diagnostic", "Wrong key", bytes.Join([][]byte{pk, binaryData, header(3, 127, true, true)}, nil)},
			{"authenticated_prefix_mismatch", corrupt, bytes.Join([][]byte{pk, badPrefix}, nil)},
			{"trailing_session_beats_prefix_diagnostic", "Wrong key", bytes.Join([][]byte{pk, badPrefix, header(3, 127, true, true)}, nil)},
			{"context_length_wide_mdc", corrupt, bytes.Join([][]byte{pk, contextWide}, nil)},
			{"trailing_unexpected_packet", corrupt, bytes.Join([][]byte{pk, data, pgpRFCFrame(14, f.subkey(t, false), "")}, nil)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, prepared := range []bool{false, true} {
					pgpNoLeak(t, p, c, prepared, q, tc.diagnostic, tc.packet, f.secret)
				}
			})
		}
	})
}
