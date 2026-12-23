package catalog

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Definitions use stable parent attributes; roots own current live identities.
// Hash equality uses captured immutable buckets; all other reads retain scans.
type IndexKey struct {
	Attribute        int32
	Desc, NullsFirst bool
	Derived          *DerivedIndexKey
	Collation        uint32
	CollationRef     sqltype.CollationRef
	Class            sqltype.IndexClass
	ExplicitClass    bool
	ClassOptions     IndexClassOptions
}

// Usage is the key's usage over its column's: an explicit key collation wins.
func (k IndexKey) Usage(column sqltype.Usage) sqltype.Usage {
	if k.Collation != 0 {
		column.Collation = sqltype.CollationRef{ID: k.Collation, Derivation: sqltype.Default}
		if k.CollationRef.Valid() && k.CollationRef.ID == k.Collation {
			column.Collation = k.CollationRef
		}
	}
	return column
}

// IndexClassOptions is a comparable capture of the supplied option. The
// zero value is absent; Text preserves spelling independently of Value.
type IndexClassOptions struct {
	Name     string
	Value    int64
	Siglen   int64
	Text     string
	Explicit bool
}

func (o IndexClassOptions) EffectiveSiglen() int64 {
	if o.Explicit || o.Siglen != 0 {
		return o.Siglen
	}
	return 124
}

func (o IndexClassOptions) OptionName() string {
	if o.Name != "" {
		return o.Name
	}
	if o.Explicit {
		return "siglen"
	}
	return ""
}

type IndexDefinition struct {
	Method             IndexMethod
	Catalog            *CatalogIndexIdentity // Declared system catalog index provenance.
	MethodOID          ids.OID
	Parent             ids.ObjectAddress
	PartitionParent    ids.ObjectAddress
	Keys               []IndexKey
	Include            []int32
	CheckedGiSTLeaf    bool // Enroll writes before RETURNING; not callback authority.
	Unique             bool
	NullsNotDistinct   bool
	ReplicaIdentity    bool
	Constraint         *BackingConstraint
	Ready, Valid, Live bool
	Clustered          bool
	Predicate          *IndexPredicate
	Exclusion          []sqltype.ExclusionOperator
}

// MethodIdentity is the declared SQL method, independent of its implementation.
func (d *IndexDefinition) MethodIdentity() ids.OID { return d.MethodOID }

// StorageType reports the catalog key type override, not the logical key
// held by the index root. An operator class override precedes the AM default.
func (d *IndexDefinition) StorageType(slot int) sqltype.ID {
	if slot < 0 || slot >= len(d.Keys) {
		return 0
	}
	if typ := d.Keys[slot].Class.StorageOID(); typ != 0 {
		return sqltype.ID(typ)
	}
	if d.Method == HashMethod {
		return sqltype.Int4
	}
	return 0
}

func (d *IndexDefinition) PublishState() (ready, valid, live bool) {
	return d.Ready, d.Valid, d.Live
}
