package reference_test

import (
	"bytes"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func rsaSelectorFingerprint(publicPrefix []byte) string {
	// RFC 4880 §12.2: a version-4 fingerprint hashes the public body, not
	// the original packet header or any part of the private-key payload.
	n := len(publicPrefix)
	hash := sha1.Sum(append([]byte{0x99, byte(n >> 8), byte(n)}, publicPrefix...))
	return fmt.Sprintf("%X", hash[12:])
}

// Only the public subkey bodies and the first twelve message bytes from
// REL_18_6 contrib/pgcrypto/sql/pgp-pubkey-decrypt.sql, ids 1, 2, 3. The
// published selector strings in expected/pgp-info.out anchor both wire forms.
var rsaSelectorPublishedElGamal = []struct{ id, messagePrefix, subkey string }{
	{"D936CF64BB73F466", "85010e03d936cf64bb73f466", `
BELIIUoQBACHlI1tskwCwn6xBtxYTN2S7wB1gHnNjtDJ/0Q6+fSDf1vMA2HGaZvqBtGVA3SKjKaU
PCtpMpQB+4JmA1yD/Q+zEUZv2cNy+MhXyp1WmerU+7MwW4FuYYjrB6Ds+PTV2U+I7TC3WUtf5K5u
S2ptjEj6HfVzdENmrGP4oCDFHxg0YwADBgP7BCzYd7Vnn6ng5KAwRGI3MXRpxlRiZzR77/3qB8vR
+3cg/5JIWjqEQGuQpWFkqg9JJGvkqk1oShuF3GycqNRrD+rKhoVw0zNviwWTzCrlSUKRH6Hva7qG
/wW6V4JXxIlRPVTYmO2VclHY97L2J+Hytl+7ntRt3B0drS+JZzgOKWE=`},
	{"2C226E1FFE5CC7D4", "85020e032c226e1ffe5cc7d4", `
BELIIiIQCACSNxm9hIbc9bWkPQIT2OAL2ndgbKg90uV/0ddQptCgRP9OA9vXcZ93/EH8Q7HsWLzS
GY6CTwaqme4jFzIaFssPGReWbNZiyIxRlaK3j65veDdzDT1jO8fTN+mx1I8dLwmShSIXBmNYPobR
P0MHmiczVXgOc+KmZopONRW0MkEsh2t2zpE2bvvv1OoIT/og6eVAwYzE5FcqiE1FTYAvjEfnWvyO
tIqwVYbnu8qLp4eKLxfgq1Q0CQtOh2ZeggCScgPNUpkX4vnZim242Sxeq4c9J6Kz4yEib5CKr3bT
OFTwSiOcKYMAs6RKo7oiqwFbo0U+vM7wbyeGlam9dZOUHSbHAAMFB/41SYdB21gKIhU3vjb6IX6w
PLz3A9K7VN2PrIoqq2m6LZ8SXdjbgm8YISWBnzbZ8dCg4xWwkSiVXkxaJOFJ7lWIV3R/3OotP6wk
zXXltg+qZkeBnwaM0T8PwEX/ozjWsBi8lI+7qtd4qrsDEhO1cjbhd8nC9jsV44DljI5B/HPs3xx6
Y2mdEULHrTKv4jQVq2msimZ1lHfnkKjcxPjVKO8NYwLu6A6cvvGtXoqccyvjtB31OS04hWdTnuFJ
tD9pd17cfJxII+L0nqBJJdqrp3xltNGTDEwlmm4NGYMT8zHzHiHJuuduQGJ9qi/l/6gSUyJwJe/4
YD89g9WHe3ef0XVm`},
	{"B68504FD128E1FF9", "85040e03b68504fd128e1ff9", `
BELIJHYQEACUGy15YHCf46vl4RLo2++/3nn7RSTmzSEWA/X5iexxSF21HJJxKW7PnER/564+XRkm
Nzk94wlzlLb3nLAqF/wqWVi9KKg4wImbTUhYrpcORmr+IB2JFioCnUqPtq5GrxD6iiFR7zHl2ibR
k3e7/wJi/z/E+4JbPd6OVhQTi7T2w71qmikctlOUwIZdZWojNLxgC0VY70goJxsPYBaUp12ztwH3
p1Eow82bo3xix7VOOIsR0kvw+A3qYhd2GmC7DeAgamUb+hWzGQ+Vtw5yWOJEtZB9DM3XBdfU5XGd
4rUwnBiLdbTCn/OJnHD6KnTMx+77pgRk3hRJcuQH6fW3qyXIq6odn85bpzdBktNs+khlp402w5ZD
Q8bsT0gW6XKTcg946WAFKksEbGf/uc5M3GxrQ5r8vbCeZQF5MRqCKENbRFV/yzh54djUByvKLq1T
p6+zEtJ6M7LCE2SeRF6rR4kRI4mBLj8mYlWSiRy1rmGGhfp+NM55897CblxUa3h4R2270XZWFFOZ
iVfl2QS4Crkt9zXaRnjCJ4JwnP/SEOjmW+osXPeJG5Hd8Nj1a/AmypbvyB041jjtpgKPg/jsnZWJ
dtxYjNyjsjD9R3BDiTAf58JDLa73fudti7vZ++5LSn6LfSD60AyEE8l40d6QjhbQjgZ5NrSRzD6B
vY5/WofyxwADBxAAg2eSPzBxn5oioNoa5qgbtido/3XgvAqcHMgx9aL0NIB72/REmvglUVNlnctg
g+0PUprTL3qweXp3i+NfIj1UXEHcEZkNsiB+LnZQWunHvR01AmnnAGeP7WAZ2gtAL//Zfbc9eHmH
META6Qfm55IYBfj2dSgHw/cHGNmh27bH95WQXOYeKMDyZMaXvwTc7icVt6uFaUmy7GYcJwmdsIOw
0cD+OMBSJNNKbZqAWOfYLFOiONF7c6xfCQ69HAOe8TQ+UWNtWfJZ52ERNU3PIeURKbPWSMVt/8pf
deNOGzy6sXM6VB0ADEkwJgWkrT2F9Z0udbqHzoS7OUijwlJsXxiiDobA9KC1J+/A55DjVRnl8wYm
0sMLW4HzM3nuBvMElHye8PFl89U8mp2hi5yfg7igEkjqxaAQgxxA7lmVoEi++DTkLqRUZNIMTj5q
lPeGPB84kFpmv3BE25g/N6vK8TfhjNqAcUJEBsXG6jExxO2lYVd7cpm0llWmIcMN6CMLGUvaFCIt
Q5zxKMEugqVUa8Hby4yyZyc81TtwBT5/XmdUO0dbTcfs2eDjn4byPzpUSdxwcdi+d3pm5G3WPYBW
AgnU4z8oyqAyMZAC4Amo4wmDDVLACjUnepjAkPE7b7pEs5GUtURij9u6IbHZ8yFbIhAG8QzDHCOJ
NbpdCxMVEwl0o3g=`},
}

func TestReferencePgcryptoPGPPublicRSAKeyID(t *testing.T) {
	f := rsaFixtures(t)
	public := f.subkey(t, false)
	if rsaSelectorFingerprint(public) != rsaKnownID {
		t.Fatal("independent fingerprint disagrees with the published RSA selector")
	}
	algorithm := func(n byte) []byte {
		body := bytes.Clone(public)
		body[5] = n
		return body
	}
	rsa2 := algorithm(2)
	rsa2ID := rsaSelectorFingerprint(rsa2)
	// Keep MPI octets intact while replacing the encoded 2048-bit length by
	// 2047. The prefix parser hashes the wire representation, not a normalized MPI.
	noncanonical := bytes.Clone(public)
	noncanonical[6], noncanonical[7] = 7, 255
	dsa := []byte{4, 0, 0, 0, 0, 17, 0, 1, 1, 0, 2, 2, 0, 2, 3, 0, 3, 4}
	newPacket := func(tag byte, body []byte) []byte { return pgpRFCFrame(tag, body, "") }
	pub := newPacket(14, public)
	pub2 := pgpRFCFrame(14, rsa2, "old2")
	secret := newPacket(7, f.subkey(t, true))
	brokenSecretTail := newPacket(7, append(bytes.Clone(public), 254, 255))
	primary := newPacket(6, []byte{0xff}) // primary bodies are not interpreted
	secondPrimary := newPacket(5, nil)
	signOnly := newPacket(14, algorithm(3))
	dsaOnly := newPacket(14, dsa)
	sk := newPacket(3, nil)
	marker := pgpRFCFrame(10, []byte("PGP"), "old1")
	pkBody := []byte{3, 0, 0, 0x11, 0x23, 0x45, 0x67, 0x89, 0xab}
	const pkID = "00001123456789AB"
	pk := newPacket(1, pkBody)
	pkOther := newPacket(1, []byte{3, 1, 0, 0, 0, 0, 0, 0, 0})
	pkTail := pgpRFCFrame(1, append(bytes.Clone(pkBody), 255, 128, 255), "old1")
	anyKey := newPacket(1, []byte{3, 0, 0, 0, 0, 0, 0, 0, 0})
	badHeader := []byte{0}
	// Maximum admitted first chunk. Neither the body nor the next length is
	// required when inspection reaches the first data packet.
	data9 := []byte{0xa6, 1, 0, 0, 0}
	data18 := []byte{0xd2, 255, 1, 0, 0, 0}
	partialData := []byte{0xd2, 248}
	partialPKBody := append(bytes.Clone(pkBody), make([]byte, 7)...)
	completeChunk := append([]byte{0xc1, 228}, partialPKBody...)
	shortChunk := completeChunk[:len(completeChunk)-1]
	shortDefinite := append([]byte{0xc1, 50}, pkBody...)
	shortSecret := append([]byte{0xc7, 255, 0, 0, 4, 0}, public...)
	const (
		corrupt = "Wrong key or corrupt data"
		noKey   = "No encryption key found"
		many    = "Several keys given - pgcrypto does not handle keyring"
	)
	cases := []struct {
		name   string
		packet []byte
		id     string
		err    string
	}{
		{"published_rsa_public", f.public, rsaKnownID, ""},
		{"published_rsa_secret", f.secret, rsaKnownID, ""},
		{"published_rsa_protected", f.protected, rsaKnownID, ""},
		{"published_rsa_message", f.message, rsaKnownID, ""},
		{"malformed_secret_tail_is_opaque", brokenSecretTail, rsaKnownID, ""},
		{"short_definite_secret_tail", shortSecret, rsaKnownID, ""},
		{"rsa_encrypt_sign", pub, rsaKnownID, ""},
		{"rsa_encrypt_only_old_header", pub2, rsa2ID, ""},
		{"rsa_mpis_across_partial_chunks", pgpRFCPartialFrame(14, public, 2, 2), rsaKnownID, ""},
		{"fingerprints_wire_mpi_length", newPacket(14, noncanonical), rsaSelectorFingerprint(noncanonical), ""},
		{"rsa_sign_only", signOnly, "", noKey},
		{"dsa_sign_only", dsaOnly, "", noKey},
		{"sign_only_does_not_count", bytes.Join([][]byte{signOnly, dsaOnly, pub}, nil), rsaKnownID, ""},
		{"primary_only", primary, "", noKey},
		{"ignore_first_primary_body", bytes.Join([][]byte{primary, pub}, nil), rsaKnownID, ""},
		{"ignore_first_secret_primary_body", bytes.Join([][]byte{secondPrimary, pub}, nil), rsaKnownID, ""},
		{"empty_bytea", []byte{}, "", noKey},
		{"data_only_old", data9, "", noKey},
		{"data_only_new", data18, "", noKey},
		{"pkesk_only_preserves_leading_zeroes", pk, pkID, ""},
		{"pkesk_algorithm_and_mpi_are_opaque", pkTail, pkID, ""},
		{"short_definite_pkesk_tail", shortDefinite, pkID, ""},
		{"short_partial_pkesk_tail", shortChunk, pkID, ""},
		{"pkesk_id_across_partial_chunks", pgpRFCPartialFrame(1, pkBody, 2, 2), pkID, ""},
		{"complete_partial_chunk_requires_terminator", completeChunk, "", corrupt},
		{"complete_partial_chunk_with_terminator", append(bytes.Clone(completeChunk), 0), pkID, ""},
		{"anonymous_pkesk", anyKey, "ANYKEY", ""},
		{"anonymous_pkesk_over_skesk", bytes.Join([][]byte{sk, anyKey}, nil), "ANYKEY", ""},
		{"skesk_only", sk, "SYMKEY", ""},
		{"skesk_between_ancillary", bytes.Join([][]byte{newPacket(2, nil), marker, sk, newPacket(12, nil), newPacket(13, nil), newPacket(17, nil), newPacket(61, nil)}, nil), "SYMKEY", ""},
		{"duplicate_skesk", bytes.Join([][]byte{sk, sk}, nil), "SYMKEY", ""},
		{"pkesk_over_skesk", bytes.Join([][]byte{sk, pk}, nil), pkID, ""},
		{"subkey_over_skesk", bytes.Join([][]byte{pub, sk}, nil), rsaKnownID, ""},
		{"stop_at_old_data_header", bytes.Join([][]byte{pk, data9}, nil), pkID, ""},
		{"stop_at_new_data_header", bytes.Join([][]byte{pk, data18}, nil), pkID, ""},
		{"stop_at_partial_data_header", bytes.Join([][]byte{pk, partialData}, nil), pkID, ""},
		{"ignore_data_and_all_trailing_packets", bytes.Join([][]byte{pk, newPacket(18, []byte{255}), pkOther, badHeader}, nil), pkID, ""},
		{"ignore_duplicate_after_first_data", bytes.Join([][]byte{pub, newPacket(9, nil), secret}, nil), rsaKnownID, ""},
		{"no_selector_before_first_data", bytes.Join([][]byte{newPacket(9, nil), pk}, nil), "", noKey},
		{"incomplete_data_length", bytes.Join([][]byte{pk, {0xd2, 255, 0, 0}}, nil), "", corrupt},
		{"incomplete_two_octet_data_length", bytes.Join([][]byte{pk, {0xd2, 192}}, nil), "", corrupt},
		{"oversized_definite_data_chunk", bytes.Join([][]byte{pk, {0xd2, 255, 1, 0, 0, 1}}, nil), "", corrupt},
		{"oversized_partial_data_chunk", bytes.Join([][]byte{pk, {0xd2, 249}}, nil), "", corrupt},
		{"old_indeterminate_length_is_invalid", bytes.Join([][]byte{pk, pgpRFCFrame(9, nil, "context")}, nil), "", corrupt},
		{"duplicate_public_subkeys", bytes.Join([][]byte{pub, pub2}, nil), "", many},
		{"duplicate_public_and_secret_subkeys", bytes.Join([][]byte{pub, secret}, nil), "", many},
		{"duplicate_pkesk", bytes.Join([][]byte{pk, pkOther}, nil), "", many},
		{"duplicate_pkesk_before_data", bytes.Join([][]byte{pk, pkOther, partialData}, nil), "", many},
		{"mixed_singletons", bytes.Join([][]byte{pub, pk}, nil), "", corrupt},
		{"mixed_singletons_other_order", bytes.Join([][]byte{pk, secret}, nil), "", corrupt},
		{"mixed_duplicate_subkey_precedence", bytes.Join([][]byte{pub, pk, secret}, nil), "", many},
		{"mixed_duplicate_pkesk_precedence", bytes.Join([][]byte{pk, pub, pkOther}, nil), "", many},
		{"parse_failure_beats_duplicate_subkeys", bytes.Join([][]byte{pub, secret, badHeader}, nil), "", corrupt},
		{"parse_failure_beats_duplicate_pkesk", bytes.Join([][]byte{pk, pkOther, badHeader}, nil), "", corrupt},
		{"parse_failure_beats_mixed_sanity", bytes.Join([][]byte{pub, pk, newPacket(1, []byte{4})}, nil), "", "Bad error code"},
		{"duplicate_primary_beats_later_parse_failure", bytes.Join([][]byte{primary, secondPrimary, badHeader}, nil), "", many},
		{"malformed_second_primary_header_comes_first", bytes.Join([][]byte{primary, {0xc5, 192}}, nil), "", corrupt},
		{"pkesk_missing_version", newPacket(1, nil), "", corrupt},
		{"pkesk_short_id", newPacket(1, pkBody[:len(pkBody)-1]), "", corrupt},
		{"pkesk_short_id_at_physical_eof", shortDefinite[:len(shortDefinite)-1], "", corrupt},
		{"pkesk_bad_version_beats_missing_id", newPacket(1, []byte{4}), "", "Bad error code"},
		{"subkey_bad_version", newPacket(14, []byte{3}), "", "Only V4 key packets are supported"},
		{"subkey_bad_algorithm", newPacket(14, algorithm(255)), "", "Unknown public-key encryption algorithm"},
		{"subkey_short_mpi", newPacket(14, public[:len(public)-1]), "", corrupt},
		{"unknown_packet_tag", newPacket(11, nil), "", corrupt},
	}
	for _, published := range rsaSelectorPublishedElGamal {
		body := symBase64(t, published.subkey)
		if rsaSelectorFingerprint(body) != published.id {
			t.Fatal("independent fingerprint disagrees with the published ElGamal selector", published.id)
		}
		prefix, err := hex.DecodeString(published.messagePrefix)
		if err != nil {
			t.Fatal(err)
		}
		cases = append(cases,
			struct {
				name   string
				packet []byte
				id     string
				err    string
			}{"published_elgamal_subkey_" + published.id, newPacket(14, body), published.id, ""},
			struct {
				name   string
				packet []byte
				id     string
				err    string
			}{"published_elgamal_recipient_" + published.id, prefix, published.id, ""},
		)
	}
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		const q = "SELECT pgp_key_id($1::bytea)"
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if tc.err != "" {
					for _, prepared := range []bool{false, true} {
						pgpNoLeak(t, p, c, prepared, q, tc.err, tc.packet)
					}
					return
				}
				pgpBoth(t, p, c, r, fixture.Select(q, []string{"pgp_key_id"}, []string{"TEXT"}, [][]any{{tc.id}}, tc.packet))
			})
		}
	})
}
