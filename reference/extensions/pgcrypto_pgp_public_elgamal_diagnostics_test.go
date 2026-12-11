package reference_test

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func elgNonCanonicalMPI(n *big.Int) []byte {
	b := n.Bytes()
	out := binary.BigEndian.AppendUint16(nil, uint16(8*len(b)+1))
	out = append(out, 0)
	return append(out, b...)
}

func elgBuildSubkey(pMPI, gMPI, yMPI, xMPI []byte, secret bool) []byte {
	body := []byte{4, 0x42, 0xc8, 0x21, 0x4a, 16}
	body = append(body, pMPI...)
	body = append(body, gMPI...)
	body = append(body, yMPI...)
	if !secret {
		return pgpRFCFrame(14, body, "")
	}
	body = append(body, 0)
	body = append(body, xMPI...)
	body = binary.BigEndian.AppendUint16(body, rsaTestChecksum(xMPI))
	return pgpRFCFrame(7, body, "")
}

func TestReferencePgcryptoPGPPublicElGamalDiagnostics(t *testing.T) {
	f := elgFixtures(t)
	rsaF := rsaFixtures(t)
	elgPubBody := f.elg1024.subkey(t, false)
	elgSecBody := f.elg1024.subkey(t, true)
	elgKey := elgTestPrivate(t, elgSecBody)
	elgID := rsaTestKeyID(t, elgPubBody)
	kDet := big.NewInt(0x13579bdf2468ace1)
	dataKey := bytes.Repeat([]byte{0x91}, 16)
	session := append([]byte{7}, dataKey...)
	dataPkt := rsaTestData(t, dataKey, pgpRFCLiteral("diag payload", "", 't'))

	// Subkey selection and key packet error fixtures.
	elgSubPub := pgpRFCFrame(14, elgPubBody, "")
	rsaSubPub := pgpRFCFrame(14, rsaF.subkey(t, false), "")
	dupElg := append(bytes.Clone(elgSubPub), elgSubPub...)
	mixedSubkeys := append(bytes.Clone(rsaSubPub), elgSubPub...)
	twoPrimaries := append(pgpRFCFrame(6, []byte{4}, ""), pgpRFCFrame(6, []byte{4}, "")...)
	unexpectedTag := pgpRFCFrame(11, []byte{'b', 0, 0, 0, 0, 0}, "")
	v3Subkey := bytes.Clone(elgPubBody)
	v3Subkey[0] = 3
	protectedDSA := pgpRFCFrame(7, []byte{4, 0, 0, 0, 1, 17, 0, 4, 11, 0, 3, 5, 0, 2, 2, 0, 3, 4, 254, 7, 0, 2}, "")

	// Too-small p (25 bytes < 16 + 14) with non-canonical g to check precedence.
	smallP := new(big.Int).SetBytes(bytes.Repeat([]byte{0xc5}, 25))
	smallPub := elgBuildSubkey(rsaTestAppendMPI(nil, smallP), elgNonCanonicalMPI(big.NewInt(2)), rsaTestAppendMPI(nil, big.NewInt(3)), nil, false)

	// Non-canonical p, g, y, x keys.
	pCan := rsaTestAppendMPI(nil, elgKey.p)
	gCan := rsaTestAppendMPI(nil, elgKey.g)
	yCan := rsaTestAppendMPI(nil, elgKey.y)
	xCan := rsaTestAppendMPI(nil, elgKey.x)
	pBad := elgNonCanonicalMPI(elgKey.p)
	gBad := elgNonCanonicalMPI(elgKey.g)
	yBad := elgNonCanonicalMPI(elgKey.y)
	xBad := elgNonCanonicalMPI(elgKey.x)

	pubBadP := elgBuildSubkey(pBad, gCan, yCan, nil, false)
	pubBadG := elgBuildSubkey(pCan, gBad, yCan, nil, false)
	pubBadY := elgBuildSubkey(pCan, gCan, yBad, nil, false)
	secBadP := elgBuildSubkey(pBad, gCan, yCan, xCan, true)
	secBadX := elgBuildSubkey(pCan, gCan, yCan, xBad, true)
	secBadGY := elgBuildSubkey(pCan, gBad, yBad, xCan, true)

	// Valid anonymous ElGamal message and RSA anonymous message.
	anonElg := elgTestMessage(t, elgKey, [8]byte{}, session, pgpRFCLiteral("anon ok", "", 't'), kDet)
	anonRSA := rsaTestMessage(t, rsaF, [8]byte{}, session, pgpRFCLiteral("anon rsa", "", 't'))

	// Extract c1, c2 from anonElg to craft boundary PKESK packets.
	basePkt, baseData, err := pgpRFCRead(anonElg, false)
	if err != nil {
		t.Fatal("base anon elg", err)
	}
	_, c1Raw, tail := rsaTestMPI(t, basePkt.body[10:])
	_, c2Raw, _ := rsaTestMPI(t, tail)
	c1Int, c2Int := new(big.Int).SetBytes(c1Raw), new(big.Int).SetBytes(c2Raw)

	makePKESK := func(ver byte, id [8]byte, algo byte, rest []byte) []byte {
		b := append([]byte{ver}, id[:]...)
		b = append(b, algo)
		b = append(b, rest...)
		return append(pgpRFCFrame(1, b, ""), baseData...)
	}
	wrongID := elgID
	wrongID[7] ^= 1

	c1BadMPI := makePKESK(3, [8]byte{}, 16, append(elgNonCanonicalMPI(c1Int), rsaTestAppendMPI(nil, c2Int)...))
	c2BadMPI := makePKESK(3, [8]byte{}, 16, append(rsaTestAppendMPI(nil, c1Int), elgNonCanonicalMPI(c2Int)...))
	c1Zero := makePKESK(3, [8]byte{}, 16, append([]byte{0, 0}, rsaTestAppendMPI(nil, c2Int)...))
	truncC1 := makePKESK(3, elgID, 16, []byte{4, 0, 1, 2})
	truncC2 := makePKESK(3, elgID, 16, append(rsaTestAppendMPI(nil, c1Int), 4, 0, 1))
	trailingAfterC2 := makePKESK(3, elgID, 16, append(append(rsaTestAppendMPI(nil, c1Int), rsaTestAppendMPI(nil, c2Int)...), 0xaa))

	// Bad PKCS#1 v1.5 padding (leading 0x01 instead of 0x02).
	badPadBlock := make([]byte, elgKey.pBytes-1)
	badPadBlock[0] = 1
	for i := 1; i < len(badPadBlock)-20; i++ {
		badPadBlock[i] = 0x55
	}
	copy(badPadBlock[len(badPadBlock)-19:], binary.BigEndian.AppendUint16(bytes.Clone(session), rsaTestChecksum(dataKey)))
	mBadPad := new(big.Int).SetBytes(badPadBlock)
	yk := new(big.Int).Exp(elgKey.y, kDet, elgKey.p)
	c2BadPad := new(big.Int).Mod(new(big.Int).Mul(mBadPad, yk), elgKey.p)
	badPadMsg := makePKESK(3, elgID, 16, append(rsaTestAppendMPI(nil, c1Int), rsaTestAppendMPI(nil, c2BadPad)...))

	badChecksumPayload := binary.BigEndian.AppendUint16(bytes.Clone(session), rsaTestChecksum(dataKey)+1)
	badChecksumMsg := append(elgTestPKESK(t, elgKey, elgID, badChecksumPayload, kDet), dataPkt...)
	oversizedKey := bytes.Repeat([]byte{0x42}, 33)
	oversizedPayload := binary.BigEndian.AppendUint16(append([]byte{9}, oversizedKey...), rsaTestChecksum(oversizedKey))
	oversizedMsg := append(elgTestPKESK(t, elgKey, elgID, oversizedPayload, kDet), dataPkt...)

	// Precedence: wrong nonzero key ID beats bad algo/MPI; bad version beats wrong key ID.
	wrongIDBadAlgo := makePKESK(3, wrongID, 127, []byte{0xff})
	badVerWrongID := makePKESK(2, wrongID, 127, []byte{0xff})

	// Invalid UTF-8 in text literal.
	invalidUTF8 := elgTestMessage(t, elgKey, elgID, session, pgpRFCLiteral("\xff", "old1", 't'), kDet)

	const (
		decrypt        = "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)"
		encrypt        = "SELECT pgp_pub_encrypt($1::text,$2::bytea)"
		encryptOptions = "SELECT pgp_pub_encrypt($1::text,$2::bytea,$3::text)"
		corrupt        = "Wrong key or corrupt data"
	)

	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, _ bool) {
		for _, tc := range []struct {
			name, q, message string
			args             []any
		}{
			{"duplicate_elgamal_subkeys", encrypt, "Several subkeys not supported", []any{"msg", dupElg}},
			{"mixed_rsa_elgamal_subkeys", encrypt, "Several subkeys not supported", []any{"msg", mixedSubkeys}},
			{"second_primary", encrypt, "Several keys given - pgcrypto does not handle keyring", []any{"msg", twoPrimaries}},
			{"decrypt_with_public_key", decrypt, "Cannot decrypt with public key", []any{f.elg1024.msg, f.elg1024.public}},
			{"unexpected_packet_tag", encrypt, "Unexpected packet in key data", []any{"msg", unexpectedTag}},
			{"non_v4_subkey", encrypt, "Only V4 key packets are supported", []any{"msg", pgpRFCFrame(14, v3Subkey, "")}},
			{"protected_dsa_signonly_no_pass", decrypt, "Need password for secret key", []any{f.elg1024.msg, protectedDSA}},
			{"small_p_before_math_and_comp", encryptOptions, "pgcrypto bug", []any{"msg", smallPub, "compress-algo=3"}},
			{"non_canonical_p_encrypt", encrypt, "Math operation failed", []any{"msg", pubBadP}},
			{"non_canonical_g_encrypt", encrypt, "Math operation failed", []any{"msg", pubBadG}},
			{"non_canonical_y_encrypt", encrypt, "Math operation failed", []any{"msg", pubBadY}},
			{"non_canonical_c1_decrypt", decrypt, "Math operation failed", []any{c1BadMPI, f.elg1024.secret}},
			{"non_canonical_c2_decrypt", decrypt, "Math operation failed", []any{c2BadMPI, f.elg1024.secret}},
			{"non_canonical_p_decrypt", decrypt, "Math operation failed", []any{anonElg, secBadP}},
			{"non_canonical_x_decrypt", decrypt, "Math operation failed", []any{anonElg, secBadX}},
			{"non_invertible_c1_zero", decrypt, "Math operation failed", []any{c1Zero, f.elg1024.secret}},
			{"truncated_c1", decrypt, corrupt, []any{truncC1, f.elg1024.secret}},
			{"truncated_c2", decrypt, corrupt, []any{truncC2, f.elg1024.secret}},
			{"trailing_after_c2", decrypt, corrupt, []any{trailingAfterC2, f.elg1024.secret}},
			{"bad_pkcs1_padding", decrypt, "Wrong key", []any{badPadMsg, f.elg1024.secret}},
			{"bad_session_checksum", decrypt, "Wrong key", []any{badChecksumMsg, f.elg1024.secret}},
			{"oversized_session_key", decrypt, "Session key too big", []any{oversizedMsg, f.elg1024.secret}},
			{"cross_algo_rsa_msg_elg_key", decrypt, "Wrong key", []any{anonRSA, f.elg1024.secret}},
			{"cross_algo_elg_msg_rsa_key", decrypt, "Wrong key", []any{anonElg, rsaF.secret}},
			{"wrong_id_beats_bad_algo", decrypt, "Wrong key", []any{wrongIDBadAlgo, f.elg1024.secret}},
			{"bad_version_beats_wrong_id", decrypt, corrupt, []any{badVerWrongID, f.elg1024.secret}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, prepared := range []bool{false, true} {
					pgpNoLeak(t, p, c, prepared, tc.q, tc.message, tc.args...)
				}
			})
		}

		// Non-canonical g and y in secret key are unused during ElGamal decrypt and succeed.
		t.Run("non_canonical_gy_decrypt_succeeds", func(t *testing.T) {
			elgWireDecrypt(t, p, c, r, anonElg, secBadGY, true, "anon ok")
		})

		// Invalid UTF-8 in text literal fails with 22021; bytea succeeds.
		t.Run("invalid_utf8_literal", func(t *testing.T) {
			elgWireDecrypt(t, p, c, r, invalidUTF8, f.elg1024.secret, false, "\xff")
			utf8Diag := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22021", Message: `invalid byte sequence for encoding "UTF8": 0xff`}
			for _, prepared := range []bool{false, true} {
				symError(t, p, c, prepared, decrypt, utf8Diag, invalidUTF8, f.elg1024.secret)
			}
		})

		// Transaction abort and rollback recovery.
		t.Run("tx_abort_recovery", func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, r, s) }
			run(fixture.Exec("BEGIN", 0))
			pgpNoLeak(t, p, c, false, decrypt, "Wrong key", f.elg1024.msg, f.elg2048.secret)
			run(fixture.ImplicitError("SELECT 1", fixture.Diagnostic{Code: "25P02", Message: "current transaction is aborted, commands ignored until end of transaction block"}))
			run(fixture.Exec("ROLLBACK", 0))
			elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.elg1024.secret, true, elgReleasedPlaintext)
		})
	})
}

func TestReferencePgcryptoPGPPublicElGamalNullAndControls(t *testing.T) {
	f := elgFixtures(t)
	pgcryptoCase(t, false, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, r, s) }
		run(fixture.Exec("CREATE SCHEMA pgcrypto_part", 0))
		run(fixture.Exec("CREATE EXTENSION pgcrypto SCHEMA pgcrypto_part", 0))

		// Typed NULL in every argument position of all 10 pgp_pub_* overloads.
		for _, fn := range []struct {
			name, first, result string
			values              []any
			minArity            int
		}{
			{"pgp_pub_encrypt", "text", "BYTEA", []any{"text", f.elg1024.public, ""}, 2},
			{"pgp_pub_encrypt_bytea", "bytea", "BYTEA", []any{[]byte{0, 255}, f.elg1024.public, ""}, 2},
			{"pgp_pub_decrypt", "bytea", "TEXT", []any{f.elg1024.msg, f.elg1024.secret, "", ""}, 2},
			{"pgp_pub_decrypt_bytea", "bytea", "BYTEA", []any{f.elg1024.msg, f.elg1024.secret, "", ""}, 2},
		} {
			for n := fn.minArity; n <= len(fn.values); n++ {
				params := make([]string, n)
				for i, typ := range []string{fn.first, "bytea", "text", "text"}[:n] {
					params[i] = fmt.Sprintf("$%d::%s", i+1, typ)
				}
				q := "SELECT pgcrypto_part." + fn.name + "(" + strings.Join(params, ",") + ")"
				for i := range params {
					args := append([]any(nil), fn.values[:n]...)
					args[i] = nil
					s := fixture.Select(q, []string{fn.name}, []string{fn.result}, [][]any{{nil}}, args...)
					s.CheckMetadata = func(t *testing.T, rows *sql.Rows) { pgpMetadata(t, rows, fn.name, fn.result, false, false) }
					pgpBoth(t, p, c, r, s)
				}
			}
		}
		divErr := fixture.ImplicitError("SELECT pgcrypto_part.pgp_pub_encrypt($1::text,$2::bytea,($3::integer/$4::integer)::text)",
			fixture.Diagnostic{Code: "22012", Message: "division by zero"}, nil, f.elg1024.public, 1, 0)
		divErr.SelectRows = true
		pgpBoth(t, p, c, r, divErr)

		// Controls: table DEFAULT, GENERATED STORED columns, index, view, schema relocation, native Dump/Reset/Restore.
		for _, q := range []string{
			fmt.Sprintf(`CREATE TABLE elg_stored (
				id integer PRIMARY KEY,
				packet bytea DEFAULT pgcrypto_part.pgp_pub_encrypt_bytea('\x0080ff', '\x%x', 'cipher-algo=aes256,compress-algo=2'),
				recipient text GENERATED ALWAYS AS (pgcrypto_part.pgp_key_id(packet)) STORED,
				decoded bytea GENERATED ALWAYS AS (pgcrypto_part.pgp_pub_decrypt_bytea(packet, '\x%x', 'parool')) STORED
			)`, f.elg1024.public, f.protected1024),
			"CREATE INDEX elg_receiver ON elg_stored ((pgcrypto_part.pgp_key_id(packet)))",
			fmt.Sprintf(`CREATE VIEW elg_decoded AS SELECT id, recipient,
				pgcrypto_part.pgp_pub_decrypt_bytea(packet, '\x%x') AS decoded FROM elg_stored`, f.elg1024.secret),
		} {
			run(fixture.Exec(q, 0))
		}
		want := []byte{0, 128, 255}
		readPacket := func(id int64) []byte {
			t.Helper()
			var packet []byte
			if err := c.QueryRowContext(p.Ctx, "SELECT packet FROM elg_stored WHERE id=$1", id).Scan(&packet); err != nil {
				t.Fatal("stored ElGamal packet", id, err)
			}
			return packet
		}
		checkValues := func(id int64) {
			t.Helper()
			pgpBoth(t, p, c, r, fixture.Select("SELECT id, recipient, decoded FROM elg_decoded WHERE id=$1",
				[]string{"id", "recipient", "decoded"}, []string{"INT4", "TEXT", "BYTEA"}, [][]any{{id, elg1024KnownID, string(want)}}, id))
			pgpBoth(t, p, c, r, fixture.Select("SELECT recipient, decoded FROM elg_stored WHERE id=$1",
				[]string{"recipient", "decoded"}, []string{"TEXT", "BYTEA"}, [][]any{{elg1024KnownID, string(want)}}, id))
		}
		run(fixture.Exec("INSERT INTO elg_stored(id) VALUES(1)", 1))
		checkValues(1)
		ciphertext := readPacket(1)
		d := elgTestOpen(t, f.elg1024.secret, ciphertext)
		if !bytes.Equal(d.data, want) || d.profile.cipher != 9 || d.profile.compression != 2 || !bytes.Equal(d.formats, []byte{'b'}) {
			t.Fatal("ElGamal stored default emitted unexpected packet/profile")
		}

		// Relocate extension to public and verify OID/dependency preservation and continued inserts.
		var procBefore int64
		if err := c.QueryRowContext(p.Ctx, "SELECT 'pgcrypto_part.pgp_pub_encrypt_bytea(bytea,bytea,text)'::regprocedure::oid::bigint").Scan(&procBefore); err != nil || procBefore <= 0 {
			t.Fatal("ElGamal proc OID before move", err)
		}
		run(fixture.Exec("ALTER EXTENSION pgcrypto SET SCHEMA public", 0))
		var procAfter int64
		if err := c.QueryRowContext(p.Ctx, "SELECT 'public.pgp_pub_encrypt_bytea(bytea,bytea,text)'::regprocedure::oid::bigint").Scan(&procAfter); err != nil || procAfter != procBefore {
			t.Fatal("relocation changed ElGamal proc OID", procBefore, procAfter, err)
		}
		checkValues(1)
		if !bytes.Equal(readPacket(1), ciphertext) {
			t.Fatal("relocation mutated saved ElGamal ciphertext")
		}
		run(fixture.Exec("INSERT INTO elg_stored(id) VALUES(2)", 1))
		checkValues(2)
		if bytes.Equal(readPacket(2), ciphertext) {
			t.Fatal("relocated ElGamal default reused ciphertext")
		}
		if pg {
			return
		}
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		checkValues(1)
		checkValues(2)
		if !bytes.Equal(readPacket(1), ciphertext) {
			t.Fatal("restore recomputed stored ElGamal ciphertext")
		}
	})
}

func TestReferencePgcryptoPGPPublicElGamalFeatureSmoke(t *testing.T) {
	f := elgFixtures(t)
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		// 1. Released elg1024 message decrypted with password-protected psw-elg1024.
		elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.protected1024, true, elgReleasedPlaintext, elgPass)
		elgWireDecrypt(t, p, c, r, f.elg1024.msg, f.protected1024, false, elgReleasedPlaintext, elgPass)

		// 2. Encrypt with elg2048 (AES256 + ZLIB), independently decode, and verify fresh ephemeral c1.
		payload := []byte{0, 128, 255, 10}
		pkt1 := elgWireEncrypt(t, p, c, f.elg2048.public, true, true, payload, "cipher-algo=aes256,compress-algo=2")
		pkt2 := elgWireEncrypt(t, p, c, f.elg2048.public, true, true, payload, "cipher-algo=aes256,compress-algo=2")
		c1a, _, _, key1, _ := elgTestSession(t, f.elg2048.secret, pkt1)
		c1b, _, _, key2, _ := elgTestSession(t, f.elg2048.secret, pkt2)
		defer clear(key1)
		defer clear(key2)
		if c1a.Cmp(c1b) == 0 {
			t.Fatal("ElGamal smoke encryption reused ephemeral c1")
		}
		decoded := elgTestOpen(t, f.elg2048.secret, pkt1)
		if !bytes.Equal(decoded.data, payload) || decoded.profile.cipher != 9 || decoded.profile.compression != 2 || decoded.profile.noMDC {
			t.Fatal("incorrect independently decoded ElGamal smoke packet")
		}

		// 3. Mismatched key fails with exact 39000 Wrong key.
		pgpNoLeak(t, p, c, false, "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)", "Wrong key", f.elg1024.msg, f.elg2048.secret)

		// 4. Typed NULL returns NULL with TEXT/BYTEA metadata.
		sText := fixture.Select("SELECT pgp_pub_decrypt($1::bytea,$2::bytea)", []string{"pgp_pub_decrypt"}, []string{"TEXT"}, [][]any{{nil}}, nil, f.elg1024.secret)
		sText.CheckMetadata = func(t *testing.T, rows *sql.Rows) { pgpMetadata(t, rows, "pgp_pub_decrypt", "TEXT", false, false) }
		pgpBoth(t, p, c, r, sText)
		sBytea := fixture.Select("SELECT pgp_pub_encrypt_bytea($1::bytea,$2::bytea)", []string{"pgp_pub_encrypt_bytea"}, []string{"BYTEA"}, [][]any{{nil}}, nil, f.elg2048.public)
		sBytea.CheckMetadata = func(t *testing.T, rows *sql.Rows) { pgpMetadata(t, rows, "pgp_pub_encrypt_bytea", "BYTEA", false, false) }
		pgpBoth(t, p, c, r, sBytea)

		// 5. Table DEFAULT + generated columns + native Dump/Reset/Restore.
		fixture.RunStep(t, p.Ctx, c, r, fixture.Exec(fmt.Sprintf(`CREATE TABLE elg_smoke (
			id integer PRIMARY KEY,
			packet bytea DEFAULT pgp_pub_encrypt_bytea('\x0080ff0a', '\x%x', 'cipher-algo=aes256,compress-algo=2'),
			recipient text GENERATED ALWAYS AS (pgp_key_id(packet)) STORED,
			decoded bytea GENERATED ALWAYS AS (pgp_pub_decrypt_bytea(packet, '\x%x')) STORED
		)`, f.elg2048.public, f.elg2048.secret), 0))
		fixture.RunStep(t, p.Ctx, c, r, fixture.Exec("INSERT INTO elg_smoke(id) VALUES(1)", 1))
		var stored []byte
		if err := c.QueryRowContext(p.Ctx, "SELECT packet FROM elg_smoke WHERE id=1").Scan(&stored); err != nil {
			t.Fatal("smoke stored packet", err)
		}
		checkSmoke := fixture.Select("SELECT recipient, decoded FROM elg_smoke WHERE id=1",
			[]string{"recipient", "decoded"}, []string{"TEXT", "BYTEA"}, [][]any{{elg2048KnownID, string(payload)}})
		pgpBoth(t, p, c, r, checkSmoke)
		if pg {
			return
		}
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		pgpBoth(t, p, c, r, checkSmoke)
		pgpBoth(t, p, c, r, fixture.Select("SELECT packet FROM elg_smoke WHERE id=1", []string{"packet"}, []string{"BYTEA"}, [][]any{{string(stored)}}))
	})
}
