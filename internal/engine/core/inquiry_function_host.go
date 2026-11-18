package core

import (
	"fmt"

	"stuntgres/internal/engine/core/inquiry"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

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

func (h *functionHost) CatalogInquiry() functions.CatalogInquiryRuntime {
	return inquiry.CatalogRuntime[*statementHost]{Host: h.host()}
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
