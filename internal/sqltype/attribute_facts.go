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
	switch d.id {
	case Bool, Char:
		f.ByValue, f.Alignment = true, "c"
	case Name, UUID, Unknown, CString:
		f.Alignment = "c"
	case Int2:
		f.ByValue, f.Alignment = true, "s"
	case Tid:
		f.Alignment = "s"
	case Int4,
		Oid,
		Xid,
		Cid,
		Date,
		Float4,
		Regproc,
		Regclass,
		Regtype,
		Regrole,
		Regoper,
		Regoperator,
		Void,
		TableAMHandler,
		IndexAMHandler,
		Regprocedure,
		Any,
		Trigger,
		LanguageHandler,
		AnyElement,
		AnyNonArray,
		FDWHandler,
		TSMHandler,
		AnyEnum,
		Regconfig,
		Regdictionary,
		EventTrigger,
		Regnamespace,
		Regcollation,
		AnyCompatible,
		AnyCompatibleNonArray:
		f.ByValue = true
	case Int8, Float8, Money, Time, Timestamp, Timestamptz, Xid8, PgLSN, PgDDLCommand, Internal:
		f.ByValue, f.Alignment = true, "d"
	case Interval, Timetz, ACLItem, Point, Lseg, Box, Line, Circle:
		f.Alignment = "d"
	case Numeric, Inet, Cidr:
		f.Storage = "m"
	case Bytea,
		Text,
		BPChar,
		VarChar,
		Bit,
		VarBit,
		JSON,
		JSONB,
		JSONPath,
		PgNodeTree,
		XML,
		Refcursor,
		PgNDistinct,
		PgDependencies,
		PgMCVList,
		TSVector,
		PgBrinBloomSummary,
		PgBrinMinmaxMultiSummary:
		f.Storage = "x"
	case DateMultirange:
		f.Storage = "x"
	case TimestampMultirange, TimestamptzMultirange, Path, Polygon, TxidSnapshot, PgSnapshot,
		PgType, PgAttribute, PgProc, PgClass, Record, AnyArray, AnyRange, AnyCompatibleArray, AnyCompatibleRange, AnyMultirange, AnyCompatibleMultirange:
		f.Alignment, f.Storage = "d", "x"
	}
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
	if v.typ == u.Type && u.QueryNullUsage() && v.typ.ID() == PgDDLCommand && v.ddlCommand != nil && !v.null {
		return true
	}
	if v.typ == u.Type && v.null && u.QueryNullUsage() {
		return true
	}
	if v.typ != nil && !v.null && v.typ.BaseType().id == XML && !v.validXML() {
		return false
	}
	if v.typ != nil &&
		!v.null &&
		(v.typ.BaseType().IsSeg() && !v.installed.seg.valid() ||
			v.typ.BaseType().IsCatalogVector() && !v.validCatalogVectorPayload() ||
			v.typ.BaseType().IsHstore() && !v.validHstore()) {
		return false
	}
	return v.typ != nil &&
		v.typ == u.Type &&
		(v.typ.Concrete() || v.null && u.CatalogNullUsage()) &&
		(v.null ||
			(!v.typ.BaseType().IsEan13() || v.validEan13()) &&
				(!v.typ.BaseType().IsIsbn() || v.validIsbn()) &&
				(!v.typ.BaseType().IsIsbn13() || v.validIsbn13()) &&
				(!v.typ.BaseType().IsIsmn() || v.validIsmn()) &&
				(!v.typ.BaseType().IsIsmn13() || v.validIsmn13()) &&
				(!v.typ.BaseType().IsIssn() || v.validIssn()) &&
				(!v.typ.BaseType().IsIssn13() || v.validIssn13()) &&
				(!v.typ.BaseType().IsUpc() || v.validUpc()))
}
