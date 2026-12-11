package reference_test

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePgcryptoPGPPublicElGamalVectors(t *testing.T) {
	f := elgFixtures(t)
	rsaF := rsaFixtures(t)
	for _, tc := range []struct {
		name           string
		kp             elgKeyPair
		cipher         byte
		keySize        int
	}{
		{"elg1024", f.elg1024, 7, 16},
		{"elg2048", f.elg2048, 4, 16},
		{"elg4096", f.elg4096, 9, 32},
	} {
		id := rsaTestKeyID(t, tc.kp.subkey(t, false))
		if strings.ToUpper(hex.EncodeToString(id[:])) != tc.kp.id {
			t.Fatal("released ElGamal fingerprint anchor", tc.name)
		}
		d := elgTestOpen(t, tc.kp.secret, tc.kp.msg)
		if string(d.data) != elgReleasedPlaintext || d.profile.cipher != tc.cipher || d.keySize != tc.keySize {
			t.Fatalf("published GnuPG %s message anchor: data=%q cipher=%d keySize=%d", tc.name, d.data, d.profile.cipher, d.keySize)
		}
	}

	elg1024SubPub := f.elg1024.subkey(t, false)
	elg1024SubSec := f.elg1024.subkey(t, true)
	elg1024ID := rsaTestKeyID(t, elg1024SubPub)
	elg1024Key := elgTestPrivate(t, elg1024SubSec)
	session := append([]byte{7}, bytes.Repeat([]byte{0x46}, 16)...)
	kDet := big.NewInt(0x13579bdf2468ace1)

	anonymous := elgTestMessage(t, elg1024Key, [8]byte{}, session, pgpRFCLiteral("anonymous elgamal", "old1", 't'), kDet)
	standaloneSecret := pgpRFCFrame(7, elg1024SubSec, "old2")
	standalonePublic := pgpRFCFrame(14, elg1024SubPub, "old2")

	// Build a PKESK with c1 >= p (specifically c1 + p); ElGamal reduces c1 mod p.
	baseMsg := elgTestMessage(t, elg1024Key, elg1024ID, session, pgpRFCLiteral("c1 ge p", "old1", 't'), kDet)
	basePkt, baseData, err := pgpRFCRead(baseMsg, false)
	if err != nil {
		t.Fatal("c1>=p fixture", err)
	}
	_, c1Raw, tail := rsaTestMPI(t, basePkt.body[10:])
	_, c2Raw, _ := rsaTestMPI(t, tail)
	c1PlusP := new(big.Int).Add(new(big.Int).SetBytes(c1Raw), elg1024Key.p)
	c1GeBody := append(bytes.Clone(basePkt.body[:10]), rsaTestAppendMPI(nil, c1PlusP)...)
	c1GeBody = rsaTestAppendMPI(c1GeBody, new(big.Int).SetBytes(c2Raw))
	c1GeMsg := append(pgpRFCFrame(1, c1GeBody, ""), baseData...)

	// Small 256-bit ElGamal key confirming no 1024-bit floor.
	smallKP, smallKey := elgTestSmallFixture(t)
	smallID := rsaTestKeyID(t, rsaTestPacket(t, smallKP.public, 14))
	smallMsg := elgTestMessage(t, smallKey, smallID, session, pgpRFCLiteral("small elgamal", "old1", 't'), big.NewInt(0x2468ace13579bdf))

	// Authored DSA sign-only secret subkey (tag 7, algo 17, 4 public MPIs + clear secret MPI).
	dsaPub := []byte{4, 0x42, 0xc8, 0x21, 0x48, 17, 0, 4, 11, 0, 3, 5, 0, 2, 2, 0, 3, 4}
	dsaX := rsaTestAppendMPI(nil, big.NewInt(3))
	dsaSecBody := append(append(bytes.Clone(dsaPub), 0), dsaX...)
	dsaSecBody = binary.BigEndian.AppendUint16(dsaSecBody, rsaTestChecksum(dsaX))
	dsaSignOnlySubkey := pgpRFCFrame(7, dsaSecBody, "old2")

	const authoredPass = "pgp-private-password"
	const q = "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)"
	const q3 = "SELECT pgp_pub_decrypt($1::bytea,$2::bytea,$3::text)"
	const q4 = "SELECT pgp_pub_decrypt($1::bytea,$2::bytea,$3::text,$4::text)"

	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, _ bool) {
		t.Run("released_vectors", func(t *testing.T) {
			elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.elg1024.secret, true, elgReleasedPlaintext)
			elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.elg1024.secret, false, elgReleasedPlaintext)
			elgWireDecrypt(t, p, c, r, f.elg2048.msg, f.elg2048.secret, true, elgReleasedPlaintext)
			elgWireDecrypt(t, p, c, r, f.elg2048.msg, f.elg2048.secret, false, elgReleasedPlaintext)
			elgWireDecrypt(t, p, c, r, f.elg2048.msg, f.elg2048.secret, true, elgReleasedPlaintext, "", "ignore-cipher-failure=1")
			elgWireDecrypt(t, p, c, r, f.elg4096.msg, f.elg4096.secret, true, elgReleasedPlaintext)
			elgWireDecrypt(t, p, c, r, f.elg4096.msg, f.elg4096.secret, false, elgReleasedPlaintext)
		})
		t.Run("released_protected", func(t *testing.T) {
			elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.protected1024, true, elgReleasedPlaintext, elgPass)
			elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.protected1024, false, elgReleasedPlaintext, elgPass)
			elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.protected1024, true, elgReleasedPlaintext, elgPass, "cipher-algo=aes256")
			elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.protected1024, false, elgReleasedPlaintext, elgPass, "cipher-algo=aes256")
			for _, prepared := range []bool{false, true} {
				pgpNoLeak(t, p, c, prepared, q, "Need password for secret key", f.elg1024.msg, f.protected1024)
				pgpNoLeak(t, p, c, prepared, q3, "Wrong key or corrupt data", f.elg1024.msg, f.protected1024, "foo")
			}
		})
		t.Run("released_cve_and_negatives", func(t *testing.T) {
			for _, prepared := range []bool{false, true} {
				pgpNoLeak(t, p, c, prepared, q, "Wrong key or corrupt data", f.cve1024, f.elg1024.secret)
				pgpNoLeak(t, p, c, prepared, q4, "Wrong key or corrupt data", f.cve1024, f.elg1024.secret, "", "ignore-cipher-failure=1")
				pgpNoLeak(t, p, c, prepared, q, "Wrong key", f.elg1024.msg, f.elg2048.secret)
				pgpNoLeak(t, p, c, prepared, q, "No encryption key found", f.elg1024.msg, f.signOnlySecret)
				pgpNoLeak(t, p, c, prepared, q, "No encryption key found", f.elg1024.msg, dsaSignOnlySubkey)
			}
		})
		t.Run("authored_vectors", func(t *testing.T) {
			elgWireDecrypt(t, p, c, r, anonymous, f.elg1024.secret, true, "anonymous elgamal")
			for _, prepared := range []bool{false, true} {
				pgpNoLeak(t, p, c, prepared, q, "Wrong key", anonymous, f.elg2048.secret)
				pgpNoLeak(t, p, c, prepared, q, "Wrong key", anonymous, rsaF.secret)
			}
			elgWireDecrypt(t, p, c, r, f.elg1024.msg, standaloneSecret, true, elgReleasedPlaintext)
			roundtrip := elgWireEncrypt(t, p, c, standalonePublic, false, false, []byte("standalone"), "")
			elgWireDecrypt(t, p, c, r, roundtrip, standaloneSecret, true, "standalone")
			elgWireDecrypt(t, p, c, r, c1GeMsg, f.elg1024.secret, true, "c1 ge p")
			elgWireDecrypt(t, p, c, r, smallMsg, smallKP.secret, true, "small elgamal")
			smallEnc := elgWireEncrypt(t, p, c, smallKP.public, true, false, []byte("small256"), "")
			elgWireDecrypt(t, p, c, r, smallEnc, smallKP.secret, true, "small256")
		})
		t.Run("secret_protection", func(t *testing.T) {
			for _, tc := range []struct {
				name, pass                string
				usage, algo, mode, digest byte
			}{
				{"clear_usage_0", "", 0, 0, 0, 0},
				{"usage_254_mode_0_sha256", authoredPass, 254, 7, 0, 8},
				{"usage_255_mode_1_md5", authoredPass, 255, 8, 1, 1},
				{"usage_254_mode_3_sha1", authoredPass, 254, 9, 3, 2},
				{"usage_255_mode_1_ripemd160", authoredPass, 255, 7, 1, 3},
				{"usage_254_mode_0_sha384", authoredPass, 254, 7, 0, 9},
				{"usage_254_mode_3_sha512", authoredPass, 254, 9, 3, 10},
				{"explicit_empty_password", "", 255, 7, 1, 2},
			} {
				t.Run(tc.name, func(t *testing.T) {
					body := elgTestProtect(t, elg1024SubSec, tc.pass, tc.usage, tc.algo, tc.mode, tc.digest, false)
					if tc.usage == 0 {
						elgWireDecrypt(t, p, c, r, f.elg1024.msg, pgpRFCFrame(7, body, ""), true, elgReleasedPlaintext)
					} else {
						elgWireDecrypt(t, p, c, r, f.elg1024.msg, pgpRFCFrame(7, body, ""), true, elgReleasedPlaintext, tc.pass)
					}
				})
			}
			for _, tc := range []struct {
				name  string
				usage byte
				pass  []any
			}{
				{"bad_trailer_usage_0", 0, nil},
				{"bad_trailer_usage_254", 254, []any{authoredPass}},
				{"bad_trailer_usage_255", 255, []any{authoredPass}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					sec := pgpRFCFrame(7, elgTestProtect(t, elg1024SubSec, authoredPass, tc.usage, 7, 3, 2, true), "")
					query := q
					if len(tc.pass) > 0 {
						query = q3
					}
					for _, prepared := range []bool{false, true} {
						pgpNoLeak(t, p, c, prepared, query, "Corrupt key packet", append([]any{f.elg1024.msg, sec}, tc.pass...)...)
					}
				})
			}
		})
	})
}

func TestReferencePgcryptoPGPPublicElGamalEncrypt(t *testing.T) {
	f := elgFixtures(t)
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	arbitrary := []byte{0, 0x80, 0xff}
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, _ bool) {
		for _, kp := range []struct {
			name string
			kp   elgKeyPair
		}{
			{"elg1024", f.elg1024},
			{"elg2048", f.elg2048},
			{"elg4096", f.elg4096},
		} {
			t.Run(kp.name+"_signatures", func(t *testing.T) {
				for _, prepared := range []bool{false, true} {
					p2 := elgWireEncrypt(t, p, c, kp.kp.public, prepared, false, []byte(elgReleasedPlaintext), "")
					d2 := elgTestOpen(t, kp.kp.secret, p2)
					if string(d2.data) != elgReleasedPlaintext || d2.profile.cipher != 7 || !bytes.Equal(d2.formats, []byte{'t'}) {
						t.Fatal("unexpected 2-arg text ElGamal emission", kp.name)
					}
					elgWireDecrypt(t, p, c, r, p2, kp.kp.secret, true, elgReleasedPlaintext)
					elgWireDecrypt(t, p, c, r, p2, kp.kp.secret, false, elgReleasedPlaintext)

					p3 := elgWireEncrypt(t, p, c, kp.kp.public, prepared, false, []byte(elgReleasedPlaintext), "cipher-algo=aes256")
					d3 := elgTestOpen(t, kp.kp.secret, p3)
					if string(d3.data) != elgReleasedPlaintext || d3.profile.cipher != 9 || !bytes.Equal(d3.formats, []byte{'t'}) {
						t.Fatal("unexpected 3-arg text ElGamal emission", kp.name)
					}

					b2 := elgWireEncrypt(t, p, c, kp.kp.public, prepared, true, arbitrary, "")
					db2 := elgTestOpen(t, kp.kp.secret, b2)
					if !bytes.Equal(db2.data, arbitrary) || db2.profile.cipher != 7 || !bytes.Equal(db2.formats, []byte{'b'}) {
						t.Fatal("unexpected 2-arg bytea ElGamal emission", kp.name)
					}
					elgWireDecrypt(t, p, c, r, b2, kp.kp.secret, false, string(arbitrary))
					pgpNoLeak(t, p, c, prepared, "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)", "Not text data", b2, kp.kp.secret)

					b3 := elgWireEncrypt(t, p, c, kp.kp.public, prepared, true, arbitrary, "cipher-algo=aes192")
					db3 := elgTestOpen(t, kp.kp.secret, b3)
					if !bytes.Equal(db3.data, arbitrary) || db3.profile.cipher != 8 || !bytes.Equal(db3.formats, []byte{'b'}) {
						t.Fatal("unexpected 3-arg bytea ElGamal emission", kp.name)
					}
				}
			})
		}

		for _, tc := range []struct {
			name, options             string
			bytea, noMDC              bool
			input, wire               []byte
			cipher, compression, kind byte
		}{
			{"aes128_default", "", false, false, []byte("Secret msg"), []byte("Secret msg"), 7, 0, 't'},
			{"aes192_zip_no_mdc", "cipher-algo=aes192,compress-algo=1,disable-mdc=1", true, true, arbitrary, arbitrary, 8, 1, 'b'},
			{"aes256_zlib_unicode_crlf_sess0", "cipher-algo=aes256,compress-algo=2,unicode-mode=1,convert-crlf=1,sess-key=0", false, false, []byte("é\nx"), []byte{0xc3, 0xa9, '\r', '\n', 'x'}, 9, 2, 'u'},
			{"blowfish_default", "cipher-algo=bf", false, false, []byte("bf payload"), []byte("bf payload"), 4, 0, 't'},
			{"all_256_octets", "cipher-algo=aes256,compress-algo=2", true, false, all, all, 9, 2, 'b'},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, prepared := range []bool{false, true} {
					packet := elgWireEncrypt(t, p, c, f.elg1024.public, prepared, tc.bytea, tc.input, tc.options)
					d := elgTestOpen(t, f.elg1024.secret, packet)
					want := symProfile{cipher: tc.cipher, session: true, compression: tc.compression, noMDC: tc.noMDC}
					if d.profile != want || d.keySize != symKeySize(tc.cipher) || d.filenameLength != 0 || !bytes.Equal(d.formats, []byte{tc.kind}) || !bytes.Equal(d.data, tc.wire) {
						t.Fatalf("ElGamal emission profile=%+v want=%+v, keySize=%d, formats=%v, payloadEqual=%t", d.profile, want, d.keySize, d.formats, bytes.Equal(d.data, tc.wire))
					}
				}
			})
		}

		t.Run("ephemeral_randomness", func(t *testing.T) {
			one := elgWireEncrypt(t, p, c, f.elg1024.public, true, false, []byte("same input"), "cipher-algo=aes256")
			two := elgWireEncrypt(t, p, c, f.elg1024.public, true, false, []byte("same input"), "cipher-algo=aes256")
			c1a, c2a, _, key1, _ := elgTestSession(t, f.elg1024.secret, one)
			c1b, c2b, _, key2, _ := elgTestSession(t, f.elg1024.secret, two)
			defer clear(key1)
			defer clear(key2)
			if c1a.Cmp(c1b) == 0 || c2a.Cmp(c2b) == 0 || bytes.Equal(key1, key2) {
				t.Fatal("repeated ElGamal encryption reused c1, c2, or session key")
			}
		})

		t.Run("encrypt_with_secret_key", func(t *testing.T) {
			for _, prepared := range []bool{false, true} {
				pgpNoLeak(t, p, c, prepared, "SELECT pgp_pub_encrypt($1::text,$2::bytea)", "Refusing to encrypt with secret key", "Secret msg", f.elg1024.secret)
			}
		})
	})
}
