package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// aclAuthoritySource supplies the ACL identity of the executing statement's
// role store. aclitem values carry that identity; a nil result means the
// evaluation has no live statement scope.
type aclAuthoritySource interface {
	ACLAuthority() *sqltype.ACLAuthority
}

// detachedACL is the ACL authority source of an evaluation without a
// statement: its nil authority makes every caller report the missing scope.
type detachedACL struct{}

func (detachedACL) ACLAuthority() *sqltype.ACLAuthority { return nil }

// aclSource returns the statement's ACL authority source.
func aclSource(c expr.Context) aclAuthoritySource {
	if source, ok := c.FunctionHost().(aclAuthoritySource); ok {
		return source
	}
	return detachedACL{}
}

// ACLRuntime is the evaluation capability of the ACL SQL functions. The
// statement's function host implements it; nodes recover it from
// expr.Context.FunctionHost. Each
// inquiry borrows the executing statement's authority, catalog and role
// snapshot for one call and retains nothing.
type ACLRuntime interface {
	aclAuthoritySource
	// ObjectACL is pg_get_acl: the raw ACL of the object at address, as a
	// result-typed aclitem[] value, or SQL NULL when it has none.
	ObjectACL(c expr.Context, address ids.ObjectAddress, result *sqltype.Descriptor) (sqltype.Value, error)
	// RoleMembership is pg_has_role. A nil actor is the expression's current
	// user. privilege is the unparsed privilege list.
	RoleMembership(c expr.Context, actor *AccessRole, target AccessRole, privilege string) (bool, error)
	// RowSecurityActive is row_security_active for one relation.
	RowSecurityActive(c expr.Context, relation AccessRelation) (bool, error)
	// ObjectPrivilege returns exists=false for an absent object OID.
	ObjectPrivilege(c expr.Context, kind AccessKind, actor *AccessRole, object AccessRole, privilege string) (value, exists bool, err error)
	RelationPrivilege(
		c expr.Context,
		kind AccessKind,
		actor *AccessRole,
		relation AccessRelation,
		column AccessColumn,
		privilege string,
	) (value, exists bool, err error)
}

// AccessRole is a role argument of pg_has_role: an OID, or a name the
// runtime looks up in the statement's role snapshot.
type AccessRole struct {
	ByOID bool
	OID   uint32
	Name  string
}

// AccessRelation is the relation argument of row_security_active: an OID, or
// the regclass text the runtime resolves on the statement's search path.
type AccessRelation struct {
	ByOID bool
	OID   uint32
	Name  string
}

// AccessColumn preserves the independent text/smallint released formal axis.
type AccessColumn struct {
	ByNumber bool
	Number   int32
	Name     string
}
