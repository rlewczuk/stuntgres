package reference_test

import (
	"bytes"
	"crypto/cipher"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"os"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	elg1024KnownID       = "D936CF64BB73F466"
	elg2048KnownID       = "2C226E1FFE5CC7D4"
	elg4096KnownID       = "B68504FD128E1FF9"
	elgPass              = "parool"
	elgReleasedPlaintext = "Secret msg"
)

type elgKeyPair struct {
	id                    string
	public, secret, msg   []byte
}

type elgFixture struct {
	elg1024, elg2048, elg4096 elgKeyPair
	protected1024             []byte
	cve1024                   []byte
	signOnlySecret            []byte
}

// Verbatim armor from PostgreSQL REL_18_6, contrib/pgcrypto/sql/pgp-pubkey-decrypt.sql:
// keytbl id=1 (elg1024), id=2 (elg2048), id=3 (elg4096), id=4 (sign-only), id=5 (psw-elg1024);
// encdata id=1 (elg1024/aes128), id=2 (elg2048/blowfish), id=3 (elg4096/aes256), id=6 (CVE-2026-14663).
// These released, deliberately public test keys must not be used outside tests.
func elgFixtures(t *testing.T) elgFixture {
	t.Helper()
	return elgFixture{
		elg1024: elgKeyPair{
			id:     elg1024KnownID,
			public: elgTestArmor(t, "elg1024_public", "PUBLIC KEY BLOCK"),
			secret: elgTestArmor(t, "elg1024_secret", "PRIVATE KEY BLOCK"),
			msg:    elgTestArmor(t, "elg1024_message", "MESSAGE"),
		},
		elg2048: elgKeyPair{
			id:     elg2048KnownID,
			public: elgTestArmor(t, "elg2048_public", "PUBLIC KEY BLOCK"),
			secret: elgTestArmor(t, "elg2048_secret", "PRIVATE KEY BLOCK"),
			msg:    elgTestArmor(t, "elg2048_message", "MESSAGE"),
		},
		elg4096: elgKeyPair{
			id:     elg4096KnownID,
			public: elgTestArmor(t, "elg4096_public", "PUBLIC KEY BLOCK"),
			secret: elgTestArmor(t, "elg4096_secret", "PRIVATE KEY BLOCK"),
			msg:    elgTestArmor(t, "elg4096_message", "MESSAGE"),
		},
		protected1024:  elgTestArmor(t, "elg1024_protected", "PRIVATE KEY BLOCK"),
		cve1024:        elgTestArmor(t, "elg1024_cve", "MESSAGE"),
		signOnlySecret: elgTestArmor(t, "dsa_signonly_secret", "PRIVATE KEY BLOCK"),
	}
}

// Read the published armor independently of SQL dearmor, verifying RFC 4880 §6 CRC24.
func elgTestArmor(t *testing.T, name, label string) []byte {
	t.Helper()
	armor, err := os.ReadFile("testdata/pgcrypto_" + name + ".asc")
	if err != nil {
		t.Fatal(err)
	}
	header, data, ok := strings.Cut(strings.TrimSuffix(string(armor), "\n"), "\n\n")
	begin := "-----BEGIN PGP " + label + "-----"
	if !ok || (header != begin && !strings.HasPrefix(header, begin+"\n")) {
		t.Fatal("released armor header", name)
	}
	data, ok = strings.CutSuffix(data, "\n-----END PGP "+label+"-----")
	if !ok {
		t.Fatal("released armor footer", name)
	}
	text, sum, ok := strings.Cut(data, "\n=")
	if !ok {
		t.Fatal("released armor checksum is missing", name)
	}
	packet, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		t.Fatal("released armor body", name, err)
	}
	crc, err := base64.StdEncoding.DecodeString(sum)
	if err != nil || len(crc) != 3 {
		t.Fatal("released armor checksum encoding", name)
	}
	want := uint32(0xb704ce)
	for _, octet := range packet {
		want ^= uint32(octet) << 16
		for range 8 {
			want <<= 1
			if want&0x1000000 != 0 {
				want ^= 0x1864cfb
			}
		}
	}
	if want != uint32(crc[0])<<16|uint32(crc[1])<<8|uint32(crc[2]) {
		t.Fatal("released armor CRC24 does not match", name)
	}
	return packet
}

type elgTestKey struct {
	p, g, y, x *big.Int
	pBytes     int
}

func (kp elgKeyPair) subkey(t *testing.T, secret bool) []byte {
	t.Helper()
	if secret {
		return rsaTestPacket(t, kp.secret, 7)
	}
	return rsaTestPacket(t, kp.public, 14)
}

func elgTestPublicPrefix(t *testing.T, body []byte) (elgTestKey, []byte, []byte) {
	t.Helper()
	if len(body) < 6 || body[0] != 4 || body[5] != 16 {
		t.Fatal("expected a V4 ElGamal fixture")
	}
	pBits, pRaw, rest := rsaTestMPI(t, body[6:])
	_, gRaw, rest := rsaTestMPI(t, rest)
	_, yRaw, rest := rsaTestMPI(t, rest)
	p, g, y := new(big.Int).SetBytes(pRaw), new(big.Int).SetBytes(gRaw), new(big.Int).SetBytes(yRaw)
	if p.Sign() == 0 || g.Sign() == 0 || y.Sign() == 0 {
		t.Fatal("invalid public components in ElGamal fixture")
	}
	return elgTestKey{p: p, g: g, y: y, pBytes: (pBits + 7) / 8}, body[:len(body)-len(rest)], rest
}

func elgTestPrivate(t *testing.T, body []byte) elgTestKey {
	t.Helper()
	key, _, rest := elgTestPublicPrefix(t, body)
	if len(rest) < 3 || rest[0] != 0 {
		t.Fatal("expected a clear ElGamal fixture")
	}
	encoded := rest[1 : len(rest)-2]
	if binary.BigEndian.Uint16(rest[len(rest)-2:]) != rsaTestChecksum(encoded) {
		t.Fatal("clear ElGamal fixture checksum")
	}
	_, xRaw, encoded := rsaTestMPI(t, encoded)
	if len(encoded) != 0 {
		t.Fatal("clear ElGamal fixture trailing bytes")
	}
	key.x = new(big.Int).SetBytes(xRaw)
	if check := new(big.Int).Exp(key.g, key.x, key.p); check.Cmp(key.y) != 0 {
		t.Fatal("clear ElGamal fixture g^x != y mod p")
	}
	return key
}

// RFC 4880 §§3.7 and 5.5.3. Fixed salt, count and IV are test-only fixture data.
func elgTestProtect(t *testing.T, body []byte, pass string, usage, algo, mode, digest byte, badTrailer bool) []byte {
	t.Helper()
	_, prefix, rest := elgTestPublicPrefix(t, body)
	if len(rest) < 3 || rest[0] != 0 {
		t.Fatal("expected a clear ElGamal fixture to protect")
	}
	plain := append([]byte(nil), rest[1:len(rest)-2]...)
	switch usage {
	case 0, 255:
		plain = binary.BigEndian.AppendUint16(plain, rsaTestChecksum(plain))
	case 254:
		sum := sha1.Sum(plain)
		plain = append(plain, sum[:]...)
	default:
		t.Fatal("unexpected ElGamal protection usage")
	}
	defer clear(plain)
	if badTrailer {
		plain[len(plain)-1] ^= 1
	}
	out := append(bytes.Clone(prefix), usage)
	if usage == 0 {
		return append(out, plain...)
	}
	out = append(out, algo, mode, digest)
	var salt []byte
	if mode != 0 {
		salt = []byte{0x51, 0x29, 0x8a, 0xc3, 0x17, 0x64, 0xde, 0x0b}
		out = append(out, salt...)
	}
	const count = 0x18
	if mode == 3 {
		out = append(out, count)
	}
	key := symKey(pass, salt, mode, digest, pgpRFCCount(count), symKeySize(algo))
	defer clear(key)
	block, err := symBlock(algo, key)
	if err != nil {
		t.Fatal("ElGamal secret protection cipher", err)
	}
	iv := make([]byte, block.BlockSize())
	for i := range iv {
		iv[i] = byte(0xa1 + 7*i)
	}
	out = append(out, iv...)
	cipher.NewCFBEncrypter(block, iv).XORKeyStream(plain, plain)
	return append(out, plain...)
}

// RFC 4880 §5.1: deterministic test-only ElGamal PKESK builder with caller-supplied k.
func elgTestPKESK(t *testing.T, key elgTestKey, id [8]byte, payload []byte, k *big.Int) []byte {
	t.Helper()
	fullBytes := key.pBytes - 1
	psLen := fullBytes - 2 - len(payload)
	if psLen < 8 || k == nil || k.Sign() <= 0 {
		t.Fatal("ElGamal fixture PKESK parameters")
	}
	encoded := make([]byte, fullBytes)
	defer clear(encoded)
	encoded[0] = 2
	for i := range psLen {
		encoded[1+i] = byte(1 + (i*29+71)%255)
	}
	copy(encoded[2+psLen:], payload)
	m := new(big.Int).SetBytes(encoded)
	c1 := new(big.Int).Exp(key.g, k, key.p)
	yk := new(big.Int).Exp(key.y, k, key.p)
	c2 := new(big.Int).Mod(new(big.Int).Mul(m, yk), key.p)
	body := append([]byte{3}, id[:]...)
	body = append(body, 16)
	body = rsaTestAppendMPI(body, c1)
	body = rsaTestAppendMPI(body, c2)
	return pgpRFCFrame(1, body, "")
}

func elgTestMessage(t *testing.T, key elgTestKey, id [8]byte, session, inner []byte, k *big.Int) []byte {
	t.Helper()
	if len(session) < 17 {
		t.Fatal("ElGamal fixture requires at least 16 data-key octets")
	}
	payload := binary.BigEndian.AppendUint16(bytes.Clone(session), rsaTestChecksum(session[1:]))
	defer clear(payload)
	return append(elgTestPKESK(t, key, id, payload, k), rsaTestData(t, session[1:17], inner)...)
}

// Independently unwrap an ElGamal PKESK using stdlib math/big, verifying recipient ID,
// algorithm 16, canonical c1/c2 MPIs, PKCS#1 v1.5 padding, cipher ID, key length, and checksum.
func elgTestSession(t *testing.T, secret, wire []byte) (*big.Int, *big.Int, byte, []byte, []byte) {
	t.Helper()
	body := rsaTestPacket(t, secret, 7)
	_, prefix, _ := elgTestPublicPrefix(t, body)
	id := rsaTestKeyID(t, prefix)
	priv := elgTestPrivate(t, body)
	pkt, rest, err := pgpRFCRead(wire, false)
	if err != nil || pkt.tag != 1 || len(pkt.body) < 12 || pkt.body[0] != 3 || !bytes.Equal(pkt.body[1:9], id[:]) || pkt.body[9] != 16 {
		t.Fatal("unexpected ElGamal envelope tag/version/recipient/algorithm", err)
	}
	c1Bits, c1Raw, tail := rsaTestMPI(t, pkt.body[10:])
	c2Bits, c2Raw, extra := rsaTestMPI(t, tail)
	c1, c2 := new(big.Int).SetBytes(c1Raw), new(big.Int).SetBytes(c2Raw)
	if c1Bits != c1.BitLen() || c2Bits != c2.BitLen() || len(extra) != 0 {
		t.Fatal("unexpected ElGamal envelope MPI framing")
	}
	if c1.Sign() <= 0 || c1.Cmp(priv.p) >= 0 || c2.Sign() <= 0 || c2.Cmp(priv.p) >= 0 {
		t.Fatal("unexpected ElGamal c1/c2 range")
	}
	c1x := new(big.Int).Exp(c1, priv.x, priv.p)
	inv := new(big.Int).ModInverse(c1x, priv.p)
	if inv == nil {
		t.Fatal("independent ElGamal inverse failed")
	}
	m := new(big.Int).Mod(new(big.Int).Mul(c2, inv), priv.p)
	plain := m.Bytes()
	defer clear(plain)
	if len(plain) < 10 || plain[0] != 2 {
		t.Fatal("independent ElGamal PKCS#1 v1.5 header")
	}
	sep := bytes.IndexByte(plain[1:], 0)
	if sep < 8 {
		t.Fatal("independent ElGamal PKCS#1 v1.5 separator", sep)
	}
	msg := plain[2+sep:]
	if len(msg) < 3 {
		t.Fatal("independent ElGamal short session payload")
	}
	algo, key := msg[0], msg[1:len(msg)-2]
	if size := symKeySizeKnown(algo); size == 0 || len(key) != size || rsaTestChecksum(key) != binary.BigEndian.Uint16(msg[len(msg)-2:]) {
		t.Fatal("unexpected ElGamal session algorithm/width/checksum")
	}
	return c1, c2, algo, bytes.Clone(key), rest
}

func elgTestOpen(t *testing.T, secret, packet []byte) symDecoded {
	t.Helper()
	_, _, algo, key, rest := elgTestSession(t, secret, packet)
	defer clear(key)
	block, err := symBlock(algo, key)
	if err != nil {
		t.Fatal("independent ElGamal data cipher", err)
	}
	d, err := symDecodeData(rest, block, symDecoded{profile: symProfile{cipher: algo, session: true}, keySize: len(key)})
	if err != nil {
		t.Fatal("independent ElGamal data packet decode", err)
	}
	return d
}

// Fixed 256-bit ElGamal key (p = 2^256 - 189, g = 2) confirming PG 18 has no 1024-bit floor.
func elgTestSmallFixture(t *testing.T) (elgKeyPair, elgTestKey) {
	t.Helper()
	p, ok := new(big.Int).SetString("ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff43", 16)
	if !ok || p.BitLen() != 256 || !p.ProbablyPrime(20) {
		t.Fatal("invalid 256-bit ElGamal fixture prime")
	}
	g := big.NewInt(2)
	x, _ := new(big.Int).SetString("123456789abcdef0123456789abcdef0123456789abcdef1", 16)
	y := new(big.Int).Exp(g, x, p)
	pub := []byte{4, 0x42, 0xc8, 0x21, 0x4a, 16}
	pub = rsaTestAppendMPI(pub, p)
	pub = rsaTestAppendMPI(pub, g)
	pub = rsaTestAppendMPI(pub, y)
	mpis := rsaTestAppendMPI(nil, x)
	sec := append(append(bytes.Clone(pub), 0), mpis...)
	sec = binary.BigEndian.AppendUint16(sec, rsaTestChecksum(mpis))
	id := rsaTestKeyID(t, pub)
	kp := elgKeyPair{
		id:     strings.ToUpper(hex.EncodeToString(id[:])),
		public: pgpRFCFrame(14, pub, "old2"),
		secret: pgpRFCFrame(7, sec, "old2"),
	}
	return kp, elgTestKey{p: p, g: g, y: y, x: x, pBytes: 32}
}

func elgWireDecrypt(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, packet, secret []byte, text bool, want any, trailing ...any) {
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

func elgWireEncrypt(t *testing.T, p *fixture.Pair, c *sql.Conn, pub []byte, prepared, bytea bool, input []byte, options string) []byte {
	t.Helper()
	fn, first, value := "pgp_pub_encrypt", "text", any(string(input))
	if bytea {
		fn, first, value = "pgp_pub_encrypt_bytea", "bytea", input
	}
	q := "SELECT " + fn + "($1::" + first + ",$2::bytea"
	args := []any{value, pub}
	if options != "" {
		q += ",$3::text"
		args = append(args, options)
	}
	rows := pgpQuery(t, p, c, prepared, q+")", args...)
	defer rows.Close()
	pgpMetadata(t, rows, fn, "BYTEA", false, false)
	if !rows.Next() {
		t.Fatal("missing ElGamal ciphertext", rows.Err())
	}
	var packet []byte
	if err := rows.Scan(&packet); err != nil {
		t.Fatal(err)
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("unexpected ElGamal ciphertext tail", rows.Err())
	}
	return packet
}
