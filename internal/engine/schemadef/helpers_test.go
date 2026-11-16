package schemadef

import (
	"testing"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// fixture is one catalog owner with a seeded role root, a current database
// and one TEMP namespace, without an engine.
type fixture struct {
	owner     *catalog.Owner
	read      catalog.Read
	record    *access.RoleRecord
	temporary *catalog.Namespace
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	sessions := &ids.Domain{}
	f := fixture{owner: &catalog.Owner{Domain: &ids.Domain{}, Principals: &authorization.Domain{}}}
	bootstrap := f.owner.Principals.Principal(authorization.BootstrapPrincipalID)
	state := catalog.NewState(1)
	database := &catalog.Database{ObjectAddress: catalog.CurrentDatabaseAddress, ObjectRevision: 1, ObjectName: "memory", Owner: bootstrap, AllowConnections: true, ConnectionLimit: -1, DefaultTablespace: catalog.DefaultTablespaceOID}
	f.temporary = &catalog.Namespace{ObjectAddress: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 30000}, ObjectName: "pg_temp_1", ObjectRevision: 1, Owner: bootstrap, Temporary: sessions.Session(1)}
	for _, d := range []catalog.Descriptor{database, f.temporary} {
		state.SetDescriptor(d.Address(), d)
		state.BindName(catalog.DescriptorNameKey(d), d.Address())
	}
	f.read = catalog.NewRead(f.owner, state)
	f.record = &access.RoleRecord{Root: authorization.Seed(f.owner.Principals), Revision: 1}
	return f
}

// view captures the fixture as current, a seeded role.
func (f fixture) view(t *testing.T, current string) access.View {
	t.Helper()
	roles := access.RoleRead(f.owner, f.owner.Principals, f.read, f.record)
	actor := roles.LookupRef(current)
	if actor == (authorization.PrincipalRef{}) {
		t.Fatalf("role %s missing", current)
	}
	bootstrap := f.owner.Principals.Principal(authorization.BootstrapPrincipalID)
	state := authorization.RoleState{Authenticated: bootstrap, SessionUser: bootstrap, CurrentUser: actor}
	return access.View{CatalogOwner: f.owner, Catalog: f.read, PairedCatalog: f.read, RoleRecord: f.record, Roles: roles, State: state, SessionRoleState: state, Revision: 1}
}

// authority is a ddl.Authority whose session owns temporary.
type authority struct{ temporary ids.ObjectAddress }

func (a authority) TemporaryNamespace() ids.ObjectAddress       { return a.temporary }
func (a authority) ReferencePath() ([]ids.ObjectAddress, error) { return nil, nil }
func (authority) DDLAuthority()                                 {}
