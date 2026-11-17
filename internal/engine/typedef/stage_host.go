package typedef

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// StageHost is what the type stage handlers need from the engine for one
// statement: the shared ddl.Host and ddl.TypeStaging plus the type methods
// below. Every method runs with Engine.mu held; none takes or releases it,
// and none waits on the lock manager.
type StageHost interface {
	ddl.Host
	ddl.TypeStaging
	ddl.ObservedDependencies
	ddl.RestoreDestination
	ddl.RowTypeStaging
	ddl.ColumnTypeResolver
	ddl.TemporaryStaging
	ddl.NamedTypeResolver

	AllocateEnumMember() (int64, error)

	// ReplaceUnsynchronized replaces d without re-deriving a row type.
	ReplaceUnsynchronized(catalog.Descriptor) error
	// Only pure domain name/namespace edits preserve executable plan identity.
	ReplaceDomainIdentity(*catalog.Type) error
	RemoveDomainCheck(d *catalog.Type, oid ids.OID) error
	FindCollation(ddl.Authority, parser.ObjectName) (*catalog.Collation, error)
	ResolveDomainBase(parser.TypeName) (sqltype.Usage, error)
	RangeClass(ddl.Authority, sqltype.Usage, *parser.ObjectName) (sqltype.IndexClass, error)

	BindDomainDefault(auth ddl.Authority, d *catalog.Type, raw parser.Expr, input sqltype.InputEnvironment, output sqltype.OutputEnvironment) error
	BindDomainConstraints(auth ddl.Authority, d *catalog.Type, raw []parser.ColumnConstraint, input sqltype.InputEnvironment) error

	NewCompositeRelation(
		namespace ids.ObjectAddress,
		name string,
		owner authorization.PrincipalRef,
		columns []catalog.Column,
		index map[string]int,
	) (*catalog.Relation, error)
}
