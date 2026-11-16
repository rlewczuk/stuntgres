package role

import (
	"context"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/parser"
)

// Host is what the role decisions made outside a catalog stage need from the
// engine for one statement: GRANT targets, DROP ROLE dependencies and ALTER
// OWNER checks. Every method runs with Engine.mu held, never reads a catalog
// stage and never runs a provider callback.
type Host interface {
	ddl.OperationContext
	ddl.AuthorityAccess
	ddl.NamespaceSearch
	ddl.RelationResolver

	// ArgumentTypes captures regtype input once for auth and returns the
	// resolver of routine argument types it binds to the operation.
	ArgumentTypes(auth ddl.Authority) (func(context.Context, parser.TypeName) (uint32, error), error)
	// CanonicalParameter folds a GRANT ON PARAMETER name to its setting key.
	CanonicalParameter(name string) (string, error)
	// GrantParameter returns the parameter's ACL identity, or an unpublished
	// baseline identity when it has none.
	GrantParameter(auth ddl.Authority, key string) (*catalog.Parameter, error)
	// OtherDatabaseDependencies captures local-object dependencies in other
	// registered databases; shared database descriptors are already in Catalog.
	OtherDatabaseDependencies(role authorization.PrincipalRef) []access.RoleDependency
	// DescribeRoleDependency renders one DROP ROLE dependency detail line.
	DescribeRoleDependency(auth ddl.Authority, dep access.RoleDependency) string
}

// StageHost is what REASSIGN OWNED and DROP OWNED staging needs: the shared
// DDL host over the statement's stage, its observed dependencies, object
// removal and the stage as an OwnedCleanupStage.
type StageHost interface {
	ddl.Host
	ddl.ObservedDependencies
	ddl.DropRootSelector

	// OwnerStage is the statement's stage.
	OwnerStage() OwnedCleanupStage
}
