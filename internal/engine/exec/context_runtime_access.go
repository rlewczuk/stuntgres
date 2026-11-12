package exec

import (
	"fmt"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// The ACL SQL functions borrow the executing statement's authority through
// this capability. Each inquiry holds e.mu only for its own catalog and role
// reads and caches nothing on the expression or statement.
var _ functions.ACLRuntime = (*Context)(nil)

func (c *Context) ACLAuthority() *sqltype.ACLAuthority {
	host := c.LiveHost()
	if host == nil {
		return nil
	}
	return host.ACLAuthority()
}

func (c *Context) ObjectACL(address ids.ObjectAddress, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: object ACL inquiry lacks statement authority")
	}
	return host.ObjectACL(c, address, result)
}

func (c *Context) RoleMembership(actor *functions.AccessRole, target functions.AccessRole, privilege string) (bool, error) {
	host := c.LiveHost()
	if host == nil {
		return false, fmt.Errorf("stuntgres: access inquiry lacks statement authority")
	}
	return host.RoleMembership(c, actor, target, privilege)
}

func (c *Context) RowSecurityActive(relation functions.AccessRelation) (bool, error) {
	host := c.LiveHost()
	if host == nil {
		return false, fmt.Errorf("stuntgres: access inquiry lacks statement authority")
	}
	return host.RowSecurityActive(c, relation)
}

func (c *Context) ObjectPrivilege(kind functions.AccessKind, actor *functions.AccessRole, object functions.AccessRole, privilege string) (bool, bool, error) {
	host := c.LiveHost()
	if host == nil {
		return false, false, fmt.Errorf("stuntgres: access inquiry lacks statement authority")
	}
	return host.ObjectPrivilege(c, kind, actor, object, privilege)
}

func (c *Context) RelationPrivilege(kind functions.AccessKind, actor *functions.AccessRole, relation functions.AccessRelation, column functions.AccessColumn, privilege string) (bool, bool, error) {
	host := c.LiveHost()
	if host == nil {
		return false, false, fmt.Errorf("stuntgres: access inquiry lacks statement authority")
	}
	return host.RelationPrivilege(c, kind, actor, relation, column, privilege)
}
