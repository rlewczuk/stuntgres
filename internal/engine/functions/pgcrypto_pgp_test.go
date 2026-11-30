package functions

import (
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func pgpEvaluationCall(t *testing.T, name string, options ...string) Pgcrypto {
	t.Helper()
	types := formatUnitTypes()
	text, bytea := types[sqltype.Text], types[sqltype.Bytea]
	data, key := sqltype.String(text, "message"), sqltype.String(text, "password")
	if name == "pgp_sym_encrypt_bytea" || name == "pgp_pub_encrypt_bytea" {
		data, _ = sqltype.Binary(bytea, "message")
	}
	if name == "pgp_pub_encrypt" || name == "pgp_pub_encrypt_bytea" {
		key, _ = sqltype.Binary(bytea, pgpEntropyPublicKey(t))
	}
	args := []pgcryptoRandomArgument{
		{Info: expr.Info{Usage: data.Type().Usage()}, value: data},
		{Info: expr.Info{Usage: key.Type().Usage()}, value: key},
	}
	if len(options) != 0 {
		args = append(args, pgcryptoRandomArgument{Info: expr.Info{Usage: text.Usage()}, value: sqltype.String(text, options[0])})
	}
	call, err := newPgcrypto(expr.Info{Usage: bytea.Usage()}, name, unitArgs(args))
	if err != nil {
		t.Fatal(err)
	}
	return call
}

func pgpEntropyPublicKey(t *testing.T) string {
	t.Helper()
	// The RSA public parameters from RFC 7515 Appendix A.2.1, encoded as
	// a standalone V4 OpenPGP encryption subkey (tag 14).
	const n = "ofgWCuLjybRlzo0tZWJjNiuSfb4p4fAkd_wWJcyQoTbji9k0l8W26mPddx" +
		"HmfHQp-Vaw-4qPCJrcS2mJPMEzP1Pt0Bm4d4QlL-yRT-SFd2lZS-pCgNMs" +
		"D1W_YpRPEwOWvG6b32690r2jZ47soMZo9wGzjb_7OMg0LOL-bSf63kpaSH" +
		"SXndS5z5rexMdbBYUsLA9e-KXBdQOS-UTo7WTBEMa2R2CapHg665xsmtdV" +
		"MTBQY4uDZlxvb3qCo5ZwKh9kG4LT6_I5IhlJH7aGhyxXFvUK-DWNmoudF8" +
		"NAco9_h9iaGNj8q2ethFkMLs91kzk2PAcDTW9gb54h4FRWyuXpoQ"
	modulus, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil || len(modulus) != 256 {
		t.Fatal("RSA fixture modulus", len(modulus), err)
	}
	// New-format header with 269-byte length, V4/timestamp/RSA, then
	// 2048-bit modulus and 17-bit exponent (65537).
	return "\xce\xc0\x4d\x04\x00\x00\x00\x00\x01\x08\x00" + string(modulus) + "\x00\x11\x01\x00\x01"
}

func TestPgcryptoPGPEntropy(t *testing.T) {
	for _, name := range []string{"pgp_sym_encrypt", "pgp_sym_encrypt_bytea"} {
		for _, options := range []string{"s2k-count=1024", "unknown=1"} {
			for nullIndex := range 3 {
				call := pgpEvaluationCall(t, name, options)
				child := call.Args[nullIndex].(pgcryptoRandomArgument)
				child.value = sqltype.Null(child.value.Type())
				call.Args[nullIndex] = child
				ctx := &pgcryptoRandomContext{Context: context.Background()}
				value, err := call.Eval(ctx)
				if err != nil || !value.IsNull() || value.Type() != call.Usage.Type || len(ctx.requests) != 0 || !reflect.DeepEqual(ctx.order, []int{0, 0, 0}) {
					t.Fatal("strict PGP NULL entropy/demand", err, ctx.requests, ctx.order)
				}
			}
		}
		for _, options := range []string{"unknown=1", "s2k-count=1023", "cipher-algo=twofish", "compress-algo=3"} {
			call := pgpEvaluationCall(t, name, options)
			ctx := &pgcryptoRandomContext{Context: context.Background()}
			value, err := call.Eval(ctx)
			if err == nil || value.Type() != nil || len(ctx.requests) != 0 {
				t.Fatal("invalid PGP operation requested entropy", err, ctx.requests)
			}
		}
		call := pgpEvaluationCall(t, name, "s2k-count=1024")
		initialPlan := call.Plan
		ctx := &pgcryptoRandomContext{Context: context.Background(), fill: 7}
		value, err := call.Eval(ctx)
		if err != nil || value.Type() != call.Usage.Type || value.IsNull() || !reflect.DeepEqual(ctx.requests, []int{25}) || call.Plan != initialPlan {
			t.Fatal("PGP execution entropy/signature retention", err, ctx.requests)
		}
		if err := call.Validate(); err != nil {
			t.Fatal(err)
		}
		child := call.Args[1].(pgcryptoRandomArgument)
		child.value = sqltype.String(child.value.Type(), "")
		call.Args[1] = child
		ctx = &pgcryptoRandomContext{Context: context.Background()}
		value, err = call.Eval(ctx)
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != "39000" || diagnostic.Message != "Illegal argument to function" || value.Type() != nil || len(ctx.requests) != 0 {
			t.Fatal("empty password entropy", err, ctx.requests)
		}
	}
	for _, name := range []string{"pgp_pub_encrypt", "pgp_pub_encrypt_bytea"} {
		t.Run(name, func(t *testing.T) {
			for _, options := range [][]string{nil, {"sess-key=0"}} {
				call := pgpEvaluationCall(t, name, options...)
				plan := call.Plan
				ctx := &pgcryptoRandomContext{Context: context.Background(), fill: 7}
				value, err := call.Eval(ctx)
				if err != nil || value.Type() != call.Usage.Type || value.IsNull() || len(ctx.requests) == 0 || len(ctx.order) != len(call.Args) || call.Plan != plan {
					t.Fatal("RSA encryption did not use execution entropy", err, ctx.requests, ctx.order)
				}
				if err := call.Validate(); err != nil {
					t.Fatal(err)
				}
			}
			for _, tc := range []struct {
				options string
				want    string
			}{
				{"", "No encryption key found"},
				{"unknown=1", "Illegal argument to function"},
			} {
				call := pgpEvaluationCall(t, name, tc.options)
				key := call.Args[1].(pgcryptoRandomArgument)
				key.value, _ = sqltype.Binary(key.value.Type(), "")
				call.Args[1] = key
				ctx := &pgcryptoRandomContext{Context: context.Background()}
				value, err := call.Eval(ctx)
				var diagnostic *sqlstate.Error
				if !errors.As(err, &diagnostic) || diagnostic.Code != "39000" || diagnostic.Message != tc.want || value.Type() != nil || len(ctx.requests) != 0 {
					t.Fatal("invalid RSA encryption admitted entropy", err, ctx.requests)
				}
				for i, arg := range call.Args {
					child := arg.(pgcryptoRandomArgument)
					child.value = sqltype.Null(child.value.Type())
					call.Args[i] = child
					ctx := &pgcryptoRandomContext{Context: context.Background()}
					value, err := call.Eval(ctx)
					call.Args[i] = arg
					if err != nil || !value.IsNull() || value.Type() != call.Usage.Type || len(ctx.requests) != 0 || len(ctx.order) != len(call.Args) {
						t.Fatal("strict RSA encryption NULL entropy/demand", i, err, ctx.requests, ctx.order)
					}
				}
			}
		})
	}
}

func TestPgcryptoPGPSecurity(t *testing.T) {
	for _, name := range []string{"pgp_sym_encrypt", "pgp_sym_encrypt_bytea", "pgp_pub_encrypt", "pgp_pub_encrypt_bytea"} {
		t.Run(name, func(t *testing.T) {
			call := pgpEvaluationCall(t, name, "s2k-count=1024")
			first := call.Args[0].(pgcryptoRandomArgument)
			first.value = sqltype.Null(first.value.Type())
			call.Args[0] = first
			last := call.Args[2].(pgcryptoRandomArgument)
			last.failure = errors.New("demanded child error")
			call.Args[2] = last
			ctx := &pgcryptoRandomContext{Context: context.Background()}
			value, err := call.Eval(ctx)
			if !errors.Is(err, last.failure) || value.Type() != nil || len(ctx.requests) != 0 || len(ctx.order) != 3 {
				t.Fatal("strict NULL suppressed demanded error", err)
			}
			call = pgpEvaluationCall(t, name, "s2k-count=1024")
			ctx = &pgcryptoRandomContext{Context: context.Background(), failure: errors.New("source failed")}
			value, err = call.Eval(ctx)
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || diagnostic.Code != "XX000" || diagnostic.Message != "could not generate a random number" || value.Type() != nil || len(ctx.requests) == 0 {
				t.Fatal("entropy error publication", err)
			}
			canceled, cancel := context.WithCancel(context.Background())
			ctx = &pgcryptoRandomContext{Context: canceled, cancel: cancel}
			value, err = call.Eval(ctx)
			if !errors.Is(err, context.Canceled) || value.Type() != nil || len(ctx.requests) == 0 {
				t.Fatal("entropy cancellation ownership", err)
			}
		})
	}
}

func TestPgcryptoPGPResolution(t *testing.T) {
	types := formatUnitTypes()
	for _, tc := range []struct {
		name   string
		ids    []sqltype.ID
		result sqltype.ID
	}{
		{"pgp_sym_encrypt", []sqltype.ID{sqltype.Text, sqltype.Text}, sqltype.Bytea},
		{"pgp_sym_encrypt", []sqltype.ID{sqltype.Text, sqltype.Text, sqltype.Text}, sqltype.Bytea},
		{"pgp_sym_decrypt", []sqltype.ID{sqltype.Bytea, sqltype.Text}, sqltype.Text},
		{"pgp_sym_decrypt", []sqltype.ID{sqltype.Bytea, sqltype.Text, sqltype.Text}, sqltype.Text},
		{"pgp_sym_encrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Text}, sqltype.Bytea},
		{"pgp_sym_encrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Text, sqltype.Text}, sqltype.Bytea},
		{"pgp_sym_decrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Text}, sqltype.Bytea},
		{"pgp_sym_decrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Text, sqltype.Text}, sqltype.Bytea},
		{"pgp_pub_encrypt", []sqltype.ID{sqltype.Text, sqltype.Bytea}, sqltype.Bytea},
		{"pgp_pub_encrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Bytea}, sqltype.Bytea},
		{"pgp_pub_encrypt", []sqltype.ID{sqltype.Text, sqltype.Bytea, sqltype.Text}, sqltype.Bytea},
		{"pgp_pub_encrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Bytea, sqltype.Text}, sqltype.Bytea},
		{"pgp_pub_decrypt", []sqltype.ID{sqltype.Bytea, sqltype.Bytea}, sqltype.Text},
		{"pgp_pub_decrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Bytea}, sqltype.Bytea},
		{"pgp_pub_decrypt", []sqltype.ID{sqltype.Bytea, sqltype.Bytea, sqltype.Text}, sqltype.Text},
		{"pgp_pub_decrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Bytea, sqltype.Text}, sqltype.Bytea},
		{"pgp_pub_decrypt", []sqltype.ID{sqltype.Bytea, sqltype.Bytea, sqltype.Text, sqltype.Text}, sqltype.Text},
		{"pgp_pub_decrypt_bytea", []sqltype.ID{sqltype.Bytea, sqltype.Bytea, sqltype.Text, sqltype.Text}, sqltype.Bytea},
		{"pgp_key_id", []sqltype.ID{sqltype.Bytea}, sqltype.Text},
	} {
		args := make([]Argument, len(tc.ids))
		for i, id := range tc.ids {
			args[i].Usage = types[id].Usage()
		}
		s, got := resolvePgcrypto(tc.name, args, pgcryptoUnitTypes(types))
		if got != Resolved || s.Result != tc.result || s.Count != len(args) {
			t.Fatal("PGP formal resolution", tc.name, got)
		}
		for i, id := range tc.ids {
			if s.Inputs[i] != id {
				t.Fatal("PGP formal type", i)
			}
		}
	}
}
