package index

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
)

// MethodInitializer is the capability that instantiates an index access
// method (see the capability rules in package ddl). core.DDLHost implements
// it.
type MethodInitializer interface {
	// InitializeIndexMethod invokes the static factory of the selected
	// handler and returns the operation authority this DDL statement
	// consumes. It never releases or reacquires Engine.Mu.
	InitializeIndexMethod(auth ddl.Authority, method *catalog.AccessMethod) (catalog.IndexMethod, error)
}
