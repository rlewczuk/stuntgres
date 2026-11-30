package pgcrypto

import "context"

func pgpKeyID(ctx context.Context, wire string) (string, error) {
	var id [8]byte
	var gotPrimary, symmetric bool
	var subkeys, recipients int
	input := pgpInput{text: wire}
scan:
	for input.len() != 0 {
		pkt, err := pgpOpenPacket(ctx, input, pgpOuter)
		if err != nil {
			return "", err
		}
		switch pkt.tag {
		case pgpSecretPrimary, pgpPublicPrimary:
			if gotPrimary {
				return "", pgpMultipleKeys()
			}
			gotPrimary = true
		case pgpSecretSubkey, pgpPublicSubkey:
			p, err := pgpReadKeyPrefix(ctx, &pkt, false)
			if err != nil {
				return "", err
			}
			if p.canEncrypt() {
				subkeys++
				id = p.id
			}
		case pgpPKESK:
			var version [1]byte
			if err := pkt.readFull(ctx, version[:]); err != nil {
				return "", err
			}
			if version[0] != 3 {
				return "", pgpError("Bad error code")
			}
			if err := pkt.readFull(ctx, id[:]); err != nil {
				return "", err
			}
			recipients++
		case pgpSKESK:
			symmetric = true
		case pgpEncrypted, pgpSEIPD:
			break scan // The initial length has already been checked.
		default:
			if !pgpKeyAncillary(pkt.tag) {
				return "", pgpCorrupt()
			}
		}
		if err := pkt.skip(ctx); err != nil {
			return "", err
		}
		input = pkt.input
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch {
	case subkeys > 1 || recipients > 1:
		return "", pgpMultipleKeys()
	case subkeys != 0 && recipients != 0:
		return "", pgpCorrupt()
	case subkeys != 0 || recipients != 0:
		if id == [8]byte{} {
			return "ANYKEY", nil
		}
		const digits = "0123456789ABCDEF"
		var hexID [16]byte
		for i, b := range id {
			hexID[2*i], hexID[2*i+1] = digits[b>>4], digits[b&15]
		}
		return string(hexID[:]), nil
	case symmetric:
		return "SYMKEY", nil
	default:
		return "", pgpNoEncryptionKey()
	}
}
