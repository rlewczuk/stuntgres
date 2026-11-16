package routine

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
)

// FunctionSelector is the capability that selects routines by signature
// (see the capability rules in package ddl). core.DDLHost implements it.
type FunctionSelector interface {
	// SelectFunction selects the routines named name with exactly signature
	// on auth's function search path, as regprocedure input does; the int is
	// the match count.
	SelectFunction(auth ddl.Authority, name parser.ObjectName, signature catalog.ProcedureSignature) (catalog.RoutineIdentity, int, error)
}

// RegtypeResolver is the capability that resolves type names as regtype
// input does. The routine family host implements it.
type RegtypeResolver interface {
	// ResolveRegtype resolves a type name as regtype input does.
	ResolveRegtype(ddl.Authority, parser.TypeName) (ids.OID, error)
}
