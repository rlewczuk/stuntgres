package reference_test

import (
	"bytes"
	"crypto/cipher"
	"crypto/des"
	"crypto/md5"
	"crypto/sha1"
	"hash"
	"testing"

	"golang.org/x/crypto/blowfish"
	"golang.org/x/crypto/cast5"
)

// RFC 4880 §§3.7.1, 4.2, 5.3, 5.9, 5.13–14 and 13.9. These witnesses use
// only small definite-length packets, simple/salted S2K and MDC-protected data.
// Nothing in this codec calls pgcrypto or selects a provider by the SKESK alone.
func legacyPGPTake(t *testing.T, packet []byte, wantTag byte) (body, rest []byte) {
	t.Helper()
	if len(packet) < 2 {
		t.Fatal("short OpenPGP packet")
	}
	switch packet[0] & 0xc0 {
	case 0x80:
		if packet[0] != 0x80|wantTag<<2 {
			t.Fatalf("old packet header 0x%02x, want tag %d with one-octet length", packet[0], wantTag)
		}
	case 0xc0:
		if packet[0] != 0xc0|wantTag || packet[1] >= 192 {
			t.Fatalf("new packet header %x, want tag %d with one-octet length", packet[:2], wantTag)
		}
	default:
		t.Fatal("missing OpenPGP packet header")
	}
	end := 2 + int(packet[1])
	if end > len(packet) {
		t.Fatal("truncated OpenPGP packet body")
	}
	return packet[2:end], packet[end:]
}

func legacyPGPKey(password string, salt []byte, digest byte, size int) []byte {
	var h hash.Hash = sha1.New()
	if digest == 1 {
		h = md5.New()
	}
	var material [2 * sha1.Size]byte
	var zeros [2]byte
	key := material[:0]
	for stream := 0; len(key) < size; stream++ {
		h.Reset()
		h.Write(zeros[:stream])
		h.Write(salt)
		h.Write([]byte(password))
		key = h.Sum(key)
	}
	return key[:size]
}

func legacyPGPBlock(t *testing.T, id byte, key []byte) cipher.Block {
	t.Helper()
	var block cipher.Block
	var err error
	switch id {
	case 2:
		block, err = des.NewTripleDESCipher(key[:24])
	case 3:
		block, err = cast5.NewCipher(key[:16])
	case 4:
		block, err = blowfish.NewCipher(key) // Mixed direct-key BF uses all 32 bytes.
	default:
		t.Fatalf("unexpected legacy fixture cipher %d", id)
	}
	if err != nil {
		t.Fatal(err)
	}
	return block
}

type legacyPGPS2K struct{ cipher, mode, digest byte }

func legacyPGPDecode(t *testing.T, packet []byte, password string, s2k legacyPGPS2K, dataID, format byte, want string) {
	t.Helper()
	header, rest := legacyPGPTake(t, packet, 3)
	size := 4
	if s2k.mode == 1 {
		size += 8
	}
	if len(header) != size || !bytes.Equal(header[:4], []byte{4, s2k.cipher, s2k.mode, s2k.digest}) {
		t.Fatalf("SKESK body %x, want v4 cipher/mode/hash %v and length %d", header, s2k, size)
	}
	keySize := 16
	switch s2k.cipher {
	case 2:
		keySize = 24
	case 10:
		keySize = 32 // Twofish is a wire key size here, not a usable block.
	}
	key := legacyPGPKey(password, header[4:], s2k.digest, keySize)
	block := legacyPGPBlock(t, dataID, key)
	data, tail := legacyPGPTake(t, rest, 18)
	prefix := block.BlockSize()
	if len(tail) != 0 || len(data) < 1+prefix+2+2+sha1.Size || data[0] != 1 {
		t.Fatal("expected exactly one complete v1 integrity-protected packet")
	}
	plain := bytes.Clone(data[1:])
	iv := [8]byte{}
	cipher.NewCFBDecrypter(block, iv[:]).XORKeyStream(plain, plain)
	mdc := len(plain) - sha1.Size
	digest := sha1.Sum(plain[:mdc])
	if !bytes.Equal(plain[prefix-2:prefix], plain[prefix:prefix+2]) ||
		!bytes.Equal(plain[mdc-2:mdc], []byte{0xd3, 0x14}) || !bytes.Equal(plain[mdc:], digest[:]) {
		t.Fatalf("invalid OpenPGP prefix or SHA-1 MDC for data cipher %d, SKESK %v", dataID, s2k)
	}
	literal, tail := legacyPGPTake(t, plain[prefix+2:mdc-2], 11)
	if len(tail) != 0 || len(literal) < 6 || literal[0] != format {
		t.Fatalf("expected one literal with format %q", format)
	}
	start := 6 + int(literal[1]) // Format, filename length/name, timestamp.
	if start > len(literal) || string(literal[start:]) != want {
		t.Fatal("OpenPGP literal differs from independent payload")
	}
}

// Build one authenticated textual data body under a known session key. The
// width probes below reuse a complete body so framing cannot mask key dispatch.
func legacyPGPData(t *testing.T, id byte, key []byte, plaintext string) []byte {
	t.Helper()
	block := legacyPGPBlock(t, id, key)
	prefix := []byte{1, 2, 3, 4, 5, 6, 7, 8, 7, 8}
	body := append([]byte{1}, prefix...)
	body = append(body, 0xcb, byte(len(plaintext)+6), 't', 0, 0, 0, 0, 0)
	body = append(body, plaintext...)
	body = append(body, 0xd3, 0x14)
	digest := sha1.Sum(body[1:])
	body = append(body, digest[:]...)
	iv := [8]byte{}
	cipher.NewCFBEncrypter(block, iv[:]).XORKeyStream(body[1:], body[1:])
	return body
}

func legacyPGPWrap(t *testing.T, password string, id byte, key, data []byte) []byte {
	t.Helper()
	wrapped := append([]byte{id}, key...)
	wrap := legacyPGPBlock(t, 3, legacyPGPKey(password, nil, 2, 16))
	iv := [8]byte{}
	cipher.NewCFBEncrypter(wrap, iv[:]).XORKeyStream(wrapped, wrapped)
	packet := append([]byte{0xc3, byte(len(wrapped) + 4), 4, 3, 0, 2}, wrapped...)
	packet = append(packet, 0xd2, byte(len(data)))
	return append(packet, data...)
}
