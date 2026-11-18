package inquiry

import (
	"fmt"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// DatabaseFilesInquiry answers catalog-only absence, never inventing physical storage.
func (rt CatalogRuntime[H]) DatabaseFilesInquiry(
	kind functions.DatabaseFilesKind,
	arg, second sqltype.Value,
	result *sqltype.Descriptor,
) (sqltype.Value, error) {
	h := rt.Host
	if err := h.Operation().Context().Err(); err != nil {
		return sqltype.Value{}, err
	}
	h.LockEngine()
	defer h.UnlockEngine()
	retained, err := h.InquiryCatalog()
	if err != nil {
		return sqltype.Value{}, err
	}
	if retained.Epoch() != h.CatalogEpochLocked() {
		return sqltype.Value{}, ids.ErrCatalogReplaced
	}
	if kind == functions.FilenodeRelation {
		if _, err := arg.OID(); err != nil {
			return sqltype.Value{}, err
		}
		if _, err := second.OID(); err != nil {
			return sqltype.Value{}, err
		}
		// No PostgreSQL physical mappings exist in this engine, including temporary ones.
		return sqltype.Null(result), nil
	}
	if kind != functions.RelationFilenode && kind != functions.RelationFilepath {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid database files inquiry kind")
	}
	oid, err := arg.ClassOID()
	if err != nil {
		return sqltype.Value{}, err
	}
	view := h.PrivateCatalogLocked(h.PendingCatalog())
	relation, found := view.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(oid)})
	if !found {
		return sqltype.Null(result), nil
	}
	switch pgcatalog.ClassKind(view, relation) {
	case "r", "i", "S", "t", "m":
		if kind == functions.RelationFilenode {
			return sqltype.Value{}, sqlstate.New(
				"0A000",
				"pg_relation_filenode is not supported: the embedded engine has no physical PostgreSQL relation filenode mapping",
			)
		}
		return sqltype.Value{}, sqlstate.New("0A000", "pg_relation_filepath is not supported: the embedded engine has no physical PostgreSQL relation file paths")
	default:
		return sqltype.Null(result), nil
	}
}
