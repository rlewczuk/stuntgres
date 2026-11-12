package exec

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

var _ functions.CatalogInquiryRuntime = (*Context)(nil)

func (c *Context) FormatType(oid uint32, typmod int32, specified bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing type inquiry snapshot")
	}
	return host.CatalogInquiry().FormatType(oid, typmod, specified, result)
}

func (c *Context) BaseType(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing type inquiry snapshot")
	}
	return host.CatalogInquiry().BaseType(oid, result)
}

func (c *Context) CatalogUserName(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing catalog role-name snapshot")
	}
	return host.CatalogInquiry().CatalogUserName(oid, result)
}

func (c *Context) TablespaceLocation(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing tablespace inquiry snapshot")
	}
	return host.CatalogInquiry().TablespaceLocation(oid, result)
}

func (c *Context) TablespaceDatabase(oid uint32, result *sqltype.Descriptor) (sqltype.Value, bool, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, false, fmt.Errorf("stuntgres: missing tablespace inquiry snapshot")
	}
	return host.CatalogInquiry().TablespaceDatabase(oid, result)
}

func (c *Context) SizeInquiry(kind functions.SizeKind, arg sqltype.Value, fork string, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing size inquiry snapshot")
	}
	return host.CatalogInquiry().SizeInquiry(kind, arg, fork, result)
}

func (c *Context) DatabaseFilesInquiry(kind functions.DatabaseFilesKind, arg, second sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing database files inquiry snapshot")
	}
	return host.CatalogInquiry().DatabaseFilesInquiry(kind, arg, second, result)
}

func (c *Context) PartitionTree(oid uint32, result *sqltype.Descriptor) (expr.SourceCursor, error) {
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing partition inquiry snapshot")
	}
	return host.CatalogInquiry().PartitionTree(oid, result)
}

func (c *Context) PartitionAncestors(oid uint32, result *sqltype.Descriptor) (expr.SourceCursor, error) {
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing partition inquiry snapshot")
	}
	return host.CatalogInquiry().PartitionAncestors(oid, result)
}

func (c *Context) PartitionRoot(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing partition inquiry snapshot")
	}
	return host.CatalogInquiry().PartitionRoot(oid, result)
}

func (c *Context) RelationIsPublishable(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing publication inquiry snapshot")
	}
	return host.CatalogInquiry().RelationIsPublishable(oid, result)
}

func (c *Context) PublicationTables(names sqltype.Value, result *sqltype.Descriptor) (expr.SourceCursor, error) {
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing publication inquiry snapshot")
	}
	return host.CatalogInquiry().PublicationTables(names, result)
}

func (c *Context) CommentInquiry(kind functions.CommentInquiryKind, values [2]sqltype.Value, provenance expr.Info, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing comment snapshot")
	}
	return host.CatalogInquiry().CommentInquiry(c, kind, values, provenance, result)
}

func (c *Context) DeparseInquiry(signature functions.DeparseSignature, values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing deparse catalog snapshot")
	}
	return host.CatalogInquiry().DeparseInquiry(c, signature, values, result)
}

func (c *Context) IndexProperty(kind functions.IndexPropertyKind, oid uint32, ordinalValue sqltype.Value, property string) (value, known bool, err error) {
	host := c.LiveHost()
	if host == nil {
		return false, false, fmt.Errorf("stuntgres: missing index property catalog snapshot")
	}
	return host.CatalogInquiry().IndexProperty(kind, oid, ordinalValue, property)
}

func (c *Context) LookupObjectAddress(values [3]sqltype.Value) (ids.ObjectAddress, error) {
	host := c.LiveHost()
	if host == nil {
		return ids.ObjectAddress{}, fmt.Errorf("stuntgres: missing object address snapshot")
	}
	return host.CatalogInquiry().LookupObjectAddress(c, values)
}

func (c *Context) IdentifyObject(values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing object address snapshot")
	}
	return host.CatalogInquiry().IdentifyObject(c, values, result)
}

func (c *Context) IdentifyObjectAddress(values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing object address snapshot")
	}
	return host.CatalogInquiry().IdentifyObjectAddress(c, values, result)
}

func (c *Context) DescribeObject(values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing object address snapshot")
	}
	return host.CatalogInquiry().DescribeObject(c, values, result)
}

func (c *Context) VisibilityInquiry(kind functions.VisibilityInquiryKind, value sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing statement authority")
	}
	return host.CatalogInquiry().VisibilityInquiry(kind, value, result)
}
