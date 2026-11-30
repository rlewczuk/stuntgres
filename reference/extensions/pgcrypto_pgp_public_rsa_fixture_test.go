package reference_test

import (
	"bytes"
	"crypto/cipher"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"math/big"
	"os"
	"strings"
	"testing"
)

const (
	rsaKnownID = "FD0206C409B74875"
	rsaPass    = "parool"
)

type rsaFixture struct {
	public, secret, protected, message []byte
}

// Verbatim armor from PostgreSQL REL_18_6, contrib/pgcrypto/sql/pgp-pubkey-decrypt.sql:
// https://github.com/postgres/postgres/blob/REL_18_6/contrib/pgcrypto/sql/pgp-pubkey-decrypt.sql#L337-L492
// keytbl id=6 public (339–368) and clear secret (370–426), id=7 protected
// secret (433–491); encdata id=4 (567–579) is GnuPG 1.4.1 with AES128.
// These released, deliberately public test keys must not be used outside tests.
func rsaFixtures(t *testing.T) rsaFixture {
	t.Helper()
	return rsaFixture{
		public:    rsaTestArmor(t, "public", "PUBLIC KEY BLOCK"),
		secret:    rsaTestArmor(t, "secret", "PRIVATE KEY BLOCK"),
		protected: rsaTestArmor(t, "protected", "PRIVATE KEY BLOCK"),
		message:   rsaTestArmor(t, "message", "MESSAGE"),
	}
}

// Read the published armor independently of the SQL dearmor under test. CRC24
// (RFC 4880 §6) also guards against accidentally altering the copied vectors.
func rsaTestArmor(t *testing.T, name, label string) []byte {
	t.Helper()
	armor, err := os.ReadFile("testdata/pgcrypto_rsa_" + name + ".asc")
	if err != nil {
		t.Fatal(err)
	}
	header, data, ok := strings.Cut(strings.TrimSuffix(string(armor), "\n"), "\n\n")
	if !ok || !strings.HasPrefix(header, "-----BEGIN PGP "+label+"-----\n") {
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

func rsaTestPacket(t *testing.T, wire []byte, tag byte) []byte {
	t.Helper()
	for len(wire) != 0 {
		packet, tail, err := pgpRFCRead(wire, false)
		if err != nil {
			t.Fatal("RSA fixture packet framing", err)
		}
		if packet.tag == tag {
			return packet.body
		}
		wire = tail
	}
	t.Fatal("missing RSA fixture packet", tag)
	return nil
}

func (f rsaFixture) subkey(t *testing.T, secret bool) []byte {
	t.Helper()
	if secret {
		return rsaTestPacket(t, f.secret, 7)
	}
	return rsaTestPacket(t, f.public, 14)
}

func rsaTestMPI(t *testing.T, body []byte) (int, []byte, []byte) {
	t.Helper()
	if len(body) < 2 {
		t.Fatal("short RSA fixture MPI header")
	}
	bits := int(binary.BigEndian.Uint16(body))
	n := (bits + 7) / 8
	if n > len(body)-2 {
		t.Fatal("short RSA fixture MPI body")
	}
	return bits, body[2 : 2+n], body[2+n:]
}

func rsaTestAppendMPI(dst []byte, n *big.Int) []byte {
	return append(binary.BigEndian.AppendUint16(dst, uint16(n.BitLen())), n.Bytes()...)
}

func rsaTestPublicPrefix(t *testing.T, body []byte) (rsa.PublicKey, []byte, []byte) {
	t.Helper()
	if len(body) < 6 || body[0] != 4 || (body[5] != 1 && body[5] != 2) {
		t.Fatal("expected a V4 RSA fixture")
	}
	_, modulus, rest := rsaTestMPI(t, body[6:])
	_, exponent, rest := rsaTestMPI(t, rest)
	n, e := new(big.Int).SetBytes(modulus), new(big.Int).SetBytes(exponent)
	if e.BitLen() > 31 || e.Sign() == 0 || n.Sign() == 0 {
		t.Fatal("invalid public components in RSA fixture")
	}
	return rsa.PublicKey{N: n, E: int(e.Int64())}, body[:len(body)-len(rest)], rest
}

func rsaTestKeyID(t *testing.T, publicPrefix []byte) [8]byte {
	t.Helper()
	if len(publicPrefix) > 65535 {
		t.Fatal("RSA fixture public fingerprint input is too long")
	}
	packet := pgpRFCFrame(6, publicPrefix, "old2")
	sum := sha1.Sum(packet) // old-format public key header is 0x99 || be16(length)
	return [8]byte(sum[12:])
}

func rsaTestChecksum(data []byte) uint16 {
	var sum uint16
	for _, v := range data {
		sum += uint16(v)
	}
	return sum
}

// Interpret the test-only clear private MPI sequence d,p,q,u (RFC 4880 §5.5.3).
// OpenPGP u is p^-1 mod q, not Go's CRT precomputation.
func rsaTestPrivate(t *testing.T, body []byte) *rsa.PrivateKey {
	t.Helper()
	pub, _, rest := rsaTestPublicPrefix(t, body)
	if len(rest) < 3 || rest[0] != 0 {
		t.Fatal("expected a clear RSA fixture")
	}
	encoded := rest[1 : len(rest)-2]
	if binary.BigEndian.Uint16(rest[len(rest)-2:]) != rsaTestChecksum(encoded) {
		t.Fatal("clear RSA fixture checksum")
	}
	_, d, encoded := rsaTestMPI(t, encoded)
	_, p, encoded := rsaTestMPI(t, encoded)
	_, q, encoded := rsaTestMPI(t, encoded)
	_, u, encoded := rsaTestMPI(t, encoded)
	primeP, primeQ := new(big.Int).SetBytes(p), new(big.Int).SetBytes(q)
	inverse := new(big.Int).ModInverse(primeP, primeQ)
	if len(encoded) != 0 || inverse == nil || !bytes.Equal(inverse.Bytes(), u) {
		t.Fatal("clear RSA fixture MPI shape or coefficient")
	}
	return &rsa.PrivateKey{PublicKey: pub, D: new(big.Int).SetBytes(d), Primes: []*big.Int{primeP, primeQ}}
}

// RFC 4880 §§3.7 and 5.5.3. Salt, count and nonzero IV are fixed test data;
// ordinary CFB starts at that IV and has no PGP data-prefix resynchronization.
func rsaTestProtect(t *testing.T, body []byte, pass string, usage, algo, mode, digest byte, badTrailer bool) []byte {
	t.Helper()
	_, prefix, rest := rsaTestPublicPrefix(t, body)
	if len(rest) < 3 || rest[0] != 0 {
		t.Fatal("expected a clear RSA fixture to protect")
	}
	plain := append([]byte(nil), rest[1:len(rest)-2]...)
	switch usage {
	case 0, 255:
		plain = binary.BigEndian.AppendUint16(plain, rsaTestChecksum(plain))
	case 254:
		sum := sha1.Sum(plain)
		plain = append(plain, sum[:]...)
	default:
		t.Fatal("unexpected fixture protection usage")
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
		salt = []byte{0x37, 0x45, 0x43, 0x82, 0x20, 0x91, 0x72, 0xf5}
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
		t.Fatal("secret fixture protection cipher", err)
	}
	iv := make([]byte, block.BlockSize())
	for i := range iv {
		iv[i] = byte(0x93 + 5*i)
	}
	out = append(out, iv...)
	cipher.NewCFBEncrypter(block, iv).XORKeyStream(plain, plain)
	return append(out, plain...)
}

// RFC 4880 §5.1 and RFC 8017 §7.2.1: author deterministic TEST vectors
// with the public exponent, without depending on either backend or the Go
// stdlib's randomized encoder and key-size policy. payload includes its trailer.
func rsaTestPKESK(t *testing.T, f rsaFixture, id [8]byte, payload []byte) []byte {
	t.Helper()
	pub, prefix, rest := rsaTestPublicPrefix(t, f.subkey(t, false))
	psLen := pub.Size() - 3 - len(payload)
	if len(rest) != 0 || psLen < 8 {
		t.Fatal("RSA fixture PKESK parameters")
	}
	encoded := make([]byte, pub.Size())
	defer clear(encoded)
	encoded[1] = 2
	for i := range psLen {
		encoded[2+i] = byte(1 + (i*29+71)%255)
	}
	copy(encoded[3+psLen:], payload)
	m := new(big.Int).SetBytes(encoded)
	m.Exp(m, big.NewInt(int64(pub.E)), pub.N)
	body := append([]byte{3}, id[:]...)
	body = append(body, prefix[5])
	return pgpRFCFrame(1, rsaTestAppendMPI(body, m), "")
}

func rsaTestData(t *testing.T, key, inner []byte) []byte {
	t.Helper()
	return rsaTestDataWithMDC(t, key, inner, []byte{0xd3, 20}, false)
}

func rsaTestDataWithMDC(t *testing.T, key, inner, header []byte, badPrefix bool) []byte {
	t.Helper()
	block, err := symBlock(7, key)
	if err != nil {
		t.Fatal("RSA fixture data cipher", err)
	}
	prefix := []byte{0x41, 0x4e, 0xf3, 0x04, 0x05, 0xee, 0x07, 0x08, 0x69, 0x5a, 0x4b, 0xfc, 0x7d, 0x1e, 0xaf, 0x20, 0xaf, 0x20}
	if badPrefix {
		prefix[len(prefix)-1] ^= 1
	}
	plain := append(prefix, inner...)
	plain = append(plain, header...)
	mdc := sha1.Sum(plain)
	plain = append(plain, mdc[:]...)
	defer clear(plain)
	body := append([]byte{1}, symCFB(block, plain, false, false)...)
	return pgpRFCFrame(18, body, "")
}

func rsaTestMessage(t *testing.T, f rsaFixture, id [8]byte, session, inner []byte) []byte {
	t.Helper()
	if len(session) < 17 {
		t.Fatal("RSA fixture requires at least 16 data-key octets")
	}
	payload := binary.BigEndian.AppendUint16(bytes.Clone(session), rsaTestChecksum(session[1:]))
	defer clear(payload)
	return append(rsaTestPKESK(t, f, id, payload), rsaTestData(t, session[1:17], inner)...)
}

// Independently unwrap an actual SQL emission (or the published GnuPG anchor)
// with stdlib PKCS#1 v1.5 validation, then check the wire algorithm, precise key
// length, checksum over key octets only and the absence of extra PKESK fields.
func rsaTestSession(t *testing.T, f rsaFixture, wire []byte) (byte, []byte, []byte) {
	t.Helper()
	body := f.subkey(t, true)
	_, prefix, _ := rsaTestPublicPrefix(t, body)
	id := rsaTestKeyID(t, prefix)
	pkt, rest, err := pgpRFCRead(wire, false)
	if err != nil || pkt.tag != 1 || len(pkt.body) < 12 || pkt.body[0] != 3 || !bytes.Equal(pkt.body[1:9], id[:]) || pkt.body[9] != prefix[5] {
		t.Fatal("unexpected RSA envelope tag/version/recipient/algorithm", err)
	}
	bits, mpi, extra := rsaTestMPI(t, pkt.body[10:])
	priv := rsaTestPrivate(t, body)
	c := new(big.Int).SetBytes(mpi)
	if bits != c.BitLen() || c.Cmp(priv.N) >= 0 || len(extra) != 0 {
		t.Fatal("unexpected RSA envelope MPI")
	}
	secret, err := rsa.DecryptPKCS1v15(nil, priv, c.FillBytes(make([]byte, priv.Size())))
	if err != nil || len(secret) < 3 {
		t.Fatal("independent RSA PKCS#1 v1.5 unwrap", err)
	}
	defer clear(secret)
	algo, key := secret[0], secret[1:len(secret)-2]
	if size := symKeySizeKnown(algo); size == 0 || len(key) != size || rsaTestChecksum(key) != binary.BigEndian.Uint16(secret[len(secret)-2:]) {
		t.Fatal("unexpected RSA session algorithm/width/checksum")
	}
	return algo, bytes.Clone(key), rest
}

func rsaTestOpen(t *testing.T, f rsaFixture, packet []byte) symDecoded {
	t.Helper()
	algo, key, rest := rsaTestSession(t, f, packet)
	defer clear(key)
	block, err := symBlock(algo, key)
	if err != nil {
		t.Fatal("independent RSA data cipher", err)
	}
	d, err := symDecodeData(rest, block, symDecoded{profile: symProfile{cipher: algo, session: true}, keySize: len(key)})
	if err != nil {
		t.Fatal("independent RSA data packet decode", err)
	}
	return d
}

// Generated once with `openssl genrsa 512` solely for the isolated size-floor
// fixture. The two primes are public fixture data, never runtime key material.
func rsaTestLegacyFixture(t *testing.T) rsaFixture {
	t.Helper()
	prime := func(s string) *big.Int {
		n, ok := new(big.Int).SetString(s, 16)
		if !ok {
			t.Fatal("bad fixed legacy fixture prime")
		}
		return n
	}
	p := prime("e213fff65a53a11fe25dfc1435537912fa283fd5a684a443c317e6760efe729d")
	q := prime("c0f7d2be4d11676e195f636f22c0355421a30103bf593bd7ea3af55effe2b3d1")
	e, one := big.NewInt(65537), big.NewInt(1)
	n := new(big.Int).Mul(p, q)
	phi := new(big.Int).Mul(new(big.Int).Sub(p, one), new(big.Int).Sub(q, one))
	d, u := new(big.Int).ModInverse(e, phi), new(big.Int).ModInverse(p, q)
	if n.BitLen() != 512 || d == nil || u == nil {
		t.Fatal("invalid fixed 512-bit RSA fixture")
	}
	public := rsaTestAppendMPI([]byte{4, 0xd1, 0x39, 0x23, 0x43, 1}, n)
	public = rsaTestAppendMPI(public, e)
	var mpis []byte
	for _, mpi := range []*big.Int{d, p, q, u} {
		mpis = rsaTestAppendMPI(mpis, mpi)
	}
	secret := append(append(bytes.Clone(public), 0), mpis...)
	secret = binary.BigEndian.AppendUint16(secret, rsaTestChecksum(mpis))
	return rsaFixture{public: pgpRFCFrame(14, public, "old1"), secret: pgpRFCFrame(7, secret, "old2")}
}
