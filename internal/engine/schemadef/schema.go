package schemadef

import (
	"fmt"
	"strings"
	"stuntgres/internal/engine/ddl"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"

	"stuntgres/internal/sqlstate"
)

func schemaReserved(name string) error {
	if strings.HasPrefix(name, "pg_") {
		return detailError("42939", fmt.Sprintf(`unacceptable schema name "%s"`, name), `The prefix "pg_" is reserved for system schemas.`)
	}
	return nil
}

// lookupSchema finds the schema called name in read.
func lookupSchema(read catalog.Read, name string) (*catalog.Namespace, error) {
	a, ok := read.LookupName(ids.NameKey{ClassID: ids.NamespaceClassID, Name: name})
	if !ok {
		return nil, sqlstate.New("3F000", fmt.Sprintf(`schema "%s" does not exist`, name))
	}
	d, ok := read.Namespace(a)
	if !ok {
		return nil, fmt.Errorf("stuntgres: invalid namespace descriptor")
	}
	return d, nil
}

// checkSchemaOwner requires auth to own the schema d.
func checkSchemaOwner(h ddl.AuthorityAccess, auth ddl.Authority, d *catalog.Namespace) error {
	return ddl.Check(h, auth, access.Requirement{Object: ddl.ObjectRef(h, auth, d.Address()), OwnerOnly: true})
}

// checkDatabaseCreate requires CREATE on the current database, as creating
// or renaming a schema does.
func checkDatabaseCreate(view access.View, auth ddl.Authority) error {
	ref := view.CatalogOwner.Domain.Ref(view.Catalog.Epoch(), view.CatalogOwner.DatabaseAddress())
	rights, err := view.Effective(auth, ref, false)
	if err != nil {
		return err
	}
	if rights&authorization.CreatePrivilege == 0 {
		name := ""
		if database, ok := view.Catalog.Database(view.CatalogOwner.DatabaseAddress()); ok {
			name = database.Name()
		}
		if name == "" {
			name = "stuntgres" // The unnamed native Engine's existing database display.
		}
		return sqlstate.New("42501", "permission denied for database "+name)
	}
	return nil
}
