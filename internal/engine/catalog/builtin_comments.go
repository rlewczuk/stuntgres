package catalog

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Descriptions from PostgreSQL REL_18_0 pg_namespace.dat and pg_type.dat.
// Only descriptors already represented by the native catalog are seeded.

// NamespaceCommentBaseline is the seeded comment of a built-in schema.
func NamespaceCommentBaseline(oid ids.OID) string {
	switch oid {
	case ids.PGCatalogNamespaceOID:
		return "system catalog schema"
	case ids.PGToastNamespaceOID:
		return "reserved schema for TOAST tables"
	case ids.PublicNamespaceOID:
		return "standard public schema"
	}
	return ""
}

// builtinTypeComment is the seeded comment of a built-in type.
func builtinTypeComment(id sqltype.ID) string {
	switch id {
	case sqltype.Bool:
		return "boolean, format 't'/'f'"
	case sqltype.Bytea:
		return "variable-length string, binary values escaped"
	case sqltype.Char:
		return "single character"
	case sqltype.Name:
		return "63-byte type for storing system identifiers"
	case sqltype.Int8:
		return "~18 digit integer, 8-byte storage"
	case sqltype.Int2:
		return "-32 thousand to 32 thousand, 2-byte storage"
	case sqltype.Int4:
		return "-2 billion to 2 billion integer, 4-byte storage"
	case sqltype.Text:
		return "variable-length string, no limit specified"
	case sqltype.Oid:
		return "object identifier(oid), maximum 4 billion"
	case sqltype.JSON:
		return "JSON stored as text"
	case sqltype.PgNodeTree:
		return "string representing an internal node tree"
	case sqltype.Float4:
		return "single-precision floating point number, 4-byte storage"
	case sqltype.Float8:
		return "double-precision floating point number, 8-byte storage"
	case sqltype.Unknown:
		return "pseudo-type representing an undetermined type"
	case sqltype.Money:
		return "monetary amounts, $d,ddd.cc"
	case sqltype.BPChar:
		return "'char(length)' blank-padded string, fixed storage length"
	case sqltype.VarChar:
		return "'varchar(length)' non-blank-padded string, variable storage length"
	case sqltype.Date:
		return "date"
	case sqltype.Time:
		return "time of day"
	case sqltype.Timestamp:
		return "date and time"
	case sqltype.Timestamptz:
		return "date and time with time zone"
	case sqltype.Interval:
		return "time interval, format 'number units ...'"
	case sqltype.Timetz:
		return "time of day with time zone"
	case sqltype.Numeric:
		return "'numeric(precision, scale)' arbitrary precision number"
	case sqltype.Regclass:
		return "registered class"
	case sqltype.Void:
		return "pseudo-type for the result of a function with no real result"
	case sqltype.UUID:
		return "UUID"
	case sqltype.JSONB:
		return "Binary JSON"
	}
	return ""
}

// BuiltinProcedureComment is the released REL_18_6 pg_proc.dat description
// seeded into the represented pow/power descriptors, never an inquiry fallback.
func BuiltinProcedureComment(oid ids.OID) string {
	switch oid {
	case 1346, 1368, 1738, 2169:
		return "exponentiation"
	}
	return ""
}
