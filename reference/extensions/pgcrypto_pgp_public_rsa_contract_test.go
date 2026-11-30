package reference_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePgcryptoPGPPublicRSASignatures(t *testing.T) {
	pgcryptoCase(t, false, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, r, s) }
		missing := []struct{ q, name, args string }{
			{"SELECT pgp_pub_encrypt('message','\\x01')", "pgp_pub_encrypt", "unknown, unknown"},
			{"SELECT pgp_pub_encrypt('message','key'::text)", "pgp_pub_encrypt", "unknown, text"},
			{"SELECT pgp_pub_decrypt('\\x01'::bytea,'\\x02'::bytea, '\\x03'::bytea)", "pgp_pub_decrypt", "bytea, bytea, bytea"},
			{"SELECT pgp_pub_decrypt_bytea('\\x01'::bytea)", "pgp_pub_decrypt_bytea", "bytea"},
			{"SELECT pgp_pub_encrypt_text('message','\\x01'::bytea)", "pgp_pub_encrypt_text", "unknown, bytea"},
			{"SELECT pgp_pub_decrypt_text('\\x01'::bytea,'\\x02'::bytea)", "pgp_pub_decrypt_text", "bytea, bytea"},
			{"SELECT pgp_key_id_w('\\x01'::bytea)", "pgp_key_id_w", "bytea"},
			{"SELECT pgp_key_id('key'::text)", "pgp_key_id", "text"},
			{`SELECT pgcrypto_part.pgp_key_id('\x01'::bytea)`, "pgcrypto_part.pgp_key_id", "bytea"},
			{`SELECT pgp_pub_encrypt('message'::text, pubkey => '\x01'::bytea)`, "pgp_pub_encrypt", "text, pubkey => bytea"},
			{`SELECT public.pgp_key_id(packet => '\x01'::bytea)`, "public.pgp_key_id", "packet => bytea"},
		}
		absent := missing[0]
		run(extensionMissing(absent.q, absent.name, absent.args))
		run(fixture.Exec("CREATE SCHEMA pgcrypto_part", 0))
		run(fixture.Exec("CREATE EXTENSION pgcrypto SCHEMA pgcrypto_part", 0))
		ids := func(schema string) map[string]int64 {
			t.Helper()
			type declaration struct {
				result      int64
				vol, source string
			}
			want := map[string]declaration{
				"pgp_pub_encrypt(text,bytea)":                  {17, "v", "pgp_pub_encrypt_text"},
				"pgp_pub_encrypt(text,bytea,text)":             {17, "v", "pgp_pub_encrypt_text"},
				"pgp_pub_encrypt_bytea(bytea,bytea)":           {17, "v", "pgp_pub_encrypt_bytea"},
				"pgp_pub_encrypt_bytea(bytea,bytea,text)":      {17, "v", "pgp_pub_encrypt_bytea"},
				"pgp_pub_decrypt(bytea,bytea)":                 {25, "i", "pgp_pub_decrypt_text"},
				"pgp_pub_decrypt(bytea,bytea,text)":            {25, "i", "pgp_pub_decrypt_text"},
				"pgp_pub_decrypt(bytea,bytea,text,text)":       {25, "i", "pgp_pub_decrypt_text"},
				"pgp_pub_decrypt_bytea(bytea,bytea)":           {17, "i", "pgp_pub_decrypt_bytea"},
				"pgp_pub_decrypt_bytea(bytea,bytea,text)":      {17, "i", "pgp_pub_decrypt_bytea"},
				"pgp_pub_decrypt_bytea(bytea,bytea,text,text)": {17, "i", "pgp_pub_decrypt_bytea"},
				"pgp_key_id(bytea)":                            {25, "i", "pgp_key_id_w"},
			}
			const q = `SELECT p.oid::bigint,p.oid::regprocedure::text,p.prorettype::bigint,
				p.provolatile,p.prosrc,p.probin,p.proparallel,p.prokind,p.proisstrict,p.proretset,
				p.pronargdefaults,p.proargnames IS NULL,r.rolname
				FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner
				WHERE n.nspname=$1 AND p.proname IN
				('pgp_pub_encrypt','pgp_pub_encrypt_bytea','pgp_pub_decrypt','pgp_pub_decrypt_bytea','pgp_key_id')`
			rows, err := c.QueryContext(p.Ctx, q, schema)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			owner := "postgres"
			if pg {
				owner = "stuntgres"
			}
			seen, used := map[string]int64{}, map[int64]bool{}
			for rows.Next() {
				var id, result int64
				var signature, vol, src, bin, parallel, kind, who string
				var strict, set, noNames bool
				var defaults int
				if err := rows.Scan(&id, &signature, &result, &vol, &src, &bin, &parallel, &kind, &strict, &set, &defaults, &noNames, &who); err != nil {
					t.Fatal(err)
				}
				signature = strings.TrimPrefix(signature, schema+".")
				d, ok := want[signature]
				if !ok || id <= 0 || used[id] || seen[signature] != 0 || result != d.result || vol != d.vol || src != d.source || bin != "$libdir/pgcrypto" || parallel != "s" || kind != "f" || !strict || set || defaults != 0 || !noNames || who != owner {
					t.Fatal("unexpected RSA declaration", signature, id, result, vol, src, bin, parallel, kind, strict, set, defaults, noNames, who)
				}
				seen[signature], used[id] = id, true
			}
			if err := rows.Err(); err != nil || len(seen) != len(want) {
				t.Fatal("incomplete RSA declaration bag", seen, err)
			}
			rows.Close()
			for signature, id := range seen {
				var n int
				err := c.QueryRowContext(p.Ctx, `SELECT count(*) FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid
					WHERE e.extname='pgcrypto' AND d.refclassid=3079 AND d.classid=1255 AND d.objid=$1 AND d.deptype='e'
					AND d.objsubid=0 AND d.refobjsubid=0`, id).Scan(&n)
				if err != nil || n != 1 {
					t.Fatal("RSA declaration membership", signature, n, err)
				}
			}
			return seen
		}
		before := ids("pgcrypto_part")
		pgpBoth(t, p, c, r, fixture.Select("SELECT pgcrypto_part.pgp_key_id(NULL::bytea)",
			[]string{"pgp_key_id"}, []string{"TEXT"}, [][]any{{nil}}))
		run(fixture.Exec("ALTER EXTENSION pgcrypto SET SCHEMA public", 0))
		after := ids("public")
		for signature, id := range before {
			if after[signature] != id {
				t.Fatal("relocation changed declaration identity", signature)
			}
		}
		for _, entry := range missing[1:] {
			s := extensionMissing(entry.q, entry.name, entry.args)
			run(s)
			s = fixture.Prepared(s)
			s.ErrorStage = "prepare"
			run(s)
		}
	})
}

func TestReferencePgcryptoPGPPublicRSAInstallCollision(t *testing.T) {
	pgcryptoCase(t, false, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, r, s) }
		for _, q := range []string{
			"CREATE USER pgcrypto_owner",
			"CREATE SCHEMA pgcrypto_part",
			"ALTER SCHEMA pgcrypto_part OWNER TO pgcrypto_owner",
			"SET SESSION AUTHORIZATION pgcrypto_owner",
			"CREATE FUNCTION pgcrypto_part.pgp_pub_encrypt_bytea(bytea,bytea) RETURNS bytea LANGUAGE SQL IMMUTABLE AS $$SELECT $1$$",
			"RESET SESSION AUTHORIZATION",
		} {
			run(fixture.Exec(q, 0))
		}
		var original int64
		if err := c.QueryRowContext(p.Ctx, "SELECT 'pgcrypto_part.pgp_pub_encrypt_bytea(bytea,bytea)'::regprocedure::oid::bigint").Scan(&original); err != nil || original <= 0 {
			t.Fatal("preexisting user routine identity", original, err)
		}
		const collisionContext = `SQL statement "CREATE FUNCTION pgp_pub_encrypt_bytea(bytea, bytea)
RETURNS bytea
AS '$libdir/pgcrypto', 'pgp_pub_encrypt_bytea'
LANGUAGE C STRICT PARALLEL SAFE"
extension script file "pgcrypto--1.3.sql", near line 131`
		run(fixture.ImplicitError("CREATE EXTENSION pgcrypto SCHEMA pgcrypto_part", fixture.Diagnostic{
			Code: "42723", Message: `function "pgp_pub_encrypt_bytea" already exists with same argument types`,
			Context: collisionContext,
		}))
		run(fixture.Select("SELECT count(*) FROM pg_extension WHERE extname='pgcrypto'",
			[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}))
		run(fixture.Select(`SELECT p.oid::bigint AS oid,r.rolname FROM pg_proc p
			JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner
			WHERE n.nspname='pgcrypto_part'`,
			[]string{"oid", "rolname"}, []string{"INT8", "NAME"}, [][]any{{original, "pgcrypto_owner"}}))
		run(fixture.Select(`SELECT count(*) FROM pg_depend
			WHERE classid=1255 AND objid=$1 AND refclassid=3079 AND deptype='e'`,
			[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}, original))
		pgpBoth(t, p, c, r, fixture.Select(`SELECT pgcrypto_part.pgp_pub_encrypt_bytea('\x2a'::bytea,'\x'::bytea)`,
			[]string{"pgp_pub_encrypt_bytea"}, []string{"BYTEA"}, [][]any{{"*"}}))
	})
}

func TestReferencePgcryptoPGPPublicRSADiagnostics(t *testing.T) {
	f := rsaFixtures(t)
	pk, tail, err := pgpRFCRead(f.message, false)
	if err != nil || pk.tag != 1 {
		t.Fatal("released RSA session packet", err)
	}
	wrongID := bytes.Clone(pk.body)
	wrongID[8] ^= 1
	wrongMessage := append(pgpRFCFrame(1, wrongID, ""), tail...)
	tampered := bytes.Clone(f.message)
	tampered[len(tampered)-1] ^= 1
	primary := pgpRFCFrame(6, []byte{4}, "")
	publicSubkey := pgpRFCFrame(14, f.subkey(t, false), "")
	multiple := append(bytes.Clone(publicSubkey), publicSubkey...)
	signOnly := bytes.Clone(f.subkey(t, false))
	signOnly[5] = 3
	const (
		decrypt = "SELECT pgp_pub_decrypt($1::bytea,$2::bytea)"
		encrypt = "SELECT pgp_pub_encrypt($1::text,$2::bytea)"

		encryptOptions = "SELECT pgp_pub_encrypt($1::text,$2::bytea,$3::text)"
	)
	// A 40-octet modulus cannot hold a padded 256-bit session key.
	small := rsaTestAppendMPI([]byte{4, 0, 0, 0, 1, 1}, new(big.Int).SetBytes(bytes.Repeat([]byte{0xc5}, 40)))
	smallPublic := pgpRFCFrame(14, rsaTestAppendMPI(small, big.NewInt(65537)), "")
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		for _, tc := range []struct {
			name, q, message string
			args             []any
		}{
			{"wrong_recipient", decrypt, "Wrong key", []any{wrongMessage, f.secret}},
			{"bad_protection", decrypt, "Wrong key or corrupt data", []any{tampered, f.secret}},
			{"public_for_decrypt", decrypt, "Cannot decrypt with public key", []any{f.message, f.public}},
			{"secret_for_encrypt", encrypt, "Refusing to encrypt with secret key", []any{"message", f.secret}},
			{"primary_only", encrypt, "No encryption key found", []any{"message", primary}},
			{"sign_only", encrypt, "No encryption key found", []any{"message", pgpRFCFrame(14, signOnly, "")}},
			{"multiple_encryption_subkeys", encrypt, "Several subkeys not supported", []any{"message", multiple}},
			{"bad_options_before_key", "SELECT pgp_pub_decrypt($1::bytea,$2::bytea,$3::text,$4::text)", "Illegal argument to function", []any{[]byte{0}, []byte{0}, "", "unknown=1"}},
			{"key_before_message", decrypt, "Cannot decrypt with public key", []any{[]byte{0}, f.public}},
			{"cipher_option", encryptOptions, "Unsupported cipher algorithm", []any{"message", f.public, "cipher-algo=unknown"}},
			{"unavailable_cipher_option", encryptOptions, "Unsupported cipher algorithm", []any{"message", f.public, "cipher-algo=twofish"}},
			{"unavailable_cipher_before_compression", encryptOptions, "Unsupported cipher algorithm", []any{"message", f.public, "cipher-algo=twofish,compress-algo=3"}},
			{"compression_option", encryptOptions, "Unsupported compression algorithm", []any{"message", f.public, "compress-algo=3"}},
			{"small_modulus_before_cipher", encryptOptions, "pgcrypto bug", []any{"message", smallPublic, "cipher-algo=twofish"}},
			{"small_modulus_before_compression", encryptOptions, "pgcrypto bug", []any{"message", smallPublic, "cipher-algo=aes256,compress-algo=3"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, prepared := range []bool{false, true} {
					pgpNoLeak(t, p, c, prepared, tc.q, tc.message, tc.args...)
				}
			})
		}
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, r, s) }
		run(fixture.Exec("BEGIN", 0))
		pgpNoLeak(t, p, c, false, decrypt, "Wrong key", wrongMessage, f.secret)
		run(fixture.ImplicitError("SELECT 1", fixture.Diagnostic{Code: "25P02", Message: "current transaction is aborted, commands ignored until end of transaction block"}))
		run(fixture.Exec("ROLLBACK", 0))
		pgpBoth(t, p, c, r, fixture.Select(decrypt, []string{"pgp_pub_decrypt"}, []string{"TEXT"}, [][]any{{"Secret message."}}, f.message, f.secret))
	})
}

func TestReferencePgcryptoPGPPublicRSANullAndMetadata(t *testing.T) {
	f := rsaFixtures(t)
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		for _, fn := range []struct {
			name, first, result string
			values              []any
			minArity            int
		}{
			{"pgp_pub_encrypt", "text", "BYTEA", []any{"text", f.public, ""}, 2},
			{"pgp_pub_encrypt_bytea", "bytea", "BYTEA", []any{[]byte{0, 255}, f.public, ""}, 2},
			{"pgp_pub_decrypt", "bytea", "TEXT", []any{f.message, f.secret, "", ""}, 2},
			{"pgp_pub_decrypt_bytea", "bytea", "BYTEA", []any{f.message, f.secret, "", ""}, 2},
			{"pgp_key_id", "bytea", "TEXT", []any{f.message}, 1},
		} {
			for n := fn.minArity; n <= len(fn.values); n++ {
				t.Run(fmt.Sprintf("%s_%d", fn.name, n), func(t *testing.T) {
					for _, typed := range []bool{false, true} {
						params := make([]string, n)
						for i, typ := range []string{fn.first, "bytea", "text", "text"}[:n] {
							params[i] = fmt.Sprintf("$%d", i+1)
							if typed {
								params[i] += "::" + typ
							}
						}
						q := "SELECT " + fn.name + "(" + strings.Join(params, ",") + ")"
						for i := range params {
							args := append([]any(nil), fn.values[:n]...)
							args[i] = nil
							if (n == 3 && strings.Contains(fn.name, "encrypt") && i != 2) || (n == 4 && i != 3) {
								args[n-1] = "unknown=1"
							}
							s := fixture.Select(q, []string{fn.name}, []string{fn.result}, [][]any{{nil}}, args...)
							s.CheckMetadata = func(t *testing.T, rows *sql.Rows) { pgpMetadata(t, rows, fn.name, fn.result, false, false) }
							pgpBoth(t, p, c, r, s)
						}
					}
				})
			}
		}
		s := fixture.ImplicitError("SELECT pgp_pub_encrypt($1::text,$2::bytea,($3::integer/$4::integer)::text)", fixture.Diagnostic{Code: "22012", Message: "division by zero"}, nil, f.public, 1, 0)
		s.SelectRows = true
		pgpBoth(t, p, c, r, s)
		pgpBoth(t, p, c, r, fixture.Select("SELECT pgp_pub_decrypt($1,$2)", []string{"pgp_pub_decrypt"}, []string{"TEXT"}, [][]any{{"Secret message."}}, f.message, f.secret))
	})
}
