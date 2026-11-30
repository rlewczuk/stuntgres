package pgcrypto

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"encoding/binary"
)

// Wire dimensions can be known even when no block implementation is available.
func pgpCipherSize(id pgpCipher) (key, block int) {
	switch id {
	case 2:
		return 24, 8
	case 3, 4:
		return 16, 8
	case 7:
		return 16, 16
	case 8:
		return 24, 16
	case 9, pgpTwofish:
		return 32, 16
	}
	return 0, 0
}

func pgpCipherAvailable(id pgpCipher) bool {
	switch id {
	case 2, 3, 4, 7, 8, 9:
		return true
	default:
		return false
	}
}

// The owner releases opaque standard-library schedules and explicitly erases
// the mutable schedules we own. No schedule survives this invocation.
type pgpBlock struct {
	cipher.Block
	bf   *pgpBlowfishBlock
	cast *pgpCAST5
}

func (b *pgpBlock) clear() {
	if b.bf != nil {
		*b.bf = pgpBlowfishBlock{}
	}
	if b.cast != nil {
		*b.cast = pgpCAST5{}
	}
	*b = pgpBlock{}
}
func pgpNewBlock(id pgpCipher, key []byte) (pgpBlock, error) {
	var b pgpBlock
	if !pgpCipherAvailable(id) {
		return b, pgpError("Unsupported cipher algorithm")
	}
	// Mixed selectors without a session key pass the S2K key's actual length to
	// the data provider (REL_18_6 openssl.c), not the nominal data key length.
	if len(key) > 32 {
		return b, pgpCorrupt()
	}
	var err error
	switch id {
	case 2:
		var padded [24]byte
		copy(padded[:], key)
		b.Block, err = des.NewTripleDESCipher(padded[:])
		clear(padded[:])
	case 3:
		b.cast = new(pgpCAST5)
		b.cast.keySchedule(key)
		b.Block = b.cast
	case 4:
		b.bf = &pgpBlowfishBlock{state: pgcryptoBlowfishInitial}
		var words [18]uint32
		count := len(words)
		if len(key) != 0 {
			if len(key)%4 == 0 {
				count = len(key) / 4
				for i := range count {
					words[i] = binary.BigEndian.Uint32(key[i*4:])
				}
			} else {
				pos := 0
				for i := range words {
					for range 4 {
						words[i] = words[i]<<8 | uint32(key[pos])
						pos++
						if pos == len(key) {
							pos = 0
						}
					}
				}
			}
		}
		b.bf.state.expand(words[:count], nil)
		clear(words[:])
		b.Block = b.bf
	default:
		switch len(key) {
		case 16, 24, 32:
			b.Block, err = aes.NewCipher(key)
		default:
			// OpenSSL rounds short PKESK AES keys up with zero fill.
			var padded [32]byte
			copy(padded[:], key)
			size := max(16, (len(key)+7)&^7)
			b.Block, err = aes.NewCipher(padded[:size])
			clear(padded[:])
		}
	}
	return b, err
}

type pgpBlowfishBlock struct{ state pgcryptoBlowfishState }

func (*pgpBlowfishBlock) BlockSize() int { return 8 }
func (b *pgpBlowfishBlock) Encrypt(dst, src []byte) {
	l, r := b.state.encrypt(binary.BigEndian.Uint32(src[:4]), binary.BigEndian.Uint32(src[4:8]))
	binary.BigEndian.PutUint32(dst[:4], l)
	binary.BigEndian.PutUint32(dst[4:8], r)
}
func (b *pgpBlowfishBlock) Decrypt(dst, src []byte) {
	l, r := b.state.decrypt(binary.BigEndian.Uint32(src[:4]), binary.BigEndian.Uint32(src[4:8]))
	binary.BigEndian.PutUint32(dst[:4], l)
	binary.BigEndian.PutUint32(dst[4:8], r)
}

func pgpNewCFBStream(block cipher.Block, iv []byte, decrypt bool) cipher.Stream {
	if decrypt {
		return cipher.NewCFBDecrypter(block, iv)
	}
	return cipher.NewCFBEncrypter(block, iv)
}

// CFB operates in place. Tag9 resynchronizes after the block+2 prefix;
// SKESK and tag18 use ordinary full-block CFB with a zero IV.
func pgpCFB(ctx context.Context, block cipher.Block, data []byte, decrypt, resync bool) error {
	var iv [16]byte
	defer clear(iv[:])
	size := block.BlockSize()
	run := func(data []byte, feedback []byte) error {
		stream := pgpNewCFBStream(block, feedback, decrypt)
		for pos := 0; pos < len(data); {
			if err := ctx.Err(); err != nil {
				return err
			}
			n := min(4096, len(data)-pos)
			stream.XORKeyStream(data[pos:pos+n], data[pos:pos+n])
			pos += n
		}
		return ctx.Err()
	}
	if !resync {
		return run(data, iv[:size])
	}
	if len(data) < size+2 {
		return pgpCorrupt()
	}
	if decrypt {
		copy(iv[:size], data[2:size+2])
	}
	var zero [16]byte
	if err := run(data[:size+2], zero[:size]); err != nil {
		return err
	}
	if !decrypt {
		copy(iv[:size], data[2:size+2])
	}
	return run(data[size+2:], iv[:size])
}
