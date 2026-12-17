package sqltype

// PostgreSQLAttributeFacts is the released 64-bit pg_type storage contract,
// independent of native value representation or codec executability.
type PostgreSQLAttributeFacts struct {
	Length             int16
	ByValue            bool
	Alignment, Storage string
}

// AttributeFacts follows REL_18_0 pg_type.dat and genbki's generated arrays.
// Domains retain their identity but inherit these physical facts from the base.
func (d *Descriptor) AttributeFacts() PostgreSQLAttributeFacts {
	if d.IsDomain() {
		return d.base.Type.AttributeFacts()
	}
	f := PostgreSQLAttributeFacts{Length: d.PostgreSQLTypeLength(), Alignment: "i", Storage: "p"}
	if d.IsCatalogVector() {
		return f
	}
	if d.IsArray() {
		f.Alignment, f.Storage = "i", "x"
		if d.element.AttributeFacts().Alignment == "d" {
			f.Alignment = "d"
		}
		return f
	}
	if d.IsComposite() {
		f.Alignment, f.Storage = "d", "x"
		return f
	}
	if d.IsEnum() {
		f.ByValue = true
		return f
	}
	if d.IsRange() || d.IsMultirange() {
		f.Storage = "x"
		if d.RangeType().rangeSubtype.AttributeFacts().Alignment == "d" {
			f.Alignment = "d"
		}
		return f
	}
	if d.IsCube() {
		f.Alignment = "d"
		return f
	}
	if d.IsVector() || d.IsHalfvec() || d.IsSparsevec() {
		f.Storage = "e"
		return f
	}
	if d.IsGiSTStorageKey() {
		if f.Length == -1 {
			f.Storage = "x"
		}
		return f
	}
	if d.IsCitext() || d.IsHstore() || d.IsLquery() || d.IsLtree() || d.IsLtxtquery() {
		f.Storage = "x"
		return f
	}
	if d.IsISN() {
		f.ByValue, f.Alignment = true, "d"
		return f
	}
	layout := scalarLayoutFor(d.id)
	f.Alignment, f.Storage, f.ByValue = layout.alignment, layout.storage, layout.byValue
	return f
}

// CatalogNullUsage grants result-only NULL authority to fixed, self-owned
// catalog descriptors. Copies and user-created lookalikes have no authority.
func (u Usage) CatalogNullUsage() bool {
	d := u.Type
	if d == nil ||
		d.catalogNullOwner != d ||
		d.namespace != "pg_catalog" ||
		!d.lookupOnly ||
		d.base.Type != nil ||
		u.Typmod != -1 ||
		u.Collation != (CollationRef{}) {
		return false
	}
	switch d.id {
	case AnyArray:
		return d.name == "anyarray" && d.element == nil
	case PgStatistic:
		return d.name == "pg_statistic" && d.element == nil && d.composite != nil && len(d.composite.members) == 31
	case PgStatisticArray:
		return d.name == "_pg_statistic" && d.element != nil && d.element.id == PgStatistic && d.element.catalogNullOwner == d.element
	}
	return false
}

func CatalogResultNull(u Usage) Value {
	if !u.CatalogNullUsage() {
		panic("invalid catalog NULL usage")
	}
	return Value{typ: u.Type, null: true}
}

// ResultNull is query padding, not declared-type admission. Ordinary NULL's
// concrete-only invariant remains unchanged for codecs and stored definitions.
func ResultNull(u Usage) Value {
	if u.CatalogNullUsage() {
		return CatalogResultNull(u)
	}
	return Null(u.Type)
}

// ValidResult preserves captured descriptor identity and checks restricted
// catalog payloads without granting general pseudo-type storage authority.
func (v Value) ValidResult(u Usage) bool {
	if v.typ == u.Type && u.CatalogNullUsage() {
		return v.validStatisticResult()
	}
	if v.typ == u.Type && u.QueryNullUsage() && v.typ.ID() == PgDDLCommand && v.ddlCommandPayload() != nil && !v.null {
		return true
	}
	if v.typ == u.Type && v.null && u.QueryNullUsage() {
		return true
	}
	if v.typ == nil || v.typ != u.Type || !v.typ.Concrete() {
		return false
	}
	if v.null {
		return true
	}
	base := v.typ.BaseType()
	switch {
	case base.id == PgNodeTree:
		return canonicalTreeType(base) && v.validNodeTree()
	case base.id == XML:
		return v.validXML()
	case base.IsSeg():
		return v.segPayload().valid()
	case base.IsGtrgm():
		return false
	case base.IsCatalogVector():
		return v.validCatalogVectorPayload()
	case base.IsHstore():
		return v.validHstore()
	case base.IsEan13():
		return v.validEan13()
	case base.IsIsbn():
		return v.validIsbn()
	case base.IsIsbn13():
		return v.validIsbn13()
	case base.IsIsmn():
		return v.validIsmn()
	case base.IsIsmn13():
		return v.validIsmn13()
	case base.IsIssn():
		return v.validIssn()
	case base.IsIssn13():
		return v.validIssn13()
	case base.IsUpc():
		return v.validUpc()
	default:
		return true
	}
}
