package pgcrypto

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math/big"
	"testing"

	"stuntgres/internal/sqlstate"
)

func pgpElGamalTestBody(t *testing.T) (prefix, secret []byte, p, g, y, x *big.Int) {
	t.Helper()
	// Fixed test-only 256-bit ElGamal key (p = 2^256 - 189, g = 2).
	p, ok := new(big.Int).SetString("ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff43", 16)
	if !ok || p.BitLen() != 256 {
		t.Fatal("invalid fixed ElGamal prime")
	}
	g = big.NewInt(2)
	x, _ = new(big.Int).SetString("123456789abcdef0123456789abcdef0123456789abcdef1", 16)
	y = new(big.Int).Exp(g, x, p)
	prefix = []byte{4, 0x42, 0xc8, 0x21, 0x4a, pgpElGamalEncrypt}
	prefix = pgpKeyTestMPI(prefix, p)
	prefix = pgpKeyTestMPI(prefix, g)
	prefix = pgpKeyTestMPI(prefix, y)
	secret = pgpKeyTestMPI(nil, x)
	return prefix, secret, p, g, y, x
}

func pgpElGamalNonCanonicalMPI(n *big.Int) []byte {
	b := n.Bytes()
	out := binary.BigEndian.AppendUint16(nil, uint16(8*len(b)+1))
	out = append(out, 0)
	return append(out, b...)
}

func pgpElGamalBuildSubkey(pMPI, gMPI, yMPI, xMPI []byte, secret bool) []byte {
	body := []byte{4, 0x42, 0xc8, 0x21, 0x4a, pgpElGamalEncrypt}
	body = append(body, pMPI...)
	body = append(body, gMPI...)
	body = append(body, yMPI...)
	if !secret {
		return pgpKeyTestFrame(14, body)
	}
	body = append(body, 0)
	body = append(body, xMPI...)
	var sum uint16
	for _, b := range xMPI {
		sum += uint16(b)
	}
	body = binary.BigEndian.AppendUint16(body, sum)
	return pgpKeyTestFrame(7, body)
}

func TestPgcryptoPGPPublicElGamalKeyPackets(t *testing.T) {
	ctx := context.Background()
	prefix, secret, p, g, y, x := pgpElGamalTestBody(t)
	dsaPrimary := pgpKeyTestFrame(6, []byte{4, 0, 0, 0, 1, pgpDSASign, 0, 2, 3, 0, 2, 2, 0, 2, 2, 0, 2, 2})
	withPrimary := append(bytes.Clone(dsaPrimary), pgpKeyTestPartial(14, prefix)...)

	pub, err := pgpReadPublicKey(ctx, string(withPrimary), false, "", false)
	if err != nil {
		t.Fatal("DSA primary + ElGamal public subkey", err)
	}
	defer pub.clear()
	if pub.algorithm != pgpElGamalEncrypt || pub.elg == nil || pub.private != nil ||
		pub.elg.p.Cmp(p) != 0 || pub.elg.g.Cmp(g) != 0 || pub.elg.y.Cmp(y) != 0 ||
		pub.elg.pBits != 256 || pub.elg.pBytes != 32 || pub.modulusBytes() != 32 {
		t.Fatal("incorrect ElGamal public components")
	}

	standalone, err := pgpReadPublicKey(ctx, string(pgpKeyTestFrame(14, prefix)), false, "", false)
	if err != nil {
		t.Fatal("standalone ElGamal public subkey", err)
	}
	defer standalone.clear()
	if standalone.id != pub.id {
		t.Fatal("standalone ElGamal key ID mismatch")
	}

	clearBody := pgpKeyTestProtect(t, prefix, secret, "", 0, 0, 0, 0, nil)
	sec, err := pgpReadPublicKey(ctx, string(pgpKeyTestFrame(7, clearBody)), true, "", false)
	if err != nil {
		t.Fatal("clear ElGamal secret subkey", err)
	}
	if sec.elg == nil || sec.elg.x == nil || sec.elg.x.Cmp(x) != 0 || sec.id != pub.id {
		t.Fatal("incorrect ElGamal secret components")
	}
	owned := []*big.Int{sec.elg.p, sec.elg.g, sec.elg.y, sec.elg.x}
	sec.clear()
	for _, n := range owned {
		if n == nil || n.Sign() != 0 {
			t.Fatal("key cleanup did not erase an owned ElGamal integer")
		}
	}
	if sec.elg != nil {
		t.Fatal("key cleanup retained ElGamal key reference")
	}

	for _, tc := range []struct {
		name, password                string
		usage, cipherID, mode, digest byte
	}{
		{"protected_sha1_iterated", "parool", 254, 7, 3, 2},
		{"protected_cksum_salted", "parool", 255, 9, 1, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newHash := sha1.New
			if tc.digest == 8 {
				newHash = sha256.New
			}
			body := pgpKeyTestProtect(t, prefix, secret, tc.password, tc.usage, tc.cipherID, tc.mode, tc.digest, newHash)
			wire := string(append(pgpKeyTestFrame(5, []byte{4}), pgpKeyTestPartial(7, body)...))
			got, err := pgpReadPublicKey(ctx, wire, true, tc.password, true)
			if err != nil {
				t.Fatal("unlock protected ElGamal subkey", err)
			}
			defer got.clear()
			if got.elg == nil || got.elg.x.Cmp(x) != 0 {
				t.Fatal("wrong ElGamal secret exponent after unlock")
			}
			_, err = pgpReadPublicKey(ctx, wire, true, "", false)
			pgpUnitError(t, err, "Need password for secret key")
		})
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := pgpReadPublicKey(canceled, string(withPrimary), false, "", false); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("ElGamal key parse did not stop on cancel", err)
	}
}

func TestPgcryptoPGPPublicElGamalMath(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		pBits, want int
	}{
		{1024, 262},
		{2048, 364},
		{4096, 569},
		{5120, 672},
		{5121, 1260},
		{8192, 1836},
	} {
		if got := pgpElGamalKBits(tc.pBits); got != tc.want {
			t.Fatalf("pgpElGamalKBits(%d) = %d, want %d", tc.pBits, got, tc.want)
		}
	}

	prefix, secret, p, g, y, x := pgpElGamalTestBody(t)
	pubWire := string(pgpKeyTestFrame(14, prefix))
	secWire := string(pgpKeyTestFrame(7, pgpKeyTestProtect(t, prefix, secret, "", 0, 0, 0, 0, nil)))

	// Verify exact k.BitLen() == kBits under both all-zero and all-0xFF entropy.
	kBits := pgpElGamalKBits(p.BitLen()) // 185 bits -> 24 bytes, topBit=0
	kBytes := (kBits + 7) / 8
	for _, tc := range []struct {
		name string
		fill byte
	}{
		{"all_zero_k_entropy", 0x00},
		{"all_ff_k_entropy", 0xff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pubKey, err := pgpReadPublicKey(ctx, pubWire, false, "", false)
			if err != nil {
				t.Fatal(err)
			}
			defer pubKey.clear()
			sessionKey := bytes.Repeat([]byte{0x33}, 16)
			callNum := 0
			body, err := pgpWrapElGamal(ctx, pubKey, pgpAES128, sessionKey, func(dst []byte) error {
				callNum++
				if callNum == 1 {
					for i := range dst {
						dst[i] = 0x55
					}
					return nil
				}
				if len(dst) != kBytes {
					t.Fatalf("k entropy width = %d, want %d", len(dst), kBytes)
				}
				for i := range dst {
					dst[i] = tc.fill
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer clear(body)
			kBuf := bytes.Repeat([]byte{tc.fill}, kBytes)
			topBit := uint((kBits - 1) % 8)
			kBuf[0] &= byte((uint(1) << (topBit + 1)) - 1)
			kBuf[0] |= byte(1 << topBit)
			wantK := new(big.Int).SetBytes(kBuf)
			if wantK.BitLen() != kBits {
				t.Fatalf("expected k.BitLen() = %d, want %d", wantK.BitLen(), kBits)
			}
			wantC1 := new(big.Int).Exp(g, wantK, p)
			c1Bits := int(binary.BigEndian.Uint16(body[10:12]))
			c1Width := (c1Bits + 7) / 8
			gotC1 := new(big.Int).SetBytes(body[12 : 12+c1Width])
			if gotC1.Cmp(wantC1) != 0 {
				t.Fatal("c1 does not match exact k_bits ephemeral exponent")
			}
		})
	}

	// Encrypt/decrypt roundtrip and c1 >= p acceptance on decrypt.
	encCall := PgcryptoPGPInvocation{
		input: "elgamal math", key: pubWire, public: true,
		options: pgpOptions{cipher: pgpAES128},
	}
	wire, err := PgcryptoPGPEncrypt(ctx, encCall, func(dst []byte) error {
		for i := range dst {
			dst[i] = byte(0x21 + i)
		}
		return nil
	})
	if err != nil {
		t.Fatal("encrypt", err)
	}
	got, err := pgpDecrypt(ctx, PgcryptoPGPInvocation{input: wire, key: secWire, public: true})
	if err != nil || got != "elgamal math" {
		t.Fatalf("roundtrip decrypt = (%q, %v)", got, err)
	}

	// Rewrite PKESK c1 -> c1 + p (c1 >= p) and verify decrypt still succeeds.
	pkt, err := pgpOpenPacket(ctx, pgpInput{text: wire}, pgpOuter)
	if err != nil {
		t.Fatal(err)
	}
	pkeskBody := make([]byte, pkt.remaining)
	if err := pkt.readFull(ctx, pkeskBody); err != nil {
		t.Fatal(err)
	}
	c1Bits := int(binary.BigEndian.Uint16(pkeskBody[10:12]))
	c1Width := (c1Bits + 7) / 8
	c1PlusP := new(big.Int).Add(new(big.Int).SetBytes(pkeskBody[12:12+c1Width]), p)
	c2Tail := pkeskBody[12+c1Width:]
	altPKESK := append([]byte(nil), pkeskBody[:10]...)
	altPKESK = pgpKeyTestMPI(altPKESK, c1PlusP)
	altPKESK = append(altPKESK, c2Tail...)
	altWire := string(pgpKeyTestFrame(1, altPKESK)) + wire[len(wire)-pkt.input.len():]
	got, err = pgpDecrypt(ctx, PgcryptoPGPInvocation{input: altWire, key: secWire, public: true})
	if err != nil || got != "elgamal math" {
		t.Fatalf("c1 >= p decrypt = (%q, %v)", got, err)
	}

	// Non-canonical MPI, p == 0, and c1 == 0 math failures.
	pCan := pgpKeyTestMPI(nil, p)
	gCan := pgpKeyTestMPI(nil, g)
	yCan := pgpKeyTestMPI(nil, y)
	xCan := pgpKeyTestMPI(nil, x)
	pBad := pgpElGamalNonCanonicalMPI(p)
	gBad := pgpElGamalNonCanonicalMPI(g)
	yBad := pgpElGamalNonCanonicalMPI(y)
	xBad := pgpElGamalNonCanonicalMPI(x)
	pZero := []byte{0, 0}

	c1BadPKESK := append(bytes.Clone(pkeskBody[:10]), pgpElGamalNonCanonicalMPI(new(big.Int).SetBytes(pkeskBody[12:12+c1Width]))...)
	c1BadPKESK = append(c1BadPKESK, c2Tail...)
	c1ZeroPKESK := append(bytes.Clone(pkeskBody[:10]), 0, 0)
	c1ZeroPKESK = append(c1ZeroPKESK, c2Tail...)
	tailData := wire[len(wire)-pkt.input.len():]

	for _, tc := range []struct {
		name, msg, key string
	}{
		{"non_canonical_c1", string(pgpKeyTestFrame(1, c1BadPKESK)) + tailData, secWire},
		{"c1_zero", string(pgpKeyTestFrame(1, c1ZeroPKESK)) + tailData, secWire},
		{"p_zero_secret", wire, string(pgpElGamalBuildSubkey(pZero, gCan, yCan, xCan, true))},
		{"non_canonical_p_secret", wire, string(pgpElGamalBuildSubkey(pBad, gCan, yCan, xCan, true))},
		{"non_canonical_x_secret", wire, string(pgpElGamalBuildSubkey(pCan, gCan, yCan, xBad, true))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Use anonymous key ID so key-ID check does not preempt math check on modified keys.
			raw := []byte(tc.msg)
			if tc.name == "p_zero_secret" || tc.name == "non_canonical_p_secret" {
				anon := bytes.Clone(pkeskBody)
				clear(anon[1:9])
				raw = append(pgpKeyTestFrame(1, anon), tailData...)
			}
			_, err := pgpDecrypt(ctx, PgcryptoPGPInvocation{input: string(raw), key: tc.key, public: true})
			pgpUnitError(t, err, "Math operation failed")
		})
	}

	// Non-canonical g and y in secret key still decrypt cleanly.
	anonPKESK := bytes.Clone(pkeskBody)
	clear(anonPKESK[1:9])
	anonWire := string(pgpKeyTestFrame(1, anonPKESK)) + tailData
	got, err = pgpDecrypt(ctx, PgcryptoPGPInvocation{
		input:  anonWire,
		key:    string(pgpElGamalBuildSubkey(pCan, gBad, yBad, xCan, true)),
		public: true,
	})
	if err != nil || got != "elgamal math" {
		t.Fatalf("non-canonical g/y decrypt = (%q, %v)", got, err)
	}
}

func TestPgcryptoPGPPublicElGamalEntropy(t *testing.T) {
	prefix, _, p, g, y, _ := pgpElGamalTestBody(t)
	pubWire := string(pgpKeyTestFrame(14, prefix))
	call := PgcryptoPGPInvocation{
		input: "entropy", key: pubWire, public: true,
		options: pgpOptions{cipher: pgpAES128},
	}
	const paddingSize = 10 // 32-byte p -> 31-byte block - 2 framing - 19 AES128 session.
	const kBytes = 24      // 256-bit p -> k_bits = 185 -> 24 bytes.

	for _, outcome := range []string{"success", "late_failure", "late_cancel"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var borrowed [6][]byte
			calls := 0
			wire, err := PgcryptoPGPEncrypt(ctx, call, func(dst []byte) error {
				wantLens := [...]int{32, paddingSize, 1, 1, 1, kBytes}
				if calls >= len(borrowed) || len(dst) != wantLens[calls] {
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
					dst[0] = 0 // Retry slot 0, then visit final zero.
				case 4:
					dst[0] = 0x71
				case 5:
					dst[0] = 0x72
				case 6:
					for i := range dst {
						dst[i] = 0xab
					}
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
				t.Fatalf("entropy did not reach ephemeral k: %d requests", calls)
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
				if err != nil {
					t.Fatal("unexpected encrypt error", err)
				}
				pkt, err := pgpOpenPacket(ctx, pgpInput{text: wire}, pgpOuter)
				if err != nil || pkt.tag != pgpPKESK {
					t.Fatal("missing emitted ElGamal PKESK", err)
				}
				body := make([]byte, pkt.remaining)
				if err := pkt.readFull(ctx, body); err != nil {
					t.Fatal(err)
				}
				c1Bits := int(binary.BigEndian.Uint16(body[10:12]))
				c1Width := (c1Bits + 7) / 8
				c2Off := 12 + c1Width
				c2Bits := int(binary.BigEndian.Uint16(body[c2Off : c2Off+2]))
				c2Width := (c2Bits + 7) / 8
				gotC1 := new(big.Int).SetBytes(body[12 : 12+c1Width])
				gotC2 := new(big.Int).SetBytes(body[c2Off+2 : c2Off+2+c2Width])

				kBuf := bytes.Repeat([]byte{0xab}, kBytes)
				kBuf[0] = 0x01 // 185-bit k: topBit=0 -> mask 0x01 | 0x01.
				wantK := new(big.Int).SetBytes(kBuf)
				wantC1 := new(big.Int).Exp(g, wantK, p)

				session := append([]byte{0, byte(pgpAES128)}, bytes.Repeat([]byte{0xa1}, 16)...)
				session = binary.BigEndian.AppendUint16(session, 16*0xa1)
				encoded := append([]byte{2, 0x71}, bytes.Repeat([]byte{0x6d}, paddingSize-2)...)
				encoded = append(append(encoded, 0x72), session...)
				wantM := new(big.Int).SetBytes(encoded)
				wantYK := new(big.Int).Exp(y, wantK, p)
				wantC2 := new(big.Int).Mod(new(big.Int).Mul(wantM, wantYK), p)

				if gotC1.Cmp(wantC1) != 0 || gotC2.Cmp(wantC2) != 0 {
					t.Fatal("emitted ElGamal c1/c2 did not match injected padding and ephemeral k")
				}
			}
		})
	}

	// Zero entropy consumed on invalid key, too-small key, or unsupported options.
	pCan := pgpKeyTestMPI(nil, p)
	gCan := pgpKeyTestMPI(nil, g)
	yCan := pgpKeyTestMPI(nil, y)
	for _, tc := range []struct {
		name, primary string
		call          PgcryptoPGPInvocation
	}{
		{
			"non_canonical_p", "Math operation failed",
			PgcryptoPGPInvocation{input: "x", key: string(pgpElGamalBuildSubkey(pgpElGamalNonCanonicalMPI(p), gCan, yCan, nil, false)), public: true, options: pgpOptions{cipher: pgpAES128}},
		},
		{
			"non_canonical_g", "Math operation failed",
			PgcryptoPGPInvocation{input: "x", key: string(pgpElGamalBuildSubkey(pCan, pgpElGamalNonCanonicalMPI(g), yCan, nil, false)), public: true, options: pgpOptions{cipher: pgpAES128}},
		},
		{
			"non_canonical_y", "Math operation failed",
			PgcryptoPGPInvocation{input: "x", key: string(pgpElGamalBuildSubkey(pCan, gCan, pgpElGamalNonCanonicalMPI(y), nil, false)), public: true, options: pgpOptions{cipher: pgpAES128}},
		},
		{
			"too_small_p_for_aes256", "pgcrypto bug",
			PgcryptoPGPInvocation{input: "x", key: pubWire, public: true, options: pgpOptions{cipher: 9}},
		},
		{
			"unsupported_compression", "Unsupported compression algorithm",
			PgcryptoPGPInvocation{input: "x", key: pubWire, public: true, options: pgpOptions{cipher: pgpAES128, compression: 3, level: 6}},
		},
	} {
		t.Run("zero_entropy_"+tc.name, func(t *testing.T) {
			called := 0
			_, err := PgcryptoPGPEncrypt(context.Background(), tc.call, func(dst []byte) error {
				called++
				return nil
			})
			pgpUnitError(t, err, tc.primary)
			if called != 0 {
				t.Fatalf("consumed entropy %d times on rejected call", called)
			}
		})
	}
}
