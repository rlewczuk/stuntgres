package core

import (
	"fmt"

	"stuntgres/internal/engine/core/inquiry"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

// The function host enters core/inquiry with the statement host.

func (h *functionHost) FormatType(oid uint32, typmod int32, specified bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.FormatType(h.host(), oid, typmod, specified, result)
}

func (h *functionHost) BaseType(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.BaseType(h.host(), oid, result)
}

func (h *functionHost) CatalogUserName(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.CatalogUserName(h.host(), oid, result)
}

func (h *functionHost) TablespaceLocation(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.TablespaceLocation(h.host(), oid, result)
}

func (h *functionHost) TablespaceDatabase(oid uint32, result *sqltype.Descriptor) (sqltype.Value, bool, error) {
	return inquiry.TablespaceDatabase(h.host(), oid, result)
}

func (h *functionHost) SizeInquiry(kind functions.SizeKind, arg sqltype.Value, fork string, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.SizeInquiry(h.host(), kind, arg, fork, result)
}

func (h *functionHost) DatabaseFilesInquiry(kind functions.DatabaseFilesKind, arg, second sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.DatabaseFilesInquiry(h.host(), kind, arg, second, result)
}

func (h *functionHost) PartitionTree(oid uint32, result *sqltype.Descriptor) (expr.SourceCursor, error) {
	return inquiry.PartitionTree(h.host(), oid, result)
}

func (h *functionHost) PartitionAncestors(oid uint32, result *sqltype.Descriptor) (expr.SourceCursor, error) {
	return inquiry.PartitionAncestors(h.host(), oid, result)
}

func (h *functionHost) PartitionRoot(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.PartitionRoot(h.host(), oid, result)
}

func (h *functionHost) RelationIsPublishable(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.RelationIsPublishable(h.host(), oid, result)
}

func (h *functionHost) PublicationTables(names sqltype.Value, result *sqltype.Descriptor) (expr.SourceCursor, error) {
	return inquiry.PublicationTables(h.host(), names, result)
}

func (h *functionHost) CommentInquiry(
	ctx expr.Context,
	kind functions.CommentInquiryKind,
	values [2]sqltype.Value,
	provenance expr.Info,
	result *sqltype.Descriptor,
) (sqltype.Value, error) {
	return inquiry.CommentInquiry(h.host(), evaluation(ctx), kind, values, provenance, result)
}

func (h *functionHost) DeparseInquiry(
	ctx expr.Context,
	signature functions.DeparseSignature,
	values [3]sqltype.Value,
	result *sqltype.Descriptor,
) (sqltype.Value, error) {
	return inquiry.DeparseInquiry(h.host(), evaluation(ctx), signature, values, result)
}

func (h *functionHost) DescribeObject(ctx expr.Context, values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.DescribeObject(h.host(), evaluation(ctx), values, result)
}

func (h *functionHost) IdentifyObject(ctx expr.Context, values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.IdentifyObject(h.host(), evaluation(ctx), values, result)
}

func (h *functionHost) IdentifyObjectAddress(ctx expr.Context, values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.IdentifyObjectAddress(h.host(), evaluation(ctx), values, result)
}

func (h *functionHost) IndexProperty(kind functions.IndexPropertyKind, oid uint32, ordinalValue sqltype.Value, property string) (value, known bool, err error) {
	return inquiry.IndexProperty(h.host(), kind, oid, ordinalValue, property)
}

func (h *functionHost) LookupObjectAddress(ctx expr.Context, values [3]sqltype.Value) (ids.ObjectAddress, error) {
	return inquiry.LookupObjectAddress(h.host(), evaluation(ctx), values)
}

func (h *functionHost) VisibilityInquiry(kind functions.VisibilityInquiryKind, value sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.VisibilityInquiry(h.host(), kind, value, result)
}

func (h *functionHost) CurrentSchemas(implicit bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.CurrentSchemas(h.host(), implicit, result)
}

func (h *functionHost) IdentityValue(ctx expr.Context, kind functions.IdentityKind, result *sqltype.Descriptor) (sqltype.Value, error) {
	return inquiry.IdentityValue(h.host(), evaluation(ctx), kind, result)
}

func (h *functionHost) MyTempNamespace() (uint32, error) {
	return inquiry.MyTempNamespace(h.host())
}

func (h *functionHost) OtherTempNamespace(oid uint32) (bool, error) {
	return inquiry.OtherTempNamespace(h.host(), oid)
}

func (h *functionHost) ListeningChannels(result *sqltype.Descriptor) ([]sqltype.Value, error) {
	return inquiry.ListeningChannels(h.host(), result)
}

func (h *functionHost) NotificationQueueUsage() (float64, error) {
	return inquiry.NotificationQueueUsage(h.host())
}

func (h *functionHost) BackendMemoryContexts(result *sqltype.Descriptor) ([]sqltype.Value, error) {
	s := h.host().scope()
	if err := session.ValidateOperation(DomainOf(s.Engine()), s.Op); err != nil {
		return nil, err
	}
	ctx := s.Op.Context()
	snapshot, err := captureBackendMemory(ctx, s.Op.Session)
	if err != nil {
		return nil, err
	}
	if result == nil || !result.IsComposite() || result.ID() != 2249 || result.CompositeLen() != 10 {
		return nil, fmt.Errorf("stuntgres: invalid backend memory result record")
	}
	var types [10]*sqltype.Descriptor
	for i := range types {
		types[i] = result.CompositeMember(i).Usage.Type
	}
	rows, err := pgcatalog.BackendMemoryRows(ctx, types, snapshot)
	if err != nil {
		return nil, err
	}
	values := make([]sqltype.Value, len(rows))
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value, err := sqltype.OwnedCompositeValue(result, row)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

func (h *functionHost) TransactionAge(xid uint32) (int32, error) {
	return inquiry.TransactionAge(h.host(), xid)
}

func (h *functionHost) MultiTransactionAge(xid uint32) (int32, error) {
	return inquiry.MultiTransactionAge(h.host(), xid)
}

func (h *functionHost) CurrentTransactionID(assign bool) (uint64, error) {
	return inquiry.CurrentTransactionID(h.host(), assign)
}

func (h *functionHost) CurrentSnapshot() (*sqltype.Snapshot, error) {
	return inquiry.CurrentSnapshot(h.host())
}

func (h *functionHost) TransactionStatus(full uint64) (string, bool, error) {
	return inquiry.TransactionStatus(h.host(), full)
}

func (h *functionHost) TransactionMembers(xid uint32, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	return inquiry.TransactionMembers(h.host(), xid, result)
}

func (h *functionHost) CommitTimestamp(xid uint32) (int64, uint32, bool, error) {
	return inquiry.CommitTimestamp(h.host(), xid)
}

func (h *functionHost) LastCommittedTransaction() (uint32, int64, uint32, bool, error) {
	return inquiry.LastCommittedTransaction(h.host())
}
