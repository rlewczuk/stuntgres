package typedef

import (
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// StoredArrayElement reports whether typ may be an element of a stored array
// column. Descriptor-owned types such as enums and hstore are not classified
// by the builtin scalar IDs in ArrayElementAdmitted.
func StoredArrayElement(typ *sqltype.Descriptor) bool {
	if !typ.Concrete() {
		return false
	}
	physical := typ.BaseType()
	if sqltype.IsSnapshot(physical.ID()) {
		return false
	}
	if r := physical.RangeType(); r != nil {
		_, custom := r.RangeDefinition()
		return custom || typ == physical && typ.ID() == sqltype.Int4Range && typ.IsBuiltin()
	}
	if (physical.ID() == sqltype.Lseg || physical.ID() == sqltype.Circle) && (typ != physical || !typ.IsBuiltin()) ||
		physical.ID() == sqltype.Macaddr && (typ.IsDomain() || !typ.IsBuiltin()) ||
		physical.ID() == sqltype.Macaddr8 ||
		sqltype.IsNetwork(physical.ID()) && typ.IsDomain() ||
		sqltype.IsTransactionIdentifier(physical.ID()) && typ.ID() != sqltype.Xid8 {
		return false
	}
	if physical.IsArray() {
		return StoredArrayElement(physical.Element())
	}
	if physical.IsComposite() {
		return physical.Concrete()
	}
	if physical.IsEnum() {
		return true
	}
	if physical.IsLtree() || physical.IsLquery() || physical.IsIntbigGkey() || physical.IsGiSTStorageKey() || physical.IsGhstore() || physical.IsLtreeGiST() ||
		physical.IsVector() || physical.IsHalfvec() || physical.IsSparsevec() {
		return true
	}
	return sqltype.ArrayElementAdmitted(physical.ID()) || typ.IsHstore()
}

func CanonicalDeclarationTypeName(name string) string {
	switch name {
	case "smallint":
		name = "int2"
	case "integer":
		name = "int4"
	case "bigint":
		name = "int8"
	case "boolean":
		name = "bool"
	case "real":
		name = "float4"
	case "float", "double precision":
		name = "float8"
	case "decimal", "dec":
		name = "numeric"
	case "char", "character":
		name = "bpchar"
	case "character varying":
		name = "varchar"
	case "bit varying":
		name = "varbit"
	}
	return name
}

func TypeDiagnostic(raw parser.TypeName, code, message string) error {
	if raw.Pos.Character > 0 {
		return sqlstate.NewAt(code, message, raw.Pos.Character)
	}
	return sqlstate.New(code, message)
}

// Recognized PostgreSQL types outside the concrete storage authority are a
// capability boundary, not nonexistent names. Classification belongs to binding
// so IF NOT EXISTS can skip it, never to the raw syntax parser.
func UnsupportedColumnType(raw parser.TypeName) bool {
	switch raw.Name {
	case "smallserial", "serial2", "serial", "serial4", "bigserial", "serial8":
		// CREATE recognizes these utility pseudo names even when quoted.
		return true
	case "char",
		"timetz",
		"timestamptz", "xml",
		"name", "point", "line",
		"lseg", "box", "path", "polygon", "record":
		return true
	}
	if !raw.Quoted {
		switch raw.Name {
		case "double", "precision":
			return true
		}
	}
	return false
}
