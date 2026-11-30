package extension

import (
	"fmt"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

// REL_18_6 pgcrypto--1.3.sql and pgcrypto--1.3--1.4.sql, in member order.
var pgcryptoSources = [...]string{
	"pg_digest", "pg_digest", "pg_hmac", "pg_hmac", "pg_crypt", "pg_gen_salt", "pg_gen_salt_rounds",
	"pg_encrypt", "pg_decrypt", "pg_encrypt_iv", "pg_decrypt_iv", "pg_random_bytes", "pg_random_uuid", "pg_check_fipsmode",
	"pg_armor", "pg_armor", "pg_dearmor", "pgp_armor_headers",
	"pgp_sym_encrypt_text", "pgp_sym_encrypt_text", "pgp_sym_decrypt_text", "pgp_sym_decrypt_text",
	"pgp_sym_encrypt_bytea", "pgp_sym_encrypt_bytea", "pgp_sym_decrypt_bytea", "pgp_sym_decrypt_bytea",
	"pgp_pub_encrypt_text", "pgp_pub_encrypt_bytea", "pgp_pub_encrypt_text", "pgp_pub_encrypt_bytea",
	"pgp_pub_decrypt_text", "pgp_pub_decrypt_bytea", "pgp_pub_decrypt_text", "pgp_pub_decrypt_bytea",
	"pgp_pub_decrypt_text", "pgp_pub_decrypt_bytea", "pgp_key_id_w",
}

var pgcryptoArmorOutputs = catalog.NewRoutineOutputs([]ids.OID{25, 25}, "", "key", "value")

func pgcryptoDeclaration(slot int) catalog.InstalledRoutineDeclaration {
	if slot == 17 {
		return catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: pgcryptoArmorOutputs}
	}
	if slot >= 14 {
		return catalog.InstalledRoutineDeclaration{Parallel: 's'}
	}
	return catalog.InstalledRoutineDeclaration{}
}

const pgcryptoDigestContext = `SQL statement "CREATE FUNCTION digest(text, text)
RETURNS bytea
AS '$libdir/pgcrypto', 'pg_digest'
LANGUAGE C IMMUTABLE STRICT PARALLEL SAFE"
extension script file "pgcrypto--1.3.sql", near line 6`
const pgcryptoCryptContext = `SQL statement "CREATE FUNCTION crypt(text, text)
RETURNS text
AS '$libdir/pgcrypto', 'pg_crypt'
LANGUAGE C IMMUTABLE STRICT PARALLEL SAFE"
extension script file "pgcrypto--1.3.sql", near line 26`

// CREATE locations and argument spellings in REL_18_6 pgcrypto--1.3.sql,
// starting at member slot 26. The script callback reports the first token's
// line, with neither leading comments nor the terminating semicolon.
var pgcryptoPublicDeclarations = [...]struct {
	line int
	args string
}{
	{126, "text, bytea"},
	{131, "bytea, bytea"},
	{139, "text, bytea, text"},
	{144, "bytea, bytea, text"},
	{152, "bytea, bytea"},
	{157, "bytea, bytea"},
	{165, "bytea, bytea, text"},
	{170, "bytea, bytea, text"},
	{178, "bytea, bytea, text, text"},
	{183, "bytea, bytea, text, text"},
	{191, "bytea"},
}

func pgcryptoCollisionContext(slot int, proc *catalog.Procedure) string {
	switch slot {
	case 0:
		return pgcryptoDigestContext
	case 4:
		return pgcryptoCryptContext
	}
	index := slot - 26
	if index < 0 || index >= len(pgcryptoPublicDeclarations) {
		return ""
	}
	decl := pgcryptoPublicDeclarations[index]
	result, volatility := "bytea", ""
	if proc.Result == 25 {
		result = "text"
	}
	if proc.Volatility == expr.Immutable {
		volatility = " IMMUTABLE"
	}
	return fmt.Sprintf(`SQL statement "CREATE FUNCTION %s(%s)
RETURNS %s
AS '%s', '%s'
LANGUAGE C%s STRICT PARALLEL SAFE"
extension script file "pgcrypto--1.3.sql", near line %d`,
		proc.Name(), decl.args, result, proc.Display.Binary, proc.Display.Source, volatility, decl.line)
}

// Stage installs the pgcrypto functions into stage, owned by owner, allocating
// identities in member order.
func (p *PgcryptoProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	ext.Members = make([]ids.ObjectAddress, len(functions.PgcryptoMembers))
	for i, member := range functions.PgcryptoMembers {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
		ext.Members[i] = address
		proc := &catalog.Procedure{
			ObjectAddress:   address,
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      member.Name,
			Signature:       catalog.ProcedureSignature(member.Signature),
			RoutineKind:     catalog.FunctionRoutine,
			Owner:           owner,
			Result:          member.Result,
			Volatility:      member.Volatility,
			Strict:          member.Strict,
			Display:         catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: pgcryptoSources[i]},
			Implementation:  p,
		}
		proc.Installed = pgcryptoDeclaration(i)
		proc.Display.Binary, proc.Display.HasBinary = "$libdir/pgcrypto", true
		if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
			return &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "42723",
				Message:             fmt.Sprintf("function %q already exists with same argument types", proc.Name()),
				Context:             pgcryptoCollisionContext(i, proc),
			}
		}
		if i == 0 {
			if err := stage.InitializePgcrypto(pgcryptoDigestContext); err != nil {
				return err
			}
		}
		if err := stage.Create(proc); err != nil {
			return err
		}
	}
	return nil
}
