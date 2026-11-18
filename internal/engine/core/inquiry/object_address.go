package inquiry

import (
	"fmt"

	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/sqltype"
)

func (rt CatalogRuntime[H]) LookupObjectAddress(ctx expr.Context, values [3]sqltype.Value) (ids.ObjectAddress, error) {
	h := rt.Host
	c, _ := ctx.(*exec.Context)
	if read, _ := h.CommentSnapshot(); read.State() == nil {
		return ids.ObjectAddress{}, fmt.Errorf("stuntgres: missing object address snapshot")
	}
	lookup := h.LookupAddress()
	return lookup.Lookup(c.Context, values)
}

func (rt CatalogRuntime[H]) IdentifyObject(_ expr.Context, values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return identifyObjectValues(rt.Host, values, result, functions.IdentifyObject)
}

func (rt CatalogRuntime[H]) IdentifyObjectAddress(_ expr.Context, values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return identifyObjectValues(rt.Host, values, result, functions.IdentifyObjectAddress)
}

func (rt CatalogRuntime[H]) DescribeObject(_ expr.Context, values [3]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return identifyObjectValues(rt.Host, values, result, functions.DescribeObject)
}
func identifyObjectValues(
	h CatalogHost,
	values [3]sqltype.Value,
	result *sqltype.Descriptor,
	operation functions.ObjectAddressOperation,
) (sqltype.Value, error) {
	read, roles := h.CommentSnapshot()
	if read.State() == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing object address snapshot")
	}
	return regobj.IdentifyValues(read, roles, h.DeparsePath(), values, result, operation, h.Operation().Session.SessionToken)
}
