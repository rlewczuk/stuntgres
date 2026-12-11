package pgcrypto

import (
	"context"
	"crypto/rsa"
	"encoding/binary"
	"fmt"
	"math/big"
	"math/bits"
)

func pgpEncryptPublic(ctx context.Context, call PgcryptoPGPInvocation, entropy func([]byte) error) (string, error) {
	key, err := pgpReadPublicKey(ctx, call.key, false, "", false)
	if err != nil {
		return "", err
	}
	defer key.clear()
	dataCipher := call.options.cipher
	keySize, blockSize := pgpCipherSize(dataCipher)
	// The release wraps the session key before it loads the data cipher.
	if key.modulusBytes() < keySize+3+11 {
		return "", pgpError("pgcrypto bug")
	}
	if key.algorithm == pgpElGamalEncrypt && !key.elg.validPublic() {
		return "", pgpError("Math operation failed")
	}
	if !pgpCipherAvailable(dataCipher) {
		return "", pgpError("Unsupported cipher algorithm")
	}
	if call.options.compression == 3 && call.options.level != 0 {
		return "", pgpError("Unsupported compression algorithm")
	}
	if entropy == nil {
		return "", fmt.Errorf("missing pgcrypto entropy context")
	}
	var random [48]byte
	defer clear(random[:])
	if err := pgpEntropy(ctx, entropy, random[:keySize+blockSize]); err != nil {
		return "", err
	}
	dataKey := random[:keySize]
	var body []byte
	if key.algorithm == pgpElGamalEncrypt {
		body, err = pgpWrapElGamal(ctx, key, dataCipher, dataKey, entropy)
	} else {
		body, err = pgpWrapRSA(ctx, key, dataCipher, dataKey, entropy)
	}
	if err != nil {
		return "", err
	}
	defer clear(body)
	return pgpEncryptData(ctx, call, pgpPKESK, body, dataCipher, dataKey, random[keySize:keySize+blockSize])
}

// PGP specifies PKCS #1 v1.5. The explicit public operation keeps its padding
// on the same execution entropy source as the session key and data prefix.
// crypto/rsa.EncryptPKCS1v15 no longer consumes a supplied reader by default.
func pgpWrapRSA(ctx context.Context, recipient *pgpPublicKey, algo pgpCipher, key []byte, entropy func([]byte) error) ([]byte, error) {
	const header = 12 // version, ID, algorithm, MPI bit count
	body := make([]byte, header+recipient.public.Size())
	encoded := body[header:]
	encoded[1] = 2
	padding := encoded[2 : len(encoded)-len(key)-4]
	if err := pgpEntropy(ctx, entropy, padding); err != nil {
		clear(body)
		return nil, err
	}
	for i := range padding {
		for padding[i] == 0 {
			if err := pgpEntropy(ctx, entropy, padding[i:i+1]); err != nil {
				clear(body)
				return nil, err
			}
		}
	}
	msg := encoded[len(encoded)-len(key)-3:]
	msg[0] = byte(algo)
	copy(msg[1:], key)
	binary.BigEndian.PutUint16(msg[len(msg)-2:], pgpSessionChecksum(key))
	var m, c big.Int
	m.SetBytes(encoded)
	clear(encoded)
	defer pgpClearKeyInt(&m)
	c.Exp(&m, big.NewInt(int64(recipient.public.E)), recipient.public.N)
	if err := ctx.Err(); err != nil {
		clear(body)
		return nil, err
	}
	width := (c.BitLen() + 7) / 8
	body[0], body[9] = 3, recipient.algorithm
	copy(body[1:9], recipient.id[:])
	binary.BigEndian.PutUint16(body[10:12], uint16(c.BitLen()))
	c.FillBytes(encoded[:width])
	return body[:header+width], nil
}

func pgpDecryptPublic(ctx context.Context, call PgcryptoPGPInvocation) (string, error) {
	key, err := pgpReadPublicKey(ctx, call.key, true, call.password, call.passwordPresent)
	if err != nil {
		return "", err
	}
	defer key.clear()
	input := pgpInput{text: call.input}
	var session [32]byte
	defer clear(session[:])
	var cipher pgpCipher
	var size int
	var gotKey, gotData, prefixMismatch bool
	collector := pgpLiteralCollector{binary: call.binary, convert: call.options.convertCRLF}
	defer collector.output.clear()
	for input.len() != 0 {
		packet, err := pgpOpenPacket(ctx, input, pgpOuter)
		if err != nil {
			return "", err
		}
		switch packet.tag {
		case pgpPKESK:
			cipher, size, err = pgpUnwrapPublic(ctx, &packet, key, &session)
			if err != nil {
				return "", err
			}
			gotKey = true
			input = packet.input
		case 10: // marker
			if err := packet.skip(ctx); err != nil {
				return "", err
			}
			input = packet.input
		case pgpSKESK:
			if gotKey {
				return "", pgpCorrupt()
			}
			cipher, size, err = pgpOpenPublicSKESK(ctx, &packet, &session)
			if err != nil {
				return "", err
			}
			gotKey, input = true, packet.input
		case pgpEncrypted, pgpSEIPD:
			if !gotKey || gotData {
				return "", pgpCorrupt()
			}
			blockSize, err := pgpDataBlockSize(packet, cipher)
			if err != nil {
				return "", err
			}
			body, tail, err := pgpReadPacketBody(ctx, input, pgpRSAOuterData, packet)
			if err != nil {
				return "", err
			}
			prefixMismatch, err = pgpDecryptData(ctx, &collector, body, cipher, session[:size], blockSize, true)
			if err != nil {
				return "", err
			}
			gotData, input = true, tail
		default:
			return "", pgpCorrupt()
		}
	}
	if !gotData || prefixMismatch {
		return "", pgpCorrupt()
	}
	return collector.value(ctx)
}

func pgpOpenPublicSKESK(ctx context.Context, packet *pgpPacketCursor, key *[32]byte) (pgpCipher, int, error) {
	var header [2]byte
	if err := packet.readFull(ctx, header[:]); err != nil {
		return 0, 0, err
	}
	if header[0] != 4 {
		return 0, 0, pgpCorrupt()
	}
	s2k, err := pgpReadS2K(func(dst []byte) error { return packet.readFull(ctx, dst) })
	if err != nil {
		return 0, 0, err
	}
	wrap := pgpCipher(header[1])
	keySize, _ := pgpCipherSize(wrap)
	if keySize == 0 {
		return 0, 0, pgpError("Unsupported cipher algorithm")
	}
	// The public wrapper never sets a symmetric passphrase.
	if err := pgpS2KKey(ctx, key[:keySize], "", s2k.salt[:], s2k.mode, s2k.digest, s2k.encoded); err != nil {
		return 0, 0, err
	}
	var wrapped [1 + len(*key)]byte
	defer clear(wrapped[:])
	size := 0
	for {
		n, err := packet.available(ctx)
		if err != nil {
			return 0, 0, err
		}
		if n == 0 {
			break
		}
		if n > len(wrapped)-size {
			return 0, 0, pgpCorrupt()
		}
		size += packet.input.sub(0, n).copyTo(wrapped[size:])
		packet.advance(n)
	}
	if size == 0 {
		return wrap, keySize, nil
	}
	return pgpUnwrapSKESK(ctx, wrap, wrapped[:size], key, keySize)
}

func pgpUnwrapPublic(ctx context.Context, packet *pgpPacketCursor, key *pgpPublicKey, session *[32]byte) (pgpCipher, int, error) {
	var version [1]byte
	if err := packet.readFull(ctx, version[:]); err != nil {
		return 0, 0, err
	}
	if version[0] != 3 {
		return 0, 0, pgpCorrupt()
	}
	var id [8]byte
	if err := packet.readFull(ctx, id[:]); err != nil {
		return 0, 0, err
	}
	if id != [8]byte{} && id != key.id {
		return 0, 0, pgpError("Wrong key")
	}
	var algorithm [1]byte
	if err := packet.readFull(ctx, algorithm[:]); err != nil {
		return 0, 0, err
	}
	var msg []byte
	var err error
	switch algorithm[0] {
	case 1, 2:
		if !pgpRSAEncryption(key.algorithm) {
			return 0, 0, pgpError("Wrong key")
		}
		msg, err = pgpUnwrapRSAPacket(ctx, packet, key.private)
	case 16:
		if key.algorithm != pgpElGamalEncrypt {
			return 0, 0, pgpError("Wrong key")
		}
		msg, err = pgpUnwrapElGamal(ctx, packet, key.elg)
	default:
		return 0, 0, pgpError("Unknown public-key encryption algorithm")
	}
	if err != nil {
		return 0, 0, err
	}
	defer clear(msg)
	if len(msg) < 3 || pgpSessionChecksum(msg[1:len(msg)-2]) != binary.BigEndian.Uint16(msg[len(msg)-2:]) {
		return 0, 0, pgpError("Wrong key")
	}
	sessionKey := msg[1 : len(msg)-2]
	if len(sessionKey) > len(session) {
		return 0, 0, pgpError("Session key too big")
	}
	if err := packet.expectEnd(ctx); err != nil {
		return 0, 0, err
	}
	clear(session[:])
	copy(session[:], sessionKey)
	return pgpCipher(msg[0]), len(sessionKey), nil
}

func pgpUnwrapRSAPacket(ctx context.Context, packet *pgpPacketCursor, private *rsa.PrivateKey) ([]byte, error) {
	var length [2]byte
	if err := packet.readFull(ctx, length[:]); err != nil {
		return nil, err
	}
	bitCount := int(binary.BigEndian.Uint16(length[:]))
	width := (bitCount + 7) / 8
	size := private.Size()
	ciphertext := make([]byte, max(size, width))
	wire := ciphertext[len(ciphertext)-width:]
	if err := packet.readFull(ctx, wire); err != nil {
		return nil, err
	}
	if width != 0 && (width-1)*8+bits.Len8(wire[0]) != bitCount {
		return nil, pgpError("Math operation failed")
	}
	var c big.Int
	c.SetBytes(wire)
	if c.Cmp(private.N) >= 0 {
		// PostgreSQL's modular RSA operation accepts representatives >= N.
		c.Mod(&c, private.N)
		ciphertext = ciphertext[:size]
		c.FillBytes(ciphertext)
	}
	var msg []byte
	var err error
	if private.N.BitLen() < 1024 {
		msg, err = pgpOpenLegacyRSA(ctx, private, &c)
	} else {
		msg, err = rsa.DecryptPKCS1v15(nil, private, ciphertext)
	}
	if canceled := ctx.Err(); canceled != nil {
		clear(msg)
		return nil, canceled
	}
	if err != nil {
		return nil, pgpError("Wrong key")
	}
	return msg, nil
}

func pgpSessionChecksum(key []byte) uint16 {
	var sum uint16
	for _, b := range key {
		sum += uint16(b)
	}
	return sum
}
