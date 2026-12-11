package pgcrypto

import (
	"context"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"time"

	"stuntgres/internal/sqltype"
)

// PgcryptoPGPInvocation borrows immutable typed operands for one evaluation.
// It must never be retained in a plan, installed definition, or entropy source.
type PgcryptoPGPInvocation struct {
	input, key, password string
	options              pgpOptions
	binary, public       bool
	passwordPresent      bool
}

func (p PgcryptoPlan) PreparePGP(ctx context.Context, values ...sqltype.Value) (PgcryptoPGPInvocation, bool, error) {
	var call PgcryptoPGPInvocation
	var encrypt, textInput bool
	switch p.name {
	case "pgp_sym_encrypt", "pgp_pub_encrypt":
		encrypt, textInput = true, true
	case "pgp_sym_encrypt_bytea", "pgp_pub_encrypt_bytea":
		encrypt = true
	case "pgp_sym_decrypt", "pgp_sym_decrypt_bytea", "pgp_pub_decrypt", "pgp_pub_decrypt_bytea":
	default:
		return call, false, fmt.Errorf("invalid PGP plan")
	}
	switch p.name {
	case "pgp_pub_encrypt", "pgp_pub_encrypt_bytea", "pgp_pub_decrypt", "pgp_pub_decrypt_bytea":
		call.public = true
	}
	if err := ctx.Err(); err != nil {
		return call, false, err
	}
	null, err := p.validateValues(values)
	if err != nil || null {
		return call, null, err
	}
	optionAt := 2
	if call.public && !encrypt {
		optionAt = 3
	}
	var raw string
	if p.count > optionAt {
		raw, err = values[optionAt].Text()
		if err != nil {
			return call, false, err
		}
	}
	call.options, err = pgpParseOptions(ctx, raw)
	if err != nil {
		return call, false, err
	}
	if call.public {
		call.key, err = values[1].Binary()
		if err == nil && !encrypt && p.count >= 3 {
			call.passwordPresent = true
			call.password, err = values[2].Text()
		}
	} else {
		call.password, err = values[1].Text()
	}
	if err != nil {
		return call, false, err
	}
	if !call.public && len(call.password) == 0 {
		return call, false, pgpArgument()
	}
	call.binary = p.name == "pgp_sym_encrypt_bytea" || p.name == "pgp_sym_decrypt_bytea" ||
		p.name == "pgp_pub_encrypt_bytea" || p.name == "pgp_pub_decrypt_bytea"
	if textInput {
		call.input, err = values[0].Text()
	} else {
		call.input, err = values[0].Binary()
	}
	if err == nil && encrypt && !call.public {
		err = call.options.encryptionProfile()
	}
	return call, false, err
}

func pgpFrame(ctx context.Context, tag pgpTag, data []byte) ([]byte, error) {
	size := pgpPacketSize(len(data))
	if size < 0 {
		return nil, pgcryptoError("54000", "OpenPGP packet is too large")
	}
	out := make([]byte, size)
	pos := 0
	err := pgpWritePacket(ctx, out, tag, len(data), func(dst []byte) error { pos += copy(dst, data[pos:]); return nil })
	if err != nil {
		clear(out)
		return nil, err
	}
	return out, nil
}

// PgcryptoPGPEncrypt uses only invocation-owned mutable secrets and obtains
// execution entropy after strict NULL, option and password validation.
func PgcryptoPGPEncrypt(ctx context.Context, call PgcryptoPGPInvocation, entropy func([]byte) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if call.public {
		return pgpEncryptPublic(ctx, call, entropy)
	}
	if err := call.options.encryptionProfile(); err != nil {
		return "", err
	}
	if call.password == "" {
		return "", pgpArgument()
	}
	if entropy == nil {
		return "", fmt.Errorf("missing pgcrypto entropy context")
	}
	o := call.options
	wrap := o.s2kCipher
	if wrap == 0 {
		wrap = o.cipher
	}
	keySize, _ := pgpCipherSize(wrap)
	dataCipher := o.cipher
	dataSize, blockSize := pgpCipherSize(dataCipher)
	// OpenSSL's generic AES engine chooses strength by the derived key length.
	if !o.sessionKey && dataCipher >= 7 && dataCipher <= 9 {
		dataSize = keySize
		switch keySize {
		case 16:
			dataCipher = 7
		case 24:
			dataCipher = 8
		case 32:
			dataCipher = 9
		}
	}
	var random [57]byte
	defer clear(random[:])
	randomSize := 9 + blockSize
	if o.sessionKey {
		randomSize += dataSize
	}
	if err := pgpEntropy(ctx, entropy, random[:randomSize]); err != nil {
		return "", err
	}
	encoded := pgpS2KEncode(o.count, random[8])
	var key [32]byte
	defer clear(key[:])
	if err := pgpS2KKey(ctx, key[:keySize], call.password, random[:8], o.mode, o.digest, encoded); err != nil {
		return "", err
	}
	var skesk [46]byte
	defer clear(skesk[:])
	skesk[0], skesk[1], skesk[2], skesk[3] = 4, byte(wrap), byte(o.mode), byte(o.digest)
	skeskSize := 4
	if o.mode != 0 {
		copy(skesk[4:12], random[:8])
		skeskSize = 12
	}
	if o.mode == 3 {
		skesk[12] = encoded
		skeskSize = 13
	}
	dataKey := key[:keySize]
	if o.sessionKey {
		dataKey = random[9+blockSize : randomSize]
		wrapped := skesk[skeskSize : skeskSize+1+dataSize]
		wrapped[0] = byte(dataCipher)
		copy(wrapped[1:], dataKey)
		block, err := pgpNewBlock(wrap, key[:keySize])
		if err != nil {
			return "", err
		}
		err = pgpCFB(ctx, block.Block, wrapped, false, false)
		block.clear()
		if err != nil {
			return "", err
		}
		skeskSize += 1 + dataSize
	}
	return pgpEncryptData(ctx, call, pgpSKESK, skesk[:skeskSize], dataCipher, dataKey, random[9:9+blockSize])
}

func pgpEncryptData(ctx context.Context, call PgcryptoPGPInvocation, keyTag pgpTag, keyBody []byte, dataCipher pgpCipher, dataKey, prefix []byte) (string, error) {
	o := call.options
	blockSize := len(prefix)
	literal, err := pgpMakeLiteral(ctx, call)
	if err != nil {
		return "", err
	}
	defer clear(literal)
	inner := literal
	var compressed pgpScratch
	defer compressed.clear()
	var compressedPacket []byte
	if o.compression != 0 && o.level != 0 {
		if err = compressed.append([]byte{byte(o.compression)}); err != nil {
			return "", err
		}
		if err = pgpCompress(ctx, &compressed, literal, o.compression, o.level); err != nil {
			return "", err
		}
		compressedPacket, err = pgpFrame(ctx, pgpCompressed, compressed.data)
		if err != nil {
			return "", err
		}
		defer clear(compressedPacket)
		inner = compressedPacket
	}
	extra := blockSize + 2
	if !o.disableMDC {
		extra += 2 + sha1.Size
	}
	if len(inner) > int(^uint(0)>>1)-extra {
		return "", pgcryptoError("54000", "OpenPGP packet is too large")
	}
	plain := make([]byte, extra+len(inner))
	defer clear(plain)
	copy(plain, prefix)
	plain[blockSize], plain[blockSize+1] = plain[blockSize-2], plain[blockSize-1]
	copy(plain[blockSize+2:], inner)
	if !o.disableMDC {
		end := len(plain) - sha1.Size
		plain[end-2], plain[end-1] = 211, 20
		sum, e := pgpSHA1Sum(ctx, plain[:end])
		if e != nil {
			return "", e
		}
		copy(plain[end:], sum[:])
		clear(sum[:])
	}
	block, err := pgpNewBlock(dataCipher, dataKey)
	if err != nil {
		return "", err
	}
	err = pgpCFB(ctx, block.Block, plain, false, o.disableMDC)
	block.clear()
	if err != nil {
		return "", err
	}
	tag := pgpSEIPD
	version := 1
	if o.disableMDC {
		tag = pgpEncrypted
		version = 0
	}
	dataPacketSize := pgpPacketSize(len(plain) + version)
	keyPacketSize := pgpPacketSize(len(keyBody))
	if dataPacketSize < 0 || keyPacketSize > int(^uint(0)>>1)-dataPacketSize {
		return "", pgcryptoError("54000", "OpenPGP packet is too large")
	}
	out := make([]byte, keyPacketSize+dataPacketSize)
	defer clear(out)
	pos := 0
	err = pgpWritePacket(ctx, out[:keyPacketSize], keyTag, len(keyBody), func(dst []byte) error {
		pos += copy(dst, keyBody[pos:])
		return nil
	})
	if err != nil {
		return "", err
	}
	pos = 0
	err = pgpWritePacket(ctx, out[keyPacketSize:], tag, len(plain)+version, func(dst []byte) error {
		if version != 0 {
			dst[0] = 1
			dst = dst[1:]
			version = 0
		}
		pos += copy(dst, plain[pos:])
		return nil
	})
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	return string(out), nil
}

func pgpDecrypt(ctx context.Context, call PgcryptoPGPInvocation) (string, error) {
	if call.public {
		return pgpDecryptPublic(ctx, call)
	}
	keyPacket, rest, err := pgpReadPacket(ctx, pgpInput{text: call.input}, pgpOuter)
	if err != nil {
		return "", err
	}
	var key [32]byte
	defer clear(key[:])
	dataCipher, size, err := pgpOpenSKESK(ctx, keyPacket, call.password, &key)
	if err != nil {
		return "", err
	}
	packet, err := pgpOpenPacket(ctx, rest, pgpNoMDCOuter)
	if err != nil {
		return "", err
	}
	data, tail, err := pgpReadPacketBody(ctx, rest, pgpNoMDCOuter, packet)
	if err != nil {
		return "", err
	}
	if (data.tag != pgpEncrypted && data.tag != pgpSEIPD) || tail.len() != 0 {
		return "", pgpCorrupt()
	}
	blockSize, err := pgpDataBlockSize(packet, dataCipher)
	if err != nil {
		return "", err
	}
	collector := pgpLiteralCollector{binary: call.binary, convert: call.options.convertCRLF}
	defer collector.output.clear()
	if _, err := pgpDecryptData(ctx, &collector, data, dataCipher, key[:size], blockSize, false); err != nil {
		return "", err
	}
	return collector.value(ctx)
}

func pgpOpenSKESK(ctx context.Context, keyPacket pgpPacket, password string, key *[32]byte) (pgpCipher, int, error) {
	if keyPacket.tag != pgpSKESK || keyPacket.size < 4 || keyPacket.size > 46 {
		return 0, 0, pgpCorrupt()
	}
	var header [46]byte
	defer clear(header[:])
	if err := keyPacket.copyTo(ctx, header[:keyPacket.size]); err != nil {
		return 0, 0, err
	}
	if header[0] != 4 {
		return 0, 0, pgpCorrupt()
	}
	wrap := pgpCipher(header[1])
	keySize, _ := pgpCipherSize(wrap)
	if keySize == 0 {
		return 0, 0, pgpError("Unsupported cipher algorithm")
	}
	offset := 2
	s2k, err := pgpReadS2K(func(dst []byte) error {
		if len(dst) > keyPacket.size-offset {
			return pgpCorrupt()
		}
		offset += copy(dst, header[offset:keyPacket.size])
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	if err := pgpS2KKey(ctx, key[:keySize], password, s2k.salt[:], s2k.mode, s2k.digest, s2k.encoded); err != nil {
		return 0, 0, err
	}
	if keyPacket.size == offset {
		return wrap, keySize, nil
	}
	return pgpUnwrapSKESK(ctx, wrap, header[offset:keyPacket.size], key, keySize)
}

func pgpUnwrapSKESK(ctx context.Context, wrap pgpCipher, wrapped []byte, key *[32]byte, keySize int) (pgpCipher, int, error) {
	// The encoded width includes the data cipher octet.
	if len(wrapped) < 17 || len(wrapped) > 1+len(key) {
		return 0, 0, pgpCorrupt()
	}
	block, err := pgpNewBlock(wrap, key[:keySize])
	if err != nil {
		return 0, 0, err
	}
	err = pgpCFB(ctx, block.Block, wrapped, true, false)
	block.clear()
	if err != nil {
		return 0, 0, err
	}
	dataCipher := pgpCipher(wrapped[0])
	size, _ := pgpCipherSize(dataCipher)
	if size == 0 || len(wrapped) != size+1 {
		return 0, 0, pgpCorrupt()
	}
	clear(key[:])
	copy(key[:], wrapped[1:])
	return dataCipher, size, nil
}

// Check the version on the cursor before consulting the session cipher or
// consuming encrypted chunks. The initial tag18 chunk must contain the version.
func pgpDataBlockSize(packet pgpPacketCursor, dataCipher pgpCipher) (int, error) {
	if packet.tag == pgpSEIPD && (packet.remaining == 0 || packet.input.len() == 0 || packet.input.at(0) != 1) {
		return 0, pgpCorrupt()
	}
	_, blockSize := pgpCipherSize(dataCipher)
	if blockSize == 0 {
		return 0, pgpCorrupt()
	}
	if !pgpCipherAvailable(dataCipher) {
		return 0, pgpError("Unsupported cipher algorithm")
	}
	return blockSize, nil
}

func pgpDecryptData(ctx context.Context, collector *pgpLiteralCollector, data pgpPacket, dataCipher pgpCipher, dataKey []byte, blockSize int, rsaMessage bool) (prefixMismatch bool, err error) {
	noMDC := data.tag == pgpEncrypted
	minimum := blockSize + 2
	if !noMDC {
		minimum += 1 + 2 + sha1.Size
	}
	if data.size < minimum {
		return false, pgpCorrupt()
	}
	storage := make([]byte, data.size)
	defer clear(storage)
	if err := data.copyTo(ctx, storage); err != nil {
		return false, err
	}
	plain := storage
	if !noMDC {
		plain = plain[1:]
	}
	block, err := pgpNewBlock(dataCipher, dataKey)
	if err != nil {
		return false, err
	}
	err = pgpCFB(ctx, block.Block, plain, true, noMDC)
	block.clear()
	if err != nil {
		return false, err
	}
	prefixMismatch = subtle.ConstantTimeCompare(plain[blockSize-2:blockSize], plain[blockSize:blockSize+2]) != 1
	inner := plain[blockSize+2:]
	if !noMDC {
		end := len(plain) - sha1.Size
		sum, err := pgpSHA1Sum(ctx, plain[:end])
		if err != nil {
			return false, err
		}
		canonical := subtle.ConstantTimeByteEq(plain[end-2], 0xd3) &
			subtle.ConstantTimeByteEq(plain[end-1], sha1.Size)
		valid := subtle.ConstantTimeCompare(sum[:], plain[end:])
		clear(sum[:])
		header := 2
		if rsaMessage && canonical != 1 && pgpHasWideMDC(inner[:len(inner)-sha1.Size]) {
			header, canonical = 6, 1
			collector.explicitOuterPacketLengths = true
		}
		if valid&canonical != 1 {
			return false, pgpCorrupt()
		}
		inner = plain[blockSize+2 : end-header]
	}
	if prefixMismatch && !rsaMessage {
		return false, pgpCorrupt()
	}
	// On the public-key route the release remembers a prefix mismatch while
	// it validates the remaining packets. It must still forbid publication.
	return prefixMismatch, collector.read(ctx, inner, false, noMDC)
}

// The only alternative new-format length for the tag-19, 20-byte MDC.
func pgpHasWideMDC(inner []byte) bool {
	n := len(inner)
	return n >= 6 && inner[n-6] == 0xd3 && inner[n-5] == 0xff &&
		binary.BigEndian.Uint32(inner[n-4:]) == sha1.Size
}

func pgpEntropy(ctx context.Context, entropy func([]byte) error, dst []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := entropy(dst); err != nil {
		if canceled := ctx.Err(); canceled != nil {
			return canceled
		}
		return pgcryptoError("XX000", "could not generate a random number")
	}
	return ctx.Err()
}

func pgpMakeLiteral(ctx context.Context, call PgcryptoPGPInvocation) ([]byte, error) {
	count := len(call.input)
	if call.options.convertCRLF && !call.binary {
		for i := range len(call.input) {
			if i&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			if call.input[i] == '\n' {
				if count == int(^uint(0)>>1) {
					return nil, pgcryptoError("54000", "OpenPGP packet is too large")
				}
				count++
			}
		}
	}
	if count > int(^uint(0)>>1)-6 {
		return nil, pgcryptoError("54000", "OpenPGP packet is too large")
	}
	size := pgpPacketSize(count + 6)
	if size < 0 {
		return nil, pgcryptoError("54000", "OpenPGP packet is too large")
	}
	out := make([]byte, size)
	var header [6]byte
	header[0] = 't'
	if call.binary {
		header[0] = 'b'
	} else if call.options.unicode {
		header[0] = 'u'
	}
	binary.BigEndian.PutUint32(header[2:], uint32(time.Now().Unix()))
	pos, input := 0, 0
	pendingLF := false
	err := pgpWritePacket(ctx, out, pgpLiteral, count+6, func(dst []byte) error {
		for i := range dst {
			if i&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			if pos < 6 {
				dst[i] = header[pos]
				pos++
				continue
			}
			if pendingLF {
				dst[i] = '\n'
				pendingLF = false
				input++
				continue
			}
			c := call.input[input]
			if c == '\n' && call.options.convertCRLF && !call.binary {
				dst[i] = '\r'
				pendingLF = true
			} else {
				dst[i] = c
				input++
			}
		}
		return nil
	})
	if err != nil {
		clear(out)
		return nil, err
	}
	return out, nil
}
