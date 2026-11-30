package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func rsaReplaySteps(f rsaFixture) []fixture.Step {
	const (
		textName   = "pgp_pub_decrypt"
		binaryName = "pgp_pub_decrypt_bytea"
	)
	return []fixture.Step{
		fixture.Select("SELECT pgcrypto_part.pgp_key_id($1::bytea)", []string{"pgp_key_id"}, []string{"TEXT"}, [][]any{{rsaKnownID}}, f.message),
		fixture.Select("SELECT pgcrypto_part.pgp_pub_decrypt($1::bytea,$2::bytea)", []string{textName}, []string{"TEXT"}, [][]any{{"Secret message."}}, f.message, f.secret),
		fixture.Select("SELECT pgcrypto_part.pgp_pub_decrypt($1::bytea,$2::bytea,$3::text)", []string{textName}, []string{"TEXT"}, [][]any{{"Secret message."}}, f.message, f.protected, rsaPass),
		fixture.Select("SELECT pgcrypto_part.pgp_pub_decrypt($1::bytea,$2::bytea,$3::text,$4::text)", []string{textName}, []string{"TEXT"}, [][]any{{"Secret message."}}, f.message, f.secret, "", "cipher-algo=aes256"),
		fixture.Select("SELECT pgcrypto_part.pgp_pub_decrypt_bytea($1::bytea,$2::bytea)", []string{binaryName}, []string{"BYTEA"}, [][]any{{"Secret message."}}, f.message, f.secret),
		fixture.Select("SELECT pgcrypto_part.pgp_pub_decrypt_bytea($1::bytea,$2::bytea,$3::text)", []string{binaryName}, []string{"BYTEA"}, [][]any{{"Secret message."}}, f.message, f.protected, rsaPass),
		fixture.Select("SELECT pgcrypto_part.pgp_pub_decrypt_bytea($1::bytea,$2::bytea,$3::text,$4::text)", []string{binaryName}, []string{"BYTEA"}, [][]any{{"Secret message."}}, f.message, f.protected, rsaPass, "cipher-algo=aes256"),
	}
}

func rsaEncryptReplaySteps(f rsaFixture) []fixture.Step {
	return []fixture.Step{
		{Query: "SELECT pgcrypto_part.pgp_pub_encrypt($1::text,$2::bytea)", Args: []any{"held RSA text", f.public}},
		{Query: "SELECT pgcrypto_part.pgp_pub_encrypt($1::text,$2::bytea,$3::text)", Args: []any{"held RSA text", f.public, "cipher-algo=aes256"}},
		{Query: "SELECT pgcrypto_part.pgp_pub_encrypt_bytea($1::bytea,$2::bytea)", Args: []any{[]byte{0, 128, 255}, f.public}},
		{Query: "SELECT pgcrypto_part.pgp_pub_encrypt_bytea($1::bytea,$2::bytea,$3::text)", Args: []any{[]byte{0, 128, 255}, f.public, "cipher-algo=aes256"}},
	}
}

func rsaReplayCipher(t *testing.T, rows *sql.Rows, f rsaFixture, step fixture.Step) {
	t.Helper()
	defer rows.Close()
	name, format, input := "pgp_pub_encrypt_bytea", byte('b'), []byte{0, 128, 255}
	if text, ok := step.Args[0].(string); ok {
		name, format, input = "pgp_pub_encrypt", 't', []byte(text)
	}
	cipher := byte(7)
	if len(step.Args) == 3 {
		cipher = 9
	}
	pgpMetadata(t, rows, name, "BYTEA", false, false)
	var packet []byte
	if !rows.Next() {
		t.Fatal("held RSA encryption returned no row", rows.Err())
	}
	if err := rows.Scan(&packet); err != nil || rows.Next() || rows.Err() != nil {
		t.Fatal("held RSA packet scan", err, rows.Err())
	}
	d := rsaTestOpen(t, f, packet)
	if !bytes.Equal(d.data, input) || d.profile.cipher != cipher || !bytes.Equal(d.formats, []byte{format}) {
		t.Fatal("held RSA packet did not preserve independent wire semantics")
	}
}

func TestReferencePgcryptoPGPPublicRSAControls(t *testing.T) {
	f := rsaFixtures(t)
	pgcryptoCase(t, false, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, r, s) }
		for _, q := range []string{
			"CREATE SCHEMA pgcrypto_part", "CREATE EXTENSION pgcrypto SCHEMA pgcrypto_part",
			fmt.Sprintf(`CREATE TABLE rsa_stored (
				id integer PRIMARY KEY,
				packet bytea DEFAULT pgcrypto_part.pgp_pub_encrypt_bytea('\x0080ff', '\x%x', 'cipher-algo=aes256,compress-algo=2'),
				recipient text GENERATED ALWAYS AS (pgcrypto_part.pgp_key_id(packet)) STORED,
				decoded bytea GENERATED ALWAYS AS (pgcrypto_part.pgp_pub_decrypt_bytea(packet, '\x%x', 'parool')) STORED
			)`, f.public, f.protected),
			"CREATE INDEX rsa_receiver ON rsa_stored ((pgcrypto_part.pgp_key_id(packet)))",
			fmt.Sprintf(`CREATE VIEW rsa_decoded AS SELECT id, recipient,
				pgcrypto_part.pgp_pub_decrypt_bytea(packet, '\x%x') AS decoded FROM rsa_stored`, f.secret),
		} {
			run(fixture.Exec(q, 0))
		}
		want := []byte{0, 128, 255}
		checkValues := func(id int64) {
			t.Helper()
			pgpBoth(t, p, c, r, fixture.Select("SELECT id, recipient, decoded FROM rsa_decoded WHERE id=$1",
				[]string{"id", "recipient", "decoded"}, []string{"INT4", "TEXT", "BYTEA"}, [][]any{{id, rsaKnownID, string(want)}}, id))
			pgpBoth(t, p, c, r, fixture.Select("SELECT recipient, decoded FROM rsa_stored WHERE id=$1",
				[]string{"recipient", "decoded"}, []string{"TEXT", "BYTEA"}, [][]any{{rsaKnownID, string(want)}}, id))
		}
		readPacket := func(id int64) []byte {
			t.Helper()
			var packet []byte
			if err := c.QueryRowContext(p.Ctx, "SELECT packet FROM rsa_stored WHERE id=$1", id).Scan(&packet); err != nil {
				t.Fatal("stored RSA packet", id, err)
			}
			return packet
		}
		insert := func(id int64) []byte {
			t.Helper()
			run(fixture.Exec("INSERT INTO rsa_stored(id) VALUES($1)", 1, id))
			checkValues(id)
			packet := readPacket(id)
			d := rsaTestOpen(t, f, packet)
			if !bytes.Equal(d.data, want) || d.profile.cipher != 9 || d.profile.compression != 2 || !bytes.Equal(d.formats, []byte{'b'}) {
				t.Fatal("RSA-backed stored default emitted an unexpected packet/profile", id)
			}
			return packet
		}
		consumers := [...]struct {
			query, signature string
			class            int64
		}{
			{"SELECT oid FROM pg_attrdef WHERE adrelid='rsa_stored'::regclass::oid AND adnum=2", "pgp_pub_encrypt_bytea(bytea,bytea,text)", 2604},
			{"SELECT oid FROM pg_attrdef WHERE adrelid='rsa_stored'::regclass::oid AND adnum=3", "pgp_key_id(bytea)", 2604},
			{"SELECT oid FROM pg_attrdef WHERE adrelid='rsa_stored'::regclass::oid AND adnum=4", "pgp_pub_decrypt_bytea(bytea,bytea,text)", 2604},
			{"SELECT oid FROM pg_class WHERE oid='rsa_receiver'::regclass::oid AND relkind='i'", "pgp_key_id(bytea)", 1259},
			{"SELECT oid FROM pg_rewrite WHERE ev_class='rsa_decoded'::regclass::oid AND rulename='_RETURN'", "pgp_pub_decrypt_bytea(bytea,bytea)", 2618},
		}
		type edgeIdentity struct{ consumer, proc int64 }
		dependencies := func(schema string) [len(consumers)]edgeIdentity {
			t.Helper()
			var identities [len(consumers)]edgeIdentity
			for i, consumer := range consumers {
				var object, proc int64
				if err := c.QueryRowContext(p.Ctx, consumer.query).Scan(&object); err != nil || object <= 0 {
					t.Fatal("RSA consumer identity", consumer.query, object, err)
				}
				signature := schema + "." + consumer.signature
				if err := c.QueryRowContext(p.Ctx, `SELECT d.objid::bigint FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid
					WHERE e.extname='pgcrypto' AND d.classid=1255 AND d.objid=$1::regprocedure::oid
					AND d.refclassid=3079 AND d.deptype='e' AND d.objsubid=0 AND d.refobjsubid=0`, signature).Scan(&proc); err != nil || proc <= 0 {
					t.Fatal("installed RSA procedure identity", signature, proc, err)
				}
				identities[i] = edgeIdentity{object, proc}
				run(fixture.Select(`SELECT classid::bigint AS classid,objid::bigint AS objid,objsubid,
					refclassid::bigint AS refclassid,refobjid::bigint AS refobjid,refobjsubid,deptype FROM pg_depend
					WHERE classid=$1 AND objid=$2 AND refclassid=1255 AND deptype='n'`,
					[]string{"classid", "objid", "objsubid", "refclassid", "refobjid", "refobjsubid", "deptype"},
					[]string{"INT8", "INT8", "INT4", "INT8", "INT8", "INT4", "CHAR"},
					[][]any{fixture.PgDependEdge(consumer.class, object, 0, 1255, proc, 0, "n")}, consumer.class, object))
			}
			return identities
		}
		ciphertext := insert(1)
		beforeMove := dependencies("pgcrypto_part")
		run(fixture.Exec("ALTER EXTENSION pgcrypto SET SCHEMA public", 0))
		if dependencies("public") != beforeMove {
			t.Fatal("relocation changed RSA consumer or procedure identities")
		}
		checkValues(1)
		if !bytes.Equal(readPacket(1), ciphertext) {
			t.Fatal("relocation changed saved RSA ciphertext")
		}
		movedCiphertext := insert(2)
		if bytes.Equal(movedCiphertext, ciphertext) {
			t.Fatal("relocated RSA default reused saved ciphertext")
		}
		pgpBoth(t, p, c, r, fixture.Select("SELECT public.pgp_key_id($1::bytea)", []string{"pgp_key_id"}, []string{"TEXT"}, [][]any{{rsaKnownID}}, ciphertext))
		run(fixture.Exec("ALTER EXTENSION pgcrypto SET SCHEMA pgcrypto_part", 0))
		if dependencies("pgcrypto_part") != beforeMove {
			t.Fatal("return relocation changed RSA consumer or procedure identities")
		}
		if pg {
			return
		}

		const q = "SELECT pgcrypto_part.pgp_pub_decrypt_bytea($1::bytea,$2::bytea)"
		held, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		oldConn, err := p.Memory.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer oldConn.Close()
		old, err := oldConn.QueryContext(p.Ctx, "SELECT packet FROM rsa_stored WHERE id=1")
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		metadata := pgpMetadata(t, old, "packet", "BYTEA", true, true)
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		prepared := fixture.HeldStatement{Statement: held, SQL: q}
		fixture.RunStep(t, p.Ctx, prepared, r, fixture.ImplicitError(q, fixture.Diagnostic{Code: "3F000", Message: `schema "pgcrypto_part" does not exist`, Position: "8"}, ciphertext, f.secret))
		var snapshot []byte
		if !old.Next() {
			t.Fatal("held ciphertext row", old.Err())
		}
		if err := old.Scan(&snapshot); err != nil || !bytes.Equal(snapshot, ciphertext) || old.Next() || old.Err() != nil {
			t.Fatal("held ciphertext was not preserved through reset", err, old.Err())
		}
		old.Close()
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		pgpColumns(t, metadata, "packet", "BYTEA", true, true)
		fixture.RunStep(t, p.Ctx, prepared, r, fixture.Select(q, []string{"pgp_pub_decrypt_bytea"}, []string{"BYTEA"}, [][]any{{string(want)}}, ciphertext, f.secret))
		dependencies("pgcrypto_part")
		checkValues(1)
		checkValues(2)
		restored := readPacket(1)
		if !bytes.Equal(restored, ciphertext) || !bytes.Equal(snapshot, restored) || !bytes.Equal(readPacket(2), movedCiphertext) {
			t.Fatal("restore recomputed stored RSA ciphertext or mutated retained bytes")
		}
		fresh := insert(3)
		if bytes.Equal(fresh, ciphertext) || bytes.Equal(fresh, movedCiphertext) {
			t.Fatal("restored RSA default reused saved ciphertext")
		}

		raw, destination, recorder := pgcryptoControlDestination(t, p, "rsa-restore-sentinel")
		fixture.RunStep(t, p.Ctx, destination, recorder, fixture.Exec("CREATE TABLE sentinel(v integer)", 0))
		fixture.RunStep(t, p.Ctx, destination, recorder, fixture.Exec("INSERT INTO sentinel VALUES(47)", 1))
		before := fixture.ExtensionDump(t, p.Ctx, raw)
		if err := stuntgres.Restore(p.Ctx, raw, strings.NewReader(dump+"\nSELECT absent_rsa_replay();")); err == nil {
			t.Fatal("invalid RSA replay accepted")
		}
		if fixture.ExtensionDump(t, p.Ctx, raw) != before {
			t.Fatal("failed RSA replay changed destination")
		}
		ctx, cancel := context.WithCancel(p.Ctx)
		err = stuntgres.Restore(ctx, raw, &fixture.CatalogControlCancelReader{Cancel: cancel})
		cancel()
		if !errors.Is(err, context.Canceled) || fixture.ExtensionDump(t, p.Ctx, raw) != before {
			t.Fatal("canceled RSA replay changed destination", err)
		}
		fixture.RunStep(t, p.Ctx, destination, recorder, fixture.Select("SELECT v FROM sentinel", []string{"v"}, []string{"INT4"}, [][]any{{int64(47)}}))
	})
}

func TestReferencePgcryptoPGPPublicRSAFeatureSmoke(t *testing.T) {
	f := rsaFixtures(t)
	pgcryptoCase(t, true, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		pgpBoth(t, p, c, r, fixture.Select("SELECT pgp_pub_decrypt($1::bytea,$2::bytea,$3::text)", []string{"pgp_pub_decrypt"}, []string{"TEXT"}, [][]any{{"Secret message."}}, f.message, f.protected, rsaPass))
		payload := []byte{0, 128, 255, 10}
		const encrypt = "SELECT pgp_pub_encrypt_bytea($1::bytea,$2::bytea,$3::text)"
		rows := pgpQuery(t, p, c, true, encrypt, payload, f.public, "cipher-algo=aes256,compress-algo=2")
		pgpMetadata(t, rows, "pgp_pub_encrypt_bytea", "BYTEA", false, false)
		var packet []byte
		if !rows.Next() {
			t.Fatal("encrypted smoke row", rows.Err())
		}
		if err := rows.Scan(&packet); err != nil || rows.Next() || rows.Err() != nil {
			t.Fatal("encrypted smoke result", err, rows.Err())
		}
		rows.Close()
		decoded := rsaTestOpen(t, f, packet)
		if !bytes.Equal(decoded.data, payload) || decoded.profile.cipher != 9 || decoded.profile.compression != 2 || decoded.profile.noMDC {
			t.Fatal("incorrect independently decoded RSA smoke packet")
		}
		changed := func(anonymous bool) []byte {
			cloned := bytes.Clone(packet)
			p, tail, err := pgpRFCRead(cloned, false)
			if err != nil || p.tag != 1 || len(p.body) < 9 {
				t.Fatal("invalid smoke PKESK", err)
			}
			body := bytes.Clone(p.body)
			if anonymous {
				clear(body[1:9])
			} else {
				body[8] ^= 1
			}
			return append(pgpRFCFrame(1, body, ""), tail...)
		}
		const keyID = "SELECT pgp_key_id($1::bytea)"
		for _, tc := range []struct {
			packet []byte
			id     any
		}{{packet, rsaKnownID}, {pgpVector(t), "SYMKEY"}, {changed(true), "ANYKEY"}, {nil, nil}} {
			var arg any
			if tc.packet != nil {
				arg = tc.packet
			}
			pgpBoth(t, p, c, r, fixture.Select(keyID, []string{"pgp_key_id"}, []string{"TEXT"}, [][]any{{tc.id}}, arg))
		}
		pgpNoLeak(t, p, c, false, "SELECT pgp_pub_decrypt_bytea($1::bytea,$2::bytea)", "Wrong key", changed(false), f.secret)
		fixture.RunStep(t, p.Ctx, c, r, fixture.Exec("CREATE TABLE rsa_smoke(packet bytea)", 0))
		fixture.RunStep(t, p.Ctx, c, r, fixture.Exec("INSERT INTO rsa_smoke VALUES($1::bytea)", 1, packet))
		fixture.RunStep(t, p.Ctx, c, r, fixture.Exec(fmt.Sprintf("CREATE VIEW rsa_smoke_plain AS SELECT pgp_pub_decrypt_bytea(packet,'\\x%x') AS decoded FROM rsa_smoke", f.secret), 0))
		view := fixture.Select("SELECT decoded FROM rsa_smoke_plain", []string{"decoded"}, []string{"BYTEA"}, [][]any{{string(payload)}})
		pgpBoth(t, p, c, r, view)
		if pg {
			return
		}
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		pgpBoth(t, p, c, r, view)
		pgpBoth(t, p, c, r, fixture.Select("SELECT packet FROM rsa_smoke", []string{"packet"}, []string{"BYTEA"}, [][]any{{string(packet)}}))
	})
}
