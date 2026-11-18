package inquiry

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/session"

	"stuntgres/internal/sqltype"
)

func (rt CatalogRuntime[H]) CatalogUserName(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	h := rt.Host
	read, roles := h.CommentSnapshot()
	if read.State() == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing catalog role-name snapshot")
	}
	domain := h.RoleDomain()
	if !roles.BelongsTo(domain) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: foreign catalog role-name snapshot")
	}
	role, found := roles.Find(domain.Principal(uint64(oid)))
	if found {
		return sqltype.String(result, role.Name), nil
	}
	return sqltype.String(result, "unknown (OID="+strconv.FormatUint(uint64(oid), 10)+")"), nil
}

func (rt CatalogRuntime[H]) TablespaceLocation(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	view, err := rt.Host.InquiryCatalog()
	if err != nil {
		return sqltype.Value{}, err
	}
	return schemadef.TablespaceLocation(view, oid, result)
}

func (rt CatalogRuntime[H]) TablespaceDatabase(oid uint32, result *sqltype.Descriptor) (sqltype.Value, bool, error) {
	h := rt.Host
	view, err := h.InquiryCatalog()
	if err != nil {
		return sqltype.Value{}, false, err
	}
	value, present, warning, err := schemadef.TablespaceDatabase(view, oid, result)
	if warning != nil {
		h.Operation().EmitNotice(session.LevelWarning, *warning)
	}
	return value, present, err
}
