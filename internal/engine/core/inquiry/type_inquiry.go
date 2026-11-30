package inquiry

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/sqltype"
)

// Type inquiries borrow the execution frontier's coherent catalog and authorized
// relation/type path, including TEMP. Evaluation never consults live settings.
func (rt CatalogRuntime[H]) FormatType(oid uint32, typmod int32, specified bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	read, relations, _ := rt.Host.VisibilitySnapshot()
	if read.State() == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing type inquiry snapshot")
	}
	text, err := regobj.FormatType(read, relations, sqltype.ID(oid), typmod, specified)
	if err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.String(result, text), nil
}

func (rt CatalogRuntime[H]) OIDVectorTypes(vector sqltype.Value, quoteAll bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	read, relations, _ := rt.Host.VisibilitySnapshot()
	if read.State() == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing type inquiry snapshot")
	}
	length := vector.ArrayLen()
	if length == 0 {
		return sqltype.String(result, ""), nil
	}
	format := func(i int) (string, error) {
		oid, err := vector.ArrayElement(i).OID()
		if err != nil {
			return "", err
		}
		if quoteAll {
			return regobj.FormatDeclarationType(read, relations, sqltype.ID(oid), catalog.QuoteIdentifier)
		}
		return regobj.FormatType(read, relations, sqltype.ID(oid), -1, false)
	}
	first, err := format(0)
	if err != nil {
		return sqltype.Value{}, err
	}
	if length == 1 {
		return sqltype.String(result, first), nil
	}
	var names strings.Builder
	names.WriteString(first)
	for i := 1; i < length; i++ {
		name, err := format(i)
		if err != nil {
			return sqltype.Value{}, err
		}
		names.WriteString(", ")
		names.WriteString(name)
	}
	return sqltype.String(result, names.String()), nil
}

func (rt CatalogRuntime[H]) BaseType(oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	read, _, _ := rt.Host.VisibilitySnapshot()
	if read.State() == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing type inquiry snapshot")
	}
	id, found := regobj.BaseType(read, sqltype.ID(oid))
	if !found {
		return sqltype.Null(result), nil
	}
	return sqltype.RegtypeValue(result, uint32(id))
}
