package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	legacyPGPPassword    = "legacy-sql-pass"
	legacyPGPText        = "legacy text witness"
	legacyPGPBinary      = "\x00\x01\x80\xff"
	legacyPGPUnsupported = "Unsupported cipher algorithm"
	legacyPGPCorrupt     = "Wrong key or corrupt data"
	legacyPGPDefault     = "cipher-algo=cast5,s2k-mode=1,s2k-digest-algo=SHA-1,sess-key=0,compress-algo=0"
	legacyPGPStored      = "SELECT d,mixed FROM eo_old.pgp_legacy_data WHERE id=$1::integer"
)

type legacyPGPFunction struct{ name, first, result, source, volatility string }

var legacyPGPFunctions = [...]legacyPGPFunction{
	{"pgp_sym_encrypt", "text", "BYTEA", "pgp_sym_encrypt_text", "v"},
	{"pgp_sym_encrypt_bytea", "bytea", "BYTEA", "pgp_sym_encrypt_bytea", "v"},
	{"pgp_sym_decrypt", "bytea", "TEXT", "pgp_sym_decrypt_text", "i"},
	{"pgp_sym_decrypt_bytea", "bytea", "BYTEA", "pgp_sym_decrypt_bytea", "i"},
}

func (f legacyPGPFunction) query(schema string, options bool) string {
	q := "SELECT " + schema + "." + f.name + "($1::" + f.first + ",$2::text"
	if options {
		q += ",$3::text"
	}
	return q + ")"
}

func (f legacyPGPFunction) row(schema string, value any, args ...any) fixture.Step {
	s := fixture.Select(f.query(schema, len(args) == 3), []string{f.name}, []string{f.result}, [][]any{{value}}, args...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) { legacyPGPComputed(t, rows, f.name, f.result) }
	s.CheckRaw = func(t *testing.T, _, _ int, value any) bool {
		// TEXT and BYTEA have the same raw types on both adapters.
		fixture.AssertRawValue(t, false, f.result, value)
		return true
	}
	return s
}

func legacyPGPBoth(run func(fixture.Step), step fixture.Step) {
	run(step)
	run(fixture.Prepared(step))
}

func legacyPGPComputed(t *testing.T, rows *sql.Rows, name, kind string) {
	t.Helper()
	columns, err := rows.Columns()
	if err != nil || len(columns) != 1 || columns[0] != name {
		t.Fatalf("computed columns %v, want %s: %v", columns, name, err)
	}
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != 1 {
		t.Fatalf("computed descriptors %v: %v", types, err)
	}
	scan := reflect.TypeFor[string]()
	if kind == "BYTEA" {
		scan = reflect.TypeFor[[]byte]()
	}
	col := types[0]
	if nullable, known := col.Nullable(); col.Name() != name || col.DatabaseTypeName() != kind || col.ScanType() != scan || known || nullable {
		t.Fatalf("computed descriptor %s/%s/%v nullable=(%t,%t), want %s/%s/%v with unknown nullability", col.Name(), col.DatabaseTypeName(), col.ScanType(), nullable, known, name, kind, scan)
	}
}

// Generated ciphertext is checked by decoding, not by fixture.Step row equality.
// The same cursor boundary also permits errors delivered by the driver's Next.
func legacyPGPQuery(t *testing.T, ctx context.Context, c *sql.Conn, prepared bool, q string, args []any, inspect func(*sql.Rows, error)) {
	t.Helper()
	var rows *sql.Rows
	var err error
	if prepared {
		stmt, e := c.PrepareContext(ctx, q)
		if e != nil {
			t.Fatalf("prepare %s: %v", q, e)
		}
		defer func() {
			if e := stmt.Close(); e != nil {
				t.Error(e)
			}
		}()
		rows, err = stmt.QueryContext(ctx, args...)
	} else {
		rows, err = c.QueryContext(ctx, q, args...)
	}
	if rows != nil {
		defer rows.Close()
	}
	inspect(rows, err)
	if rows != nil {
		if e := rows.Close(); e != nil {
			t.Fatal(e)
		}
	}
}

func legacyPGPReject(t *testing.T, ctx context.Context, c *sql.Conn, q, message string, args ...any) {
	t.Helper()
	want := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "39000", Message: message}
	for _, prepared := range []bool{false, true} {
		legacyPGPQuery(t, ctx, c, prepared, q, args, func(rows *sql.Rows, err error) {
			if rows != nil {
				if rows.Next() {
					t.Fatal("rejected PGP call exposed a row")
				}
				if err == nil {
					err = rows.Err()
				}
			}
			if err == nil {
				t.Fatalf("%s prepared=%t: missing %s", q, prepared, message)
			}
			fixture.AssertDiagnostic(t, err, &want)
			if strings.Contains(err.Error(), legacyPGPPassword) || strings.Contains(err.Error(), legacyPGPText) {
				t.Fatal("PGP error leaked a secret input")
			}
		})
	}
}

func legacyPGPRejectPacket(t *testing.T, ctx context.Context, c *sql.Conn, packet []byte, message string, options ...string) {
	t.Helper()
	args := []any{packet, legacyPGPPassword}
	if len(options) != 0 {
		args = append(args, options[0])
	}
	for _, f := range legacyPGPFunctions[2:] {
		legacyPGPReject(t, ctx, c, f.query("eo_old", len(options) != 0), message, args...)
	}
}

func legacyPGPPlaintext(run func(fixture.Step), packet []byte, password, plaintext string, format byte) {
	for _, f := range legacyPGPFunctions[2:] {
		if format != 'b' || f.result == "BYTEA" {
			legacyPGPBoth(run, f.row("eo_old", plaintext, packet, password))
		}
	}
}

func legacyPGPVector(t *testing.T, encoded string) []byte {
	t.Helper()
	packet, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return packet
}

func legacyPGPFixed(t *testing.T, ctx context.Context, c *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	// PostgreSQL REL_18_6 contrib/pgcrypto/sql/pgp-decrypt.sql and expected/pgp-decrypt.out.
	bf := legacyPGPVector(t, "jA0EBAMCfFNwxnvodX9g0jwB4n4s26/g5VmKzVab1bX1SmwY7gvgvlWdF3jKisvSyA6Ce1QTMK3KdL2MPfamsTUSAML8huCJMwYQFfE=")
	legacyPGPPlaintext(run, bf, "foobar", "Secret message.", 't')

	// GnuPG 2.4.4 --rfc4880 --s2k-mode 1 --s2k-digest-algo SHA1
	// --compress-algo none --set-filename '' --symmetric, without --textmode.
	const password, plaintext = "legacy fixture password", "Legacy packet witness\n"
	for _, v := range []struct {
		id      byte
		encoded string
	}{
		{3, "jAwEAwECuEW+GU6HPsXSPwGQXc7+W48CG3dsxIRZApO35S92C9hv4ecLbjfH7qckpeY26mK3ZYENDIbIRlgXCeZR8WevjvJTe8rpedjOVA=="},
		{2, "jAwEAgECABqO+klVQP7SPwEObT3oigIIV7l5SyC1UbPfn2/3NW/68PVLn1CGquLdYzKRZAfWzl5NZ6na0qtZNQhEvORBK3wBC3AZAVdCog=="},
	} {
		packet := legacyPGPVector(t, v.encoded)
		legacyPGPDecode(t, packet, password, legacyPGPS2K{v.id, 1, 2}, v.id, 'b', plaintext)
		legacyPGPPlaintext(run, packet, password, plaintext, 'b')
		legacyPGPReject(t, ctx, c, legacyPGPFunctions[2].query("eo_old", false), "Not text data", packet, password)
	}

	// Genuine GnuPG Twofish with mode 3 and count code 255. Do not generate a
	// max-count matrix or try to decode the unavailable Twofish data ourselves.
	twofish := legacyPGPVector(t, "jA0ECgMC+/NkQDKLAa7/0kcBj8bvbUix/jY0PE5xCZhguBMlYEhM7WdiMPn4ZDvMgDq23hwXLu8a7xNskTbQhEBx1XHn4Hatuz8D4+ZRpYLQiUHzp/d4Nw==")
	legacyPGPReject(t, ctx, c, legacyPGPFunctions[3].query("eo_old", false), legacyPGPUnsupported, twofish, password)
}

func legacyPGPProfiles(t *testing.T, ctx context.Context, c *sql.Conn, run func(fixture.Step)) []byte {
	t.Helper()
	var mixed []byte
	for _, data := range []struct {
		id   byte
		name string
	}{{4, "BlOwFiSh"}, {3, "cast5"}, {2, "3des"}} {
		for _, f := range legacyPGPFunctions[:2] {
			format, payload := byte('t'), legacyPGPText
			var input any = payload
			if f.first == "bytea" {
				format, payload, input = 'b', legacyPGPBinary, []byte(legacyPGPBinary)
			}
			for _, profile := range []struct {
				header legacyPGPS2K
				opts   string
			}{
				{legacyPGPS2K{data.id, 0, 1}, "s2k-mode=0,s2k-digest-algo=md5"},
				{legacyPGPS2K{data.id, 1, 2}, "s2k-mode=1,s2k-digest-algo=SHA-1,s2k-cipher-algo=" + data.name},
				{legacyPGPS2K{10, 0, 1}, "s2k-mode=0,s2k-digest-algo=md5,s2k-cipher-algo=twofish"},
			} {
				options := "cipher-algo=" + data.name + ",sess-key=0,compress-algo=0," + profile.opts
				q := f.query("eo_old", true)
				for _, prepared := range []bool{false, true} {
					var packet []byte
					legacyPGPQuery(t, ctx, c, prepared, q, []any{input, legacyPGPPassword, options}, func(rows *sql.Rows, err error) {
						if err != nil {
							t.Fatalf("encrypt %s (%s) prepared=%t: %v", f.name, options, prepared, err)
						}
						legacyPGPComputed(t, rows, f.name, "BYTEA")
						if !rows.Next() {
							t.Fatal("missing encrypted row", rows.Err())
						}
						if err := rows.Scan(&packet); err != nil {
							t.Fatal(err)
						}
						if rows.Next() || rows.Err() != nil {
							t.Fatal("encrypted row tail", rows.Err())
						}
					})
					legacyPGPDecode(t, packet, legacyPGPPassword, profile.header, data.id, format, payload)
					if profile.header.cipher != 10 {
						legacyPGPPlaintext(run, packet, legacyPGPPassword, payload, format)
						continue
					}
					legacyPGPRejectPacket(t, ctx, c, packet, legacyPGPUnsupported)
					legacyPGPRejectPacket(t, ctx, c, packet, legacyPGPUnsupported, options)
					if data.id == 4 && format == 'b' && !prepared {
						mixed = packet
					}
				}
				if profile.header.cipher == 10 {
					legacyPGPReject(t, ctx, c, q, legacyPGPUnsupported, input, legacyPGPPassword, strings.Replace(options, "sess-key=0", "sess-key=1", 1))
				}
			}
		}
	}
	return mixed
}

func legacyPGPBoundaries(t *testing.T, ctx context.Context, c *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	for _, f := range legacyPGPFunctions {
		first := any(legacyPGPText)
		if f.first == "bytea" {
			first = []byte{1} // A malformed packet on decrypt, ordinary data on encrypt.
		}
		for _, args := range [][]any{
			{nil, legacyPGPPassword, "malformed option"},
			{first, nil, "cipher-algo=not-a-cipher"},
			{first, legacyPGPPassword, nil},
		} {
			legacyPGPBoth(run, f.row("eo_old", nil, args...))
		}
	}
	for _, f := range legacyPGPFunctions[:2] {
		first := any(legacyPGPText)
		if f.first == "bytea" {
			first = []byte(legacyPGPBinary)
		}
		for _, options := range []string{"cipher-algo=twofish", "cipher-algo=twofish,s2k-cipher-algo=cast5,sess-key=1", "cipher-algo=not-a-cipher", "s2k-cipher-algo=not-a-cipher"} {
			legacyPGPReject(t, ctx, c, f.query("eo_old", true), legacyPGPUnsupported, first, legacyPGPPassword, options)
		}
		legacyPGPReject(t, ctx, c, f.query("eo_old", true), "Unsupported digest algorithm", first, legacyPGPPassword, "s2k-digest-algo=not-a-digest")
	}

	var key [33]byte
	for i := range key {
		key[i] = byte(i + 13)
	}
	for _, tc := range []struct {
		id    byte
		width int
	}{{4, 16}, {3, 16}, {2, 24}} {
		data := legacyPGPData(t, tc.id, key[:tc.width], legacyPGPText)
		packet := legacyPGPWrap(t, legacyPGPPassword, tc.id, key[:tc.width], data)
		legacyPGPPlaintext(run, packet, legacyPGPPassword, legacyPGPText, 't')
		for _, width := range []int{tc.width - 1, tc.width + 1} {
			legacyPGPRejectPacket(t, ctx, c, legacyPGPWrap(t, legacyPGPPassword, tc.id, key[:width], data), legacyPGPCorrupt)
		}
	}
	data := legacyPGPData(t, 3, key[:16], legacyPGPText)
	for _, tc := range []struct {
		id      byte
		width   int
		message string
	}{{99, 16, legacyPGPCorrupt}, {10, 31, legacyPGPCorrupt}, {10, 32, legacyPGPUnsupported}, {10, 33, legacyPGPCorrupt}} {
		legacyPGPRejectPacket(t, ctx, c, legacyPGPWrap(t, legacyPGPPassword, tc.id, key[:tc.width], data), tc.message)
	}
	badVersion := bytes.Clone(data)
	badVersion[0] = 2
	legacyPGPRejectPacket(t, ctx, c, legacyPGPWrap(t, legacyPGPPassword, 3, key[:16], badVersion), legacyPGPCorrupt)
	data[len(data)-1] ^= 1
	legacyPGPRejectPacket(t, ctx, c, legacyPGPWrap(t, legacyPGPPassword, 3, key[:16], data), legacyPGPCorrupt)
}

const legacyPGPExtIdentity = "SELECT oid::bigint,extowner::bigint FROM pg_extension WHERE extname='pgcrypto'"

func legacyPGPProcScope(schema string) string {
	return ` WHERE p.pronamespace='` + schema + `'::regnamespace AND p.proname IN ('pgp_sym_encrypt','pgp_sym_encrypt_bytea','pgp_sym_decrypt','pgp_sym_decrypt_bytea')`
}

func legacyPGPProcIdentity(schema string) string {
	return `SELECT p.oid::bigint,p.proowner::bigint FROM pg_proc p` + legacyPGPProcScope(schema) + ` ORDER BY p.proname,p.pronargs`
}

func legacyPGPInventory(run func(fixture.Step), schema string) {
	run(fixture.OwnershipCount(`SELECT count(*) FROM pg_extension WHERE extname='pgcrypto' AND extrelocatable AND extnamespace='`+schema+`'::regnamespace AND extowner=(SELECT oid FROM pg_roles WHERE rolname=current_user)`, 1))
	run(fixture.OwnershipCount(`SELECT count(*) FROM pg_depend d JOIN pg_extension e ON e.oid=d.objid WHERE e.extname='pgcrypto' AND d.classid='pg_extension'::regclass AND d.refclassid='pg_namespace'::regclass AND d.refobjid='`+schema+`'::regnamespace AND d.deptype='n'`, 1))
	var want [][]any
	for _, f := range legacyPGPFunctions {
		args := "17 25"
		if f.first == "text" {
			args = "25 25"
		}
		result := int64(17)
		if f.result == "TEXT" {
			result = 25
		}
		for _, signature := range []string{args, args + " 25"} {
			want = append(want, []any{f.name, signature, result, f.source, "$libdir/pgcrypto", f.volatility, "s", true, false, true, true})
		}
	}
	step := fixture.Select(`SELECT p.proname::text AS name,p.proargtypes::text AS args,p.prorettype::bigint AS result,p.prosrc,p.probin,p.provolatile,p.proparallel,p.proisstrict,p.proretset,p.proowner=e.extowner AS owned,(d.refobjid=e.oid AND d.objsubid=0 AND d.refobjsubid=0) AS member
		FROM pg_proc p JOIN pg_extension e ON e.extname='pgcrypto'
		LEFT JOIN pg_depend d ON d.classid='pg_proc'::regclass AND d.objid=p.oid AND d.refclassid='pg_extension'::regclass AND d.deptype='e'`+legacyPGPProcScope(schema),
		[]string{"name", "args", "result", "prosrc", "probin", "provolatile", "proparallel", "proisstrict", "proretset", "owned", "member"},
		[]string{"TEXT", "TEXT", "INT8", "TEXT", "TEXT", "CHAR", "CHAR", "BOOL", "BOOL", "BOOL", "BOOL"}, want)
	step.Bag = true
	run(step)
	for _, q := range []string{
		`SELECT count(*) FROM pg_depend d JOIN pg_rewrite r ON r.oid=d.objid WHERE d.classid='pg_rewrite'::regclass AND r.ev_class='eo_old.pgp_legacy_clear'::regclass AND d.refclassid='pg_proc'::regclass AND d.refobjid='` + schema + `.pgp_sym_decrypt_bytea(bytea,text)'::regprocedure AND d.deptype='n'`,
		`SELECT count(*) FROM pg_depend d JOIN pg_attrdef a ON a.oid=d.objid WHERE d.classid='pg_attrdef'::regclass AND a.adrelid='eo_old.pgp_legacy_data'::regclass AND d.refclassid='pg_proc'::regclass AND d.refobjid='` + schema + `.pgp_sym_encrypt_bytea(bytea,text,text)'::regprocedure AND d.deptype='n'`,
	} {
		run(fixture.OwnershipCount(q, 1))
	}
}

func legacyPGPStoredMetadata(t *testing.T, rows *sql.Rows, pg bool) {
	t.Helper()
	columns, err := rows.Columns()
	if err != nil || len(columns) != 2 || columns[0] != "d" || columns[1] != "mixed" {
		t.Fatalf("stored columns %v: %v", columns, err)
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	fixture.TableDDLColumnTypes(t, pg, types, []string{"d", "mixed"}, []string{"BYTEA", "BYTEA"}, []bool{false, false})
}

func legacyPGPReadStored(t *testing.T, rows *sql.Rows, err error, pg bool) [2][]byte {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	legacyPGPStoredMetadata(t, rows, pg)
	if !rows.Next() {
		t.Fatal("missing stored legacy row", rows.Err())
	}
	var data [2][]byte
	if err := rows.Scan(&data[0], &data[1]); err != nil {
		t.Fatal(err)
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("stored legacy row tail", rows.Err())
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	return data
}

func legacyPGPAssertDefault(t *testing.T, packet []byte) {
	t.Helper()
	legacyPGPDecode(t, packet, legacyPGPPassword, legacyPGPS2K{3, 1, 2}, 3, 'b', legacyPGPBinary)
}

func legacyPGPView(ids ...int64) fixture.Step {
	want := make([][]any, 0, len(ids))
	for _, id := range ids {
		want = append(want, []any{id, legacyPGPBinary})
	}
	return fixture.Select("SELECT id,decoded FROM eo_old.pgp_legacy_clear ORDER BY id", []string{"id", "decoded"}, []string{"INT4", "BYTEA"}, want)
}

func TestReferenceExtensionOwnershipPgcryptoPGPLegacyFeatureSmoke(t *testing.T) {
	fixture.OwnershipScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := fixture.OwnershipRun(t, p, b, c)
		for _, q := range []string{"CREATE SCHEMA eo_old", "CREATE SCHEMA eo_new", "CREATE EXTENSION pgcrypto SCHEMA eo_old"} {
			run(fixture.Exec(q, 0))
		}
		legacyPGPFixed(t, p.Ctx, c, run)
		mixed := legacyPGPProfiles(t, p.Ctx, c, run)
		legacyPGPBoundaries(t, p.Ctx, c, run)

		run(fixture.Exec(`CREATE TABLE eo_old.pgp_legacy_data(id integer PRIMARY KEY,d bytea NOT NULL DEFAULT eo_old.pgp_sym_encrypt_bytea('\x000180ff'::bytea,'`+legacyPGPPassword+`','`+legacyPGPDefault+`'),mixed bytea NOT NULL)`, 0))
		run(fixture.Exec(`CREATE VIEW eo_old.pgp_legacy_clear AS SELECT id,eo_old.pgp_sym_decrypt_bytea(d,'`+legacyPGPPassword+`') AS decoded FROM eo_old.pgp_legacy_data`, 0))
		const insert = "INSERT INTO eo_old.pgp_legacy_data(id,mixed) VALUES($1::integer,$2::bytea)"
		run(fixture.Exec(insert, 1, int64(1), mixed))
		rows, err := c.QueryContext(p.Ctx, legacyPGPStored, int64(1))
		original := legacyPGPReadStored(t, rows, err, b.PG)
		legacyPGPAssertDefault(t, original[0])
		if !bytes.Equal(original[1], mixed) {
			t.Fatal("stored mixed cipher differs from bound packet")
		}
		legacyPGPDecode(t, original[1], legacyPGPPassword, legacyPGPS2K{10, 0, 1}, 4, 'b', legacyPGPBinary)
		legacyPGPBoth(run, legacyPGPView(1))
		legacyPGPInventory(run, "eo_old")
		ext := fixture.OwnershipSnapshot(t, p, c, legacyPGPExtIdentity)
		members := fixture.OwnershipSnapshot(t, p, c, legacyPGPProcIdentity("eo_old"))

		run(fixture.Exec("ALTER EXTENSION pgcrypto SET SCHEMA eo_new", 0))
		fixture.OwnershipUnchanged(t, p, c, legacyPGPExtIdentity, ext)
		fixture.OwnershipUnchanged(t, p, c, legacyPGPProcIdentity("eo_new"), members)
		run(fixture.OwnershipCount("SELECT count(*) FROM pg_proc p"+legacyPGPProcScope("eo_old"), 0))
		legacyPGPInventory(run, "eo_new")
		call := legacyPGPFunctions[3].row("eo_new", legacyPGPBinary, original[0], legacyPGPPassword)
		legacyPGPBoth(run, call)
		legacyPGPBoth(run, legacyPGPView(1))
		if b.PG {
			return // The native controls serialize logical recipes, not open handles.
		}

		stmt, err := c.PrepareContext(p.Ctx, call.Query)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: call.Query}
		fixture.RunStep(t, p.Ctx, held, b.Recorder, call)
		old, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		cursor, err := old.QueryContext(p.Ctx, legacyPGPStored, int64(1))
		if err != nil {
			t.Fatal(err)
		}
		defer cursor.Close()
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		missing := fixture.ImplicitError(call.Query, fixture.Diagnostic{Code: "3F000", Message: `schema "eo_new" does not exist`, Position: "8"}, call.Args...)
		missing.SelectRows = true
		fixture.RunStep(t, p.Ctx, held, b.Recorder, missing)
		retained := legacyPGPReadStored(t, cursor, nil, false)
		if !reflect.DeepEqual(retained, original) {
			t.Fatal("pre-reset cursor lost its original ciphertexts")
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		replay := fixture.OwnershipRunWithRecorder(t, p, c, b.Recorder)
		legacyPGPInventory(replay, "eo_new")
		saved := fixture.Select(legacyPGPStored, []string{"d", "mixed"}, []string{"BYTEA", "BYTEA"}, [][]any{{string(original[0]), string(original[1])}}, int64(1))
		saved.CheckMetadata = func(t *testing.T, rows *sql.Rows) { legacyPGPStoredMetadata(t, rows, false) }
		legacyPGPBoth(replay, saved)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, call)
		legacyPGPBoth(replay, legacyPGPView(1))
		replay(fixture.Exec(insert, 1, int64(2), mixed))
		rows, err = c.QueryContext(p.Ctx, legacyPGPStored, int64(2))
		fresh := legacyPGPReadStored(t, rows, err, false)
		legacyPGPAssertDefault(t, fresh[0])
		if !bytes.Equal(fresh[1], mixed) {
			t.Fatal("fresh mixed column differs from its bound packet")
		}
		legacyPGPBoth(replay, legacyPGPView(1, 2))
	})
}
