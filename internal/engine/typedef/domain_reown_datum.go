package typedef

import (
	"fmt"

	"stuntgres/internal/sqltype"
)

// domainScalarFamily describes one reownable imported scalar family. The table
// order is the remap cascade order.
type domainScalarFamily struct {
	name    string
	matches func(*sqltype.Descriptor) bool
	remap   func(sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
	check   func(src sqltype.Value, srcType, dstType *sqltype.Descriptor) error
}

var domainScalarFamilies = []domainScalarFamily{
	{name: "Hstore", matches: (*sqltype.Descriptor).IsHstore, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapHstore(d) }},
	{name: "Seg", matches: (*sqltype.Descriptor).IsSeg, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapSeg(d) }},
	{name: "QueryInt", matches: (*sqltype.Descriptor).IsQueryInt, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapQueryInt(d) }},
	{name: "IntbigGkey", matches: (*sqltype.Descriptor).IsIntbigGkey, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapIntbigGkey(d) }},
	{name: "Gtrgm", matches: (*sqltype.Descriptor).IsGtrgm, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapGtrgm(d) }},
	{
		name:    "GiSTStorageKey",
		matches: (*sqltype.Descriptor).IsGiSTStorageKey,
		check: func(src sqltype.Value, srcType, dstType *sqltype.Descriptor) error {
			if !src.IsNull() || !dstType.IsGiSTStorageKey() || srcType.PostgreSQLTypeLength() != dstType.PostgreSQLTypeLength() {
				return fmt.Errorf("stuntgres: invalid imported GiST storage key")
			}
			return nil
		},
		remap: func(_ sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return sqltype.Null(d), nil },
	},
	{name: "Ghstore", matches: (*sqltype.Descriptor).IsGhstore, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapGhstore(d) }},
	{name: "LtreeGiST", matches: (*sqltype.Descriptor).IsLtreeGiST, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapLtreeGiST(d) }},
	{name: "Lquery", matches: (*sqltype.Descriptor).IsLquery, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapLquery(d) }},
	{name: "Ltxtquery", matches: (*sqltype.Descriptor).IsLtxtquery, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapLtxtquery(d) }},
	{name: "Ltree", matches: (*sqltype.Descriptor).IsLtree, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapLtree(d) }},
	{name: "Cube", matches: (*sqltype.Descriptor).IsCube, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapCube(d) }},
	{name: "Citext", matches: (*sqltype.Descriptor).IsCitext, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapCitext(d) }},
	{name: "Ean13", matches: (*sqltype.Descriptor).IsEan13, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapEan13(d) }},
	{name: "Isbn", matches: (*sqltype.Descriptor).IsIsbn, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapIsbn(d) }},
	{name: "Isbn13", matches: (*sqltype.Descriptor).IsIsbn13, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapIsbn13(d) }},
	{name: "Ismn", matches: (*sqltype.Descriptor).IsIsmn, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapIsmn(d) }},
	{name: "Ismn13", matches: (*sqltype.Descriptor).IsIsmn13, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapIsmn13(d) }},
	{name: "Issn", matches: (*sqltype.Descriptor).IsIssn, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapIssn(d) }},
	{name: "Issn13", matches: (*sqltype.Descriptor).IsIssn13, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapIssn13(d) }},
	{name: "Upc", matches: (*sqltype.Descriptor).IsUpc, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapUpc(d) }},
	{name: "Vector", matches: (*sqltype.Descriptor).IsVector, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapVector(d) }},
	{name: "Halfvec", matches: (*sqltype.Descriptor).IsHalfvec, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapHalfvec(d) }},
	{name: "Sparsevec", matches: (*sqltype.Descriptor).IsSparsevec, remap: func(v sqltype.Value, d *sqltype.Descriptor) (sqltype.Value, error) { return v.RemapSparsevec(d) }},
}

func domainScalarFamilyOf(d *sqltype.Descriptor) *domainScalarFamily {
	for i := range domainScalarFamilies {
		if domainScalarFamilies[i].matches(d) {
			return &domainScalarFamilies[i]
		}
	}
	return nil
}

// Only an explicit catalog identity mapping can reidentify a domain. Ordinary
// Value.Retag remains a checked same-logical-ID generation reownership operation.
func ReownDomainDatum(
	value sqltype.Value,
	target *sqltype.Descriptor,
	collation CollationRemapper,
	imports map[*sqltype.Descriptor]*sqltype.Descriptor,
	aclImport func(sqltype.Value) (sqltype.Value, error),
) (sqltype.Value, error) {
	mapped, err := reownDomainDatum(value, target, collation, imports, aclImport)
	if err != nil {
		return sqltype.Value{}, err
	}
	return mapped.PreserveRepresentation(value), nil
}

func reownDomainDatum(
	value sqltype.Value,
	target *sqltype.Descriptor,
	collation CollationRemapper,
	imports map[*sqltype.Descriptor]*sqltype.Descriptor,
	aclImport func(sqltype.Value) (sqltype.Value, error),
) (sqltype.Value, error) {
	if value.Type().ID() == sqltype.AnyArray && value.Type().Usage().CatalogNullUsage() {
		return value.MapStatisticArray(target, func(element sqltype.Value, usage sqltype.Usage) (sqltype.Value, sqltype.Usage, error) {
			destination := element.Type()
			if imported, ok := imports[destination]; ok {
				destination = imported
			}
			mapped, err := ReownDomainDatum(element, destination, collation, imports, aclImport)
			if err != nil {
				return sqltype.Value{}, sqltype.Usage{}, err
			}
			usage.Type = mapped.Type()
			if collation != nil {
				usage.Collation, err = collation(usage.Collation)
				if err != nil {
					return sqltype.Value{}, sqltype.Usage{}, err
				}
			}
			return mapped, usage, nil
		})
	}
	if source := value.Type().BaseType().RangeType(); source != nil {
		if _, custom := source.RangeDefinition(); custom {
			physicalTarget := target.BaseType()
			if value.Type().BaseType().ID() != physicalTarget.ID() && imports[value.Type().BaseType()] != physicalTarget {
				return sqltype.Value{}, fmt.Errorf("stuntgres: unauthorized imported range identity")
			}
			mode := sqltype.RangeMapGeneration
			if len(imports) != 0 {
				mode = sqltype.RangeMapIdentity
			}
			return value.MapRange(target, mode, func(endpoint sqltype.Value, t *sqltype.Descriptor) (sqltype.Value, error) {
				return ReownDomainDatum(endpoint, t, collation, imports, aclImport)
			})
		}
	}
	if value.Type().BaseType().IsComposite() && target.BaseType().IsComposite() {
		return value.MapComposite(target, func(v sqltype.Value, t *sqltype.Descriptor) (sqltype.Value, error) {
			return ReownDomainDatum(v, t, collation, imports, aclImport)
		})
	}
	if value.Type().BaseType().IsArray() && target.BaseType().IsArray() {
		from, to := value.Type().BaseType().Element().BaseType(), target.BaseType().Element().BaseType()
		if from.IsIntbigGkey() != to.IsIntbigGkey() || from.IsLtreeGiST() != to.IsLtreeGiST() {
			return sqltype.Value{}, fmt.Errorf("stuntgres: foreign imported GiST key array element")
		}
		// Empty and NULL arrays have no elements to enforce import authority.
		if from.IsLtreeGiST() && from != to && imports[from] != to {
			return sqltype.Value{}, fmt.Errorf("stuntgres: unauthorized imported ltree_gist array element generation")
		}
		return value.MapArray(target, func(v sqltype.Value, t *sqltype.Descriptor) (sqltype.Value, error) {
			return ReownDomainDatum(v, t, collation, imports, aclImport)
		})
	}
	if aclImport != nil && value.Type().ContainsACLItem() {
		var err error
		value, err = aclImport(value)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if imported := imports[value.Type().BaseType()]; imported != nil {
		if imported != target.BaseType() ||
			!target.BaseType().IsEnum() &&
				domainScalarFamilyOf(target.BaseType()) == nil {
			return sqltype.Value{}, fmt.Errorf("stuntgres: foreign imported scalar destination")
		}
		physical, err := value.BaseValue()
		if err != nil {
			return sqltype.Value{}, err
		}
		if family := domainScalarFamilyOf(physical.Type()); family == nil {
			physical, err = physical.RemapEnum(target.BaseType())
		} else {
			if family.check != nil {
				if err := family.check(physical, physical.Type(), target.BaseType()); err != nil {
					return sqltype.Value{}, err
				}
			}
			physical, err = family.remap(physical, target.BaseType())
		}
		if err != nil {
			return sqltype.Value{}, err
		}
		if target.IsDomain() {
			return target.Wrap(physical)
		}
		return physical, nil
	}
	if value.Type().ID() == target.ID() &&
		value.Type().BaseType().ID() == target.BaseType().ID() &&
		(!value.Type().IsDomain() || value.Type().Usage().BaseUsage().Collation == target.Usage().BaseUsage().Collation) {
		return value.Retag(target)
	}
	if !value.Type().IsDomain() || !target.IsDomain() {
		return sqltype.Value{}, fmt.Errorf("stuntgres: incompatible imported scalar identity")
	}
	from, to := value.Type().Usage().BaseUsage(), target.Usage().BaseUsage()
	if collation != nil {
		mapped, err := collation(from.Collation)
		if err != nil {
			return sqltype.Value{}, err
		}
		from.Collation = mapped
	}
	if (!from.Type.IsEnum() &&
		!from.Type.IsComposite() &&
		domainScalarFamilyOf(from.Type) == nil &&
		from.Type.ID() != to.Type.ID()) ||
		from.Typmod != to.Typmod ||
		from.Collation != to.Collation {
		return sqltype.Value{}, fmt.Errorf("stuntgres: incompatible imported domain base")
	}
	physical, err := value.BaseValue()
	if err != nil {
		return sqltype.Value{}, err
	}
	physical, err = ReownDomainDatum(physical, to.Type, collation, imports, aclImport)
	if err != nil {
		return sqltype.Value{}, err
	}
	return target.Wrap(physical)
}
