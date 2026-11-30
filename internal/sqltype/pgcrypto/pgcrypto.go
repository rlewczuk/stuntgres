// Package pgcrypto implements the pgcrypto extension family on top of sqltype values.
package pgcrypto

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"fmt"
	"hash"
	"unicode/utf8"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// PgcryptoPlan records only the admitted SQL signature, never a frame's algorithm.
type PgcryptoPlan struct {
	name      string
	result    sqltype.Usage
	input     sqltype.ID
	count     int
	arguments [4]sqltype.ID
}

// PgcryptoSignature is the checked, allocation-free formal recipe shared by
// binding, evaluation and retained-expression validation.
type PgcryptoSignature struct {
	Inputs [4]sqltype.ID
	Count  int
	Result sqltype.ID
	SQL    string
}

func SelectPgcryptoSignature(name string, count int, binary bool) (PgcryptoSignature, bool) {
	s := PgcryptoSignature{Result: sqltype.Bytea}
	switch name {
	case "digest":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Text, sqltype.Text}, 2, "25,25"
		if binary {
			s.Inputs[0], s.SQL = sqltype.Bytea, "17,25"
		}
	case "hmac":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Text, sqltype.Text, sqltype.Text}, 3, "25,25,25"
		if binary {
			s.Inputs[0], s.Inputs[1], s.SQL = sqltype.Bytea, sqltype.Bytea, "17,17,25"
		}
	case "crypt":
		s.Inputs, s.Count, s.Result, s.SQL = [4]sqltype.ID{sqltype.Text, sqltype.Text}, 2, sqltype.Text, "25,25"
	case "gen_salt":
		s.Inputs, s.Count, s.Result, s.SQL = [4]sqltype.ID{sqltype.Text}, 1, sqltype.Text, "25"
		if count == 2 {
			s.Inputs[1], s.Count, s.SQL = sqltype.Int4, 2, "25,23"
		}
	case "encrypt", "decrypt":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Bytea, sqltype.Bytea, sqltype.Text}, 3, "17,17,25"
	case "encrypt_iv", "decrypt_iv":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Bytea, sqltype.Bytea, sqltype.Bytea, sqltype.Text}, 4, "17,17,17,25"
	case "gen_random_bytes":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Int4}, 1, "23"
	case "gen_random_uuid":
		s.Result = sqltype.UUID
	case "fips_mode":
		s.Result = sqltype.Bool
	case "armor":
		s.Inputs, s.Count, s.Result, s.SQL = [4]sqltype.ID{sqltype.Bytea}, 1, sqltype.Text, "17"
		if count == 3 {
			s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Bytea, 1009, 1009}, 3, "17,1009,1009"
		}
	case "dearmor":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Text}, 1, "25"
	case "pgp_sym_encrypt", "pgp_sym_decrypt", "pgp_sym_encrypt_bytea", "pgp_sym_decrypt_bytea":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Text, sqltype.Text}, 2, "25,25"
		if name != "pgp_sym_encrypt" {
			s.Inputs[0], s.SQL = sqltype.Bytea, "17,25"
		}
		if name == "pgp_sym_decrypt" {
			s.Result = sqltype.Text
		}
		if count == 3 {
			s.Inputs[2], s.Count = sqltype.Text, 3
			if name != "pgp_sym_encrypt" {
				s.SQL = "17,25,25"
			} else {
				s.SQL = "25,25,25"
			}
		}
	case "pgp_pub_encrypt":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Text, sqltype.Bytea}, 2, "25,17"
		if count == 3 {
			s.Inputs[2], s.Count, s.SQL = sqltype.Text, 3, "25,17,25"
		}
	case "pgp_pub_encrypt_bytea", "pgp_pub_decrypt", "pgp_pub_decrypt_bytea":
		s.Inputs, s.Count, s.SQL = [4]sqltype.ID{sqltype.Bytea, sqltype.Bytea}, 2, "17,17"
		if name == "pgp_pub_decrypt" {
			s.Result = sqltype.Text
		}
		if count == 3 {
			s.Inputs[2], s.Count, s.SQL = sqltype.Text, 3, "17,17,25"
		}
		if count == 4 && name != "pgp_pub_encrypt_bytea" {
			s.Inputs[2], s.Inputs[3], s.Count, s.SQL = sqltype.Text, sqltype.Text, 4, "17,17,25,25"
		}
	case "pgp_key_id":
		s.Inputs, s.Count, s.Result, s.SQL = [4]sqltype.ID{sqltype.Bytea}, 1, sqltype.Text, "17"
	default:
		return PgcryptoSignature{}, false
	}
	return s, count == s.Count
}

func BindPgcrypto(name string, result sqltype.Usage, args ...sqltype.Usage) (PgcryptoPlan, error) {
	binary := len(args) > 0 && args[0].Type != nil && args[0].Type.ID() == sqltype.Bytea
	s, ok := SelectPgcryptoSignature(name, len(args), binary)
	if !ok || result.Type == nil || result.Type.ID() != s.Result {
		return PgcryptoPlan{}, fmt.Errorf("invalid crypto signature")
	}
	p := PgcryptoPlan{name: name, result: result, count: s.Count, arguments: s.Inputs}
	for i, arg := range args {
		if arg.Type == nil || arg.Type.ID() != s.Inputs[i] {
			return PgcryptoPlan{}, fmt.Errorf("invalid crypto argument")
		}
	}
	if s.Count != 0 {
		p.input = s.Inputs[0]
	}
	return p, nil
}

func (p PgcryptoPlan) Signature() PgcryptoSignature {
	s, _ := SelectPgcryptoSignature(p.name, p.count, p.input == sqltype.Bytea)
	return s
}

func (p PgcryptoPlan) Name() string { return p.name }

func cryptoAlgorithm(raw string) string {
	end := min(len(raw), 63)
	for end < len(raw) && end > 0 && !utf8.RuneStart(raw[end]) {
		end--
	}
	upper := false
	for i := range end {
		if raw[i] >= 'A' && raw[i] <= 'Z' {
			upper = true
			break
		}
	}
	if !upper {
		return raw[:end]
	}
	var folded [63]byte
	for i := range end {
		c := raw[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		folded[i] = c
	}
	return string(folded[:end])
}

func cryptoHash(name string) (func() hash.Hash, int) {
	switch name {
	case "md5":
		return md5.New, md5.BlockSize
	case "sha1", "sha-1":
		return sha1.New, sha1.BlockSize
	case "sha224", "sha-224":
		return sha256.New224, sha256.BlockSize
	case "sha256", "sha-256", "sha2-256":
		return sha256.New, sha256.BlockSize
	case "sha384", "sha-384":
		return sha512.New384, sha512.BlockSize
	case "sha512", "sha-512":
		return sha512.New, sha512.BlockSize
	}
	return nil, 0
}

func (p PgcryptoPlan) Evaluate(ctx context.Context, notice func(sqlstate.Error), checkBuiltin func() error, values ...sqltype.Value) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	null, err := p.validateValues(values)
	if err != nil {
		return sqltype.Value{}, err
	}
	if null {
		return sqltype.Null(p.result.Type), nil
	}
	if p.name == "armor" {
		return p.evaluateArmor(ctx, values)
	}
	if p.name == "dearmor" {
		text, err := values[0].Text()
		if err != nil {
			return sqltype.Value{}, err
		}
		data, err := pgcryptoDearmor(ctx, text)
		if err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.Binary(p.result.Type, data)
	}
	switch p.name {
	case "pgp_key_id":
		input, err := values[0].Binary()
		if err != nil {
			return sqltype.Value{}, err
		}
		id, err := pgpKeyID(ctx, input)
		if err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.String(p.result.Type, id), nil
	case "pgp_sym_decrypt", "pgp_sym_decrypt_bytea", "pgp_pub_decrypt", "pgp_pub_decrypt_bytea":
		call, _, err := p.PreparePGP(ctx, values...)
		if err != nil {
			return sqltype.Value{}, err
		}
		text, err := pgpDecrypt(ctx, call)
		if err != nil {
			return sqltype.Value{}, err
		}
		if call.binary {
			return sqltype.Binary(p.result.Type, text)
		}
		return sqltype.String(p.result.Type, text), nil
	}
	count := p.count
	if p.name == "crypt" {
		if checkBuiltin != nil {
			if err := checkBuiltin(); err != nil {
				return sqltype.Value{}, err
			}
		}
		password, err := values[0].Text()
		if err != nil {
			return sqltype.Value{}, err
		}
		salt, err := values[1].Text()
		if err != nil {
			return sqltype.Value{}, err
		}
		hash, err := pgcryptoCrypt(ctx, notice, password, salt)
		if err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.String(p.result.Type, hash), nil
	}
	switch p.name {
	case "gen_salt", "gen_random_bytes", "gen_random_uuid", "fips_mode", "pgp_sym_encrypt", "pgp_sym_encrypt_bytea", "pgp_pub_encrypt", "pgp_pub_encrypt_bytea":
		return sqltype.Value{}, fmt.Errorf("%s requires an execution provider", p.name)
	}
	algorithm, err := values[count-1].Text()
	if err != nil {
		return sqltype.Value{}, err
	}
	name := cryptoAlgorithm(algorithm)
	if p.name == "encrypt" || p.name == "decrypt" || p.name == "encrypt_iv" || p.name == "decrypt_iv" {
		data, err := values[0].Binary()
		if err != nil {
			return sqltype.Value{}, err
		}
		key, err := values[1].Binary()
		if err != nil {
			return sqltype.Value{}, err
		}
		var iv string
		if count == 4 {
			iv, err = values[2].Binary()
			if err != nil {
				return sqltype.Value{}, err
			}
		}
		output, err := pgcryptoRaw(ctx, p.name, data, key, iv, name)
		if err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.Binary(p.result.Type, output)
	}
	newHash, blockSize := cryptoHash(name)
	if newHash == nil {
		return sqltype.Value{}, sqlstate.New("22023", fmt.Sprintf("Cannot use \"%s\": No such hash algorithm", name))
	}
	raw := func(v sqltype.Value) (string, error) {
		if p.input == sqltype.Bytea {
			return v.Binary()
		}
		return v.Text()
	}
	data, err := raw(values[0])
	if err != nil {
		return sqltype.Value{}, err
	}
	var digest hash.Hash
	var scratch [4096]byte
	if p.name == "hmac" {
		key, err := raw(values[1])
		if err != nil {
			return sqltype.Value{}, err
		}
		var effective [sha512.BlockSize]byte
		var size int
		if len(key) > blockSize {
			digest = newHash()
			if err := sqltype.WriteHashString(ctx, digest, key, &scratch, 0); err != nil {
				return sqltype.Value{}, err
			}
			size = len(digest.Sum(effective[:0]))
		} else {
			size = copy(effective[:], key)
		}
		digest = hmac.New(newHash, effective[:size])
	} else {
		digest = newHash()
	}
	if err := sqltype.WriteHashString(ctx, digest, data, &scratch, 0); err != nil {
		return sqltype.Value{}, err
	}
	var sum [sha512.Size]byte
	bytes := digest.Sum(sum[:0])
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Binary(p.result.Type, string(bytes))
}

func (p PgcryptoPlan) validateValues(values []sqltype.Value) (bool, error) {
	if len(values) != p.count {
		return false, fmt.Errorf("invalid crypto values")
	}
	null := false
	for i, value := range values {
		if value.Type() == nil || value.Type().ID() != p.arguments[i] {
			return false, fmt.Errorf("invalid crypto value type")
		}
		null = null || value.IsNull()
	}
	return null, nil
}

// PrepareRandomBytes checks the SQL count before any allocation or entropy.
func (p PgcryptoPlan) PrepareRandomBytes(values ...sqltype.Value) (int, bool, error) {
	if p.name != "gen_random_bytes" {
		return 0, false, fmt.Errorf("invalid random bytes plan")
	}
	null, err := p.validateValues(values)
	if err != nil || null {
		return 0, null, err
	}
	count, err := values[0].Integer()
	if err != nil {
		return 0, false, err
	}
	if count < 1 || count > 1024 {
		return 0, false, sqlstate.New("39000", "Length not in range")
	}
	return int(count), false, nil
}

func pgcryptoSaltAlgorithmEqual(raw, lower string) bool {
	if len(raw) != len(lower) {
		return false
	}
	for i := range raw {
		c := raw[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func pgcryptoError(code, message string) error {
	return sqlstate.New(code, message)
}
