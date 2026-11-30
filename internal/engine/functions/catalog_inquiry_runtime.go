package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// CatalogInquiryRuntime borrows captured statement authority for catalog-backed
// operations. Children are evaluated by their immutable owners before this seam.
type CatalogInquiryRuntime interface {
	FormatType(uint32, int32, bool, *sqltype.Descriptor) (sqltype.Value, error)
	OIDVectorTypes(sqltype.Value, bool, *sqltype.Descriptor) (sqltype.Value, error)
	BaseType(uint32, *sqltype.Descriptor) (sqltype.Value, error)
	CatalogUserName(uint32, *sqltype.Descriptor) (sqltype.Value, error)
	TablespaceLocation(uint32, *sqltype.Descriptor) (sqltype.Value, error)
	TablespaceDatabase(uint32, *sqltype.Descriptor) (sqltype.Value, bool, error)
	SizeInquiry(SizeKind, sqltype.Value, string, *sqltype.Descriptor) (sqltype.Value, error)
	DatabaseFilesInquiry(DatabaseFilesKind, sqltype.Value, sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
	PartitionTree(uint32, *sqltype.Descriptor) (expr.SourceCursor, error)
	PartitionAncestors(uint32, *sqltype.Descriptor) (expr.SourceCursor, error)
	PartitionRoot(uint32, *sqltype.Descriptor) (sqltype.Value, error)
	RelationIsPublishable(uint32, *sqltype.Descriptor) (sqltype.Value, error)
	PublicationTables(sqltype.Value, *sqltype.Descriptor) (expr.SourceCursor, error)
	DeparseInquiry(expr.Context, DeparseSignature, [3]sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
	CommentInquiry(expr.Context, CommentInquiryKind, [2]sqltype.Value, expr.Info, *sqltype.Descriptor) (sqltype.Value, error)
	VisibilityInquiry(VisibilityInquiryKind, sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
	IndexProperty(IndexPropertyKind, uint32, sqltype.Value, string) (bool, bool, error)
	IdentifyObject(expr.Context, [3]sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
	IdentifyObjectAddress(expr.Context, [3]sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
	LookupObjectAddress(expr.Context, [3]sqltype.Value) (ids.ObjectAddress, error)
	DescribeObject(expr.Context, [3]sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
}

// CatalogInquiryHost is a function host that hands out its
// CatalogInquiryRuntime without allocating.
type CatalogInquiryHost interface{ CatalogInquiry() CatalogInquiryRuntime }

// catalogInquiryRuntime is the CatalogInquiryRuntime of c's function host;
// false when c has no live statement.
func catalogInquiryRuntime(c expr.Context) (CatalogInquiryRuntime, bool) {
	host, ok := c.FunctionHost().(CatalogInquiryHost)
	if !ok {
		return nil, false
	}
	return host.CatalogInquiry(), true
}
