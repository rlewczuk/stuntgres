package sqltype

import (
	"context"
	"strings"
)

type ID uint32

const (
	Bool             ID = 16
	Bytea            ID = 17
	Char             ID = 18
	Name             ID = 19
	Int8             ID = 20
	Int2             ID = 21
	Int2Vector       ID = 22
	Int4             ID = 23
	Regproc          ID = 24
	Text             ID = 25
	Oid              ID = 26
	Tid              ID = 27
	Xid              ID = 28
	Cid              ID = 29
	OidVector        ID = 30
	Xid8             ID = 5069
	PgLSN            ID = 3220
	PgSnapshot       ID = 5038
	TxidSnapshot     ID = 2970
	JSON             ID = 114
	XML              ID = 142
	PgNodeTree       ID = 194
	PgNDistinct      ID = 3361
	PgDependencies   ID = 3402
	PgMCVList        ID = 5017
	Point            ID = 600
	Lseg             ID = 601
	Path             ID = 602
	Box              ID = 603
	Polygon          ID = 604
	Line             ID = 628
	Cidr             ID = 650
	Float4           ID = 700
	Float8           ID = 701
	Unknown          ID = 705
	Circle           ID = 718
	Money            ID = 790
	Macaddr          ID = 829
	Macaddr8         ID = 774
	Inet             ID = 869
	NameArray        ID = 1003
	ACLItem          ID = 1033
	ACLItemArray     ID = 1034
	BPChar           ID = 1042
	VarChar          ID = 1043
	Date             ID = 1082
	Time             ID = 1083
	Timestamp        ID = 1114
	Timestamptz      ID = 1184
	Interval         ID = 1186
	Timetz           ID = 1266
	Bit              ID = 1560
	VarBit           ID = 1562
	Numeric          ID = 1700
	Refcursor        ID = 1790
	Regprocedure     ID = 2202
	Regoper          ID = 2203
	Regoperator      ID = 2204
	Regclass         ID = 2205
	Regtype          ID = 2206
	Void             ID = 2278
	UUID             ID = 2950
	Regconfig        ID = 3734
	Regdictionary    ID = 3769
	JSONB            ID = 3802
	Regrole          ID = 4096
	Regnamespace     ID = 4089
	Regcollation     ID = 4191
	Int4Range        ID = 3904
	NumRange         ID = 3906
	TimestampRange   ID = 3908
	TimestamptzRange ID = 3910
	DateRange        ID = 3912
	Int8Range        ID = 3926
	TSVector         ID = 3614
	TSQuery          ID = 3615
	JSONPath         ID = 4072
	Int4Multirange   ID = 4451
	NumMultirange    ID = 4532
	Int8Multirange   ID = 4536
)

// Pseudo-types: their OIDs, used where a signature or a catalog row names them.
const (
	Record                   ID = 2249
	CString                  ID = 2275
	Any                      ID = 2276
	AnyArray                 ID = 2277
	AnyElement               ID = 2283
	AnyNonArray              ID = 2776
	AnyEnum                  ID = 3500
	AnyRange                 ID = 3831
	AnyMultirange            ID = 4537
	AnyCompatible            ID = 5077
	AnyCompatibleArray       ID = 5078
	AnyCompatibleNonArray    ID = 5079
	AnyCompatibleRange       ID = 5080
	AnyCompatibleMultirange  ID = 4538
	Internal                 ID = 2281
	Trigger                  ID = 2279
	EventTrigger             ID = 3838
	LanguageHandler          ID = 2280
	FDWHandler               ID = 3115
	IndexAMHandler           ID = 325
	TSMHandler               ID = 3310
	TableAMHandler           ID = 269
	PgDDLCommand             ID = 32
	PgBrinBloomSummary       ID = 4600
	PgBrinMinmaxMultiSummary ID = 4601
)

// Array types: <element>Array is the OID of the array type _<element>.
const (
	XMLArray                     ID = 143
	CharArray                    ID = 1002
	Int2Array                    ID = 1005
	Int2VectorArray              ID = 1006
	Int4Array                    ID = 1007
	TextArray                    ID = 1009
	TidArray                     ID = 1010
	OidVectorArray               ID = 1013
	Float4Array                  ID = 1021
	Float8Array                  ID = 1022
	OidArray                     ID = 1028
	RefcursorArray               ID = 2201
	RegtypeArray                 ID = 2211
	RecordArray                  ID = 2287
	TSVectorArray                ID = 3643
	Int4RangeArray               ID = 3905
	PgStatisticArray             ID = 10028
	PgBackendMemoryContextsArray ID = 12143
)

// Row types of system catalogs and views, and other builtin types.
const (
	PgType                  ID = 71
	PgAttribute             ID = 75
	PgProc                  ID = 81
	PgClass                 ID = 83
	PgStatistic             ID = 10029
	PgBackendMemoryContexts ID = 12144
	GTSVector               ID = 3642
	TimestampMultirange     ID = 4533
	TimestamptzMultirange   ID = 4534
	DateMultirange          ID = 4535
)

// information_schema domains (OIDs assigned by initdb).
const (
	InfoCardinalNumber ID = 13243
	InfoCharacterData  ID = 13246
	InfoSQLIdentifier  ID = 13248
	InfoTimeStamp      ID = 13254
	InfoYesOrNo        ID = 13256
)

type CollationDerivation uint8

const (
	None CollationDerivation = iota
	Default
)

type CollationRef struct {
	ID           uint32
	Derivation   CollationDerivation
	provider     uint32
	registeredID uint32
}

type Usage struct {
	Type      *Descriptor
	Typmod    int32
	Collation CollationRef
}

// codec text output is independent of SQL quoting and driver export.
type codec interface {
	Input(context.Context, string, int32) (Value, error)
	Output(context.Context, Value) (string, error)
	SQLLiteral(context.Context, Value) (string, error)
}

// Descriptor has no mutable or execution-local state. Catalogs own generations.
type Descriptor struct {
	id                              ID
	name, sql, database             string
	base                            Usage
	ownDomainChecks, domainChecks   bool
	ownDomainNotNull, domainNotNull bool
	element                         *Descriptor
	associatedArray                 ID
	delimiter                       byte
	gistKeyLength                   int16
	enum                            *enumDefinition
	installed                       installedKind
	composite                       *compositeDefinition
	rangeSubtype                    *Descriptor
	customRange                     *RangeDefinition
	rangeBoolean                    *Descriptor
	multirangeRange                 *Descriptor
	multirangeCompanion             *Descriptor
	peers                           *builtinPeers
	lookupOnly                      bool
	catalogNullOwner                *Descriptor // Self on authentic restricted catalog result descriptors.
	queryNullOwner                  *Descriptor // Self only on canonical query-only pseudo NULL identities.
	polymorphicOwner                *Descriptor // Self only on canonical polymorphic signature identities.
	statisticsProducerOwner         *Descriptor // Self only on genuine internal MCV/tree producers.
	pgTypeDefaultTree               *NodeTreePayload
	namespace                       string
}

// builtinPeers holds the fixed companion roles of one builtin generation.
// Every builtin descriptor shares its generation's immutable table; custom
// descriptors keep peers nil. Accessors mask roles by descriptor identity.
type builtinPeers struct {
	networkCidr            *Descriptor
	networkMasklen         *Descriptor
	networkBoolean         *Descriptor
	geometryPoint          *Descriptor
	geometryCircleBoolean  *Descriptor
	geometryCircleFloat    *Descriptor
	geometryPointBoolean   *Descriptor
	geometryPointFloat     *Descriptor
	geometryPolygonBoolean *Descriptor
	geometryPolygonPoint   *Descriptor
	geometryPolygonInt     *Descriptor
	geometryPathInt        *Descriptor
	ftsBoolean             *Descriptor
	ftsDistance            *Descriptor
	ftsText                *Descriptor
	ftsChar                *Descriptor
	ftsTextArray           *Descriptor
	ftsCharArray           *Descriptor
	ftsVector              *Descriptor
	ftsQuery               *Descriptor
	ftsReal                *Descriptor
	ftsRealArray           *Descriptor
	ftsConfig              *Descriptor
}

// networkCompanions is the masked network view of a generation's peer table.
type networkCompanions struct {
	cidr    *Descriptor
	masklen *Descriptor
	boolean *Descriptor
}

// geometryCompanions is the masked geometry view of a generation's peer table.
type geometryCompanions struct {
	point          *Descriptor
	circleBoolean  *Descriptor
	circleFloat    *Descriptor
	pointBoolean   *Descriptor
	pointFloat     *Descriptor
	polygonBoolean *Descriptor
	polygonPoint   *Descriptor
	polygonInt     *Descriptor
	pathInt        *Descriptor
}

// ftsCompanions is the masked text search view of a generation's peer table.
type ftsCompanions struct {
	boolean   *Descriptor
	distance  *Descriptor
	text      *Descriptor
	char      *Descriptor
	textArray *Descriptor
	charArray *Descriptor
	vector    *Descriptor
	query     *Descriptor
	real      *Descriptor
	realArray *Descriptor
	config    *Descriptor
}

// networkPeers returns network companions for the builtin types that carry
// them; other and custom descriptors see a zero value.
func (d *Descriptor) networkPeers() networkCompanions {
	if d == nil || d.peers == nil || (d.id != Inet && d.id != Cidr) {
		return networkCompanions{}
	}
	return networkCompanions{cidr: d.peers.networkCidr, masklen: d.peers.networkMasklen, boolean: d.peers.networkBoolean}
}

// geometryPeers returns geometry companions for the builtin types that carry
// them; other and custom descriptors see a zero value.
func (d *Descriptor) geometryPeers() geometryCompanions {
	if d == nil || d.peers == nil {
		return geometryCompanions{}
	}
	peers := d.peers
	var view geometryCompanions
	switch d.id {
	case Box, Lseg, Line, Path:
		view.point = peers.geometryPoint
	}
	if d.id == Path {
		view.pathInt = peers.geometryPathInt
	}
	switch d.id {
	case Circle:
		view.circleBoolean, view.circleFloat = peers.geometryCircleBoolean, peers.geometryCircleFloat
	case Point:
		view.pointBoolean, view.pointFloat = peers.geometryPointBoolean, peers.geometryPointFloat
	case Polygon:
		view.polygonBoolean, view.polygonPoint, view.polygonInt = peers.geometryPolygonBoolean, peers.geometryPolygonPoint, peers.geometryPolygonInt
	}
	return view
}

// ftsPeers returns text search companions for the builtin types that carry
// them; other and custom descriptors see a zero value.
func (d *Descriptor) ftsPeers() ftsCompanions {
	if d == nil || d.peers == nil {
		return ftsCompanions{}
	}
	peers := d.peers
	switch d.id {
	case TSVector:
		return ftsCompanions{
			boolean: peers.ftsBoolean, distance: peers.ftsDistance, text: peers.ftsText,
			char: peers.ftsChar, textArray: peers.ftsTextArray, charArray: peers.ftsCharArray,
			vector: peers.ftsVector, query: peers.ftsQuery, real: peers.ftsReal,
			realArray: peers.ftsRealArray, config: peers.ftsConfig,
		}
	case TSQuery:
		return ftsCompanions{boolean: peers.ftsBoolean, distance: peers.ftsDistance, text: peers.ftsText, vector: peers.ftsVector, query: peers.ftsQuery}
	case TextArray:
		return ftsCompanions{text: peers.ftsText, vector: peers.ftsVector}
	case Float4Array, Regconfig:
		return ftsCompanions{vector: peers.ftsVector}
	case Text:
		return ftsCompanions{boolean: peers.ftsBoolean, text: peers.ftsText, vector: peers.ftsVector, query: peers.ftsQuery}
	}
	return ftsCompanions{}
}

func (d *Descriptor) ID() ID          { return d.id }
func (d *Descriptor) Name() string    { return d.name }
func (d *Descriptor) SQLName() string { return d.sql }

// PostgreSQLTypeLength returns pg_type.typlen, not a declaration or display
// length. Catalog identity alone does not grant codec or storage authority.
func (d *Descriptor) PostgreSQLTypeLength() int16 {
	if d.IsDomain() {
		return d.base.Type.PostgreSQLTypeLength()
	}
	if d.IsEnum() {
		return 4
	}
	if d.IsSeg() {
		return 12
	}
	if d.IsGiSTStorageKey() {
		return d.gistKeyLength
	}
	if d.IsISN() {
		return 8
	}
	if d.IsArray() || d.IsComposite() || d.rangeSubtype != nil || d.multirangeRange != nil {
		return -1
	}
	// Fixed lengths, including lookup-only identities, come from the scalar
	// layout table; unlisted identities default to variable width.
	return scalarLayoutFor(d.id).typlen
}

func (d *Descriptor) DiagnosticName() string {
	if IsPseudo(d.id) {
		if d.id == Any {
			return `"any"`
		}
		return d.name
	}
	if d.IsUserDefined() {
		return d.sql
	}
	if d.IsCatalogVector() {
		return d.name
	}
	if d.IsArray() {
		return d.element.DiagnosticName() + "[]"
	}
	if d.id == Timestamp {
		return "timestamp without time zone"
	}
	if d.id == Time {
		return "time without time zone"
	}
	if d.id == Timestamptz {
		return "timestamp with time zone"
	}
	if d.id == Timetz {
		return "time with time zone"
	}
	if d.id == BPChar {
		return "character"
	}
	if d.id == VarChar {
		return "character varying"
	}
	return strings.ToLower(d.sql)
}
func (d *Descriptor) DatabaseName() string { return d.database }
func (d *Descriptor) Concrete() bool {
	return d != nil && d.id != 0 && d.id != Unknown && !d.lookupOnly
}
func (d *Descriptor) Usage() Usage {
	if d.IsDomain() {
		return Usage{Type: d, Typmod: -1, Collation: d.base.Collation}
	}
	if d.IsArray() {
		u := d.element.Usage()
		u.Type = d
		u.Typmod = -1
		return u
	}
	u := Usage{Type: d, Typmod: -1}
	if IsCharacter(d.id) || d.IsCitext() || d.id == PgNodeTree || IsStatisticsType(d.id) {
		u.Collation = CollationRef{ID: 100, Derivation: Default}
	} else if d.id == Name {
		u.Collation = CollationRef{ID: 950, Derivation: Default}
	}
	return u
}

// Builtins returns a new immutable generation, not a shared mutable registry.
// It copies a template built once (builtin_template.go).
func Builtins() []*Descriptor { return cloneBuiltins() }

// buildBuiltins constructs a builtin generation from the compiled tables.
func buildBuiltins() ([]*Descriptor, *builtinPeers) {
	types := []*Descriptor{
		{id: Bool, name: "bool", sql: "BOOLEAN", database: "BOOL", associatedArray: 1000},
		{id: Bytea, name: "bytea", sql: "BYTEA", database: "BYTEA", associatedArray: 1001},
		{id: Char, name: "char", sql: "\"char\"", database: "CHAR"},
		{id: Name, name: "name", sql: "NAME", database: "NAME", associatedArray: NameArray},
		{id: Int8, name: "int8", sql: "BIGINT", database: "INT8", associatedArray: 1016},
		{id: Int2, name: "int2", sql: "SMALLINT", database: "INT2", associatedArray: 1005},
		{id: Int2Vector, name: "int2vector", sql: "INT2VECTOR", database: "INT2VECTOR", associatedArray: 1006},
		{id: Int4, name: "int4", sql: "INTEGER", database: "INT4", associatedArray: 1007},
		{id: Text, name: "text", sql: "TEXT", database: "TEXT", associatedArray: 1009},
		{id: Refcursor, name: "refcursor", sql: "REFCURSOR", database: "REFCURSOR", associatedArray: 2201},
		{id: Oid, name: "oid", sql: "OID", database: "OID", associatedArray: 1028},
		{id: OidVector, name: "oidvector", sql: "OIDVECTOR", database: "OIDVECTOR", associatedArray: 1013},
		{id: Tid, name: "tid", sql: "TID", database: "TID"},
		{id: Macaddr, name: "macaddr", sql: "MACADDR", database: "MACADDR", associatedArray: 1040},
		{id: Macaddr8, name: "macaddr8", sql: "MACADDR8", database: "MACADDR8", associatedArray: 775},
		{id: Xid, name: "xid", sql: "XID", database: "XID", associatedArray: 1011},
		{id: Cid, name: "cid", sql: "CID", database: "CID"},
		{id: Xid8, name: "xid8", sql: "XID8", database: "XID8"},
		{id: PgLSN, name: "pg_lsn", sql: "PG_LSN", database: "PG_LSN", associatedArray: 3221},
		{id: PgSnapshot, name: "pg_snapshot", sql: "PG_SNAPSHOT", database: "PG_SNAPSHOT"},
		{id: TxidSnapshot, name: "txid_snapshot", sql: "TXID_SNAPSHOT", database: "TXID_SNAPSHOT"},
		{id: JSON, name: "json", sql: "JSON", database: "JSON", associatedArray: 199},
		{id: XML, name: "xml", sql: "XML", database: "XML", associatedArray: 143},
		{id: JSONB, name: "jsonb", sql: "JSONB", database: "JSONB", associatedArray: 3807},
		{id: JSONPath, name: "jsonpath", sql: "JSONPATH", database: "JSONPATH", associatedArray: 4073},
		{id: TSVector, name: "tsvector", sql: "TSVECTOR", database: "TSVECTOR", associatedArray: 3643},
		{id: TSQuery, name: "tsquery", sql: "TSQUERY", database: "TSQUERY", associatedArray: 3645},
		{id: Point, name: "point", sql: "POINT", database: "POINT", associatedArray: 1017},
		{id: Lseg, name: "lseg", sql: "LSEG", database: "LSEG", associatedArray: 1018},
		{id: Path, name: "path", sql: "PATH", database: "PATH", associatedArray: 1019},
		{id: Box, name: "box", sql: "BOX", database: "BOX", associatedArray: 1020, delimiter: ';'},
		{id: Polygon, name: "polygon", sql: "POLYGON", database: "POLYGON", associatedArray: 1027},
		{id: Line, name: "line", sql: "LINE", database: "LINE", associatedArray: 629},
		{id: PgNodeTree, name: "pg_node_tree", sql: "PG_NODE_TREE", database: "PG_NODE_TREE"},
		{id: PgNDistinct, name: "pg_ndistinct", sql: "PG_NDISTINCT", database: "PG_NDISTINCT"},
		{id: PgDependencies, name: "pg_dependencies", sql: "PG_DEPENDENCIES", database: "PG_DEPENDENCIES"},
		{id: PgMCVList, name: "pg_mcv_list", sql: "PG_MCV_LIST", database: "PG_MCV_LIST"},
		{id: BPChar, name: "bpchar", sql: "BPCHAR", database: "BPCHAR", associatedArray: 1014},
		{id: VarChar, name: "varchar", sql: "VARCHAR", database: "VARCHAR", associatedArray: 1015},
		{id: Float4, name: "float4", sql: "REAL", database: "FLOAT4", associatedArray: 1021},
		{id: Float8, name: "float8", sql: "DOUBLE PRECISION", database: "FLOAT8", associatedArray: 1022},
		{id: Circle, name: "circle", sql: "CIRCLE", database: "CIRCLE", associatedArray: 719},
		{id: Money, name: "money", sql: "MONEY", database: "MONEY", associatedArray: 791},
		{id: Cidr, name: "cidr", sql: "CIDR", database: "CIDR", associatedArray: 651},
		{id: Inet, name: "inet", sql: "INET", database: "INET", associatedArray: 1041},
		{id: ACLItem, name: "aclitem", sql: "ACLITEM", database: "ACLITEM", associatedArray: ACLItemArray},
		{id: Date, name: "date", sql: "DATE", database: "DATE", associatedArray: 1182},
		{id: Time, name: "time", sql: "TIME", database: "TIME", associatedArray: 1183},
		{id: Timestamp, name: "timestamp", sql: "TIMESTAMP", database: "TIMESTAMP", associatedArray: 1115},
		{id: Timestamptz, name: "timestamptz", sql: "TIMESTAMP WITH TIME ZONE", database: "TIMESTAMPTZ", associatedArray: 1185},
		{id: Interval, name: "interval", sql: "INTERVAL", database: "INTERVAL", associatedArray: 1187},
		{id: Timetz, name: "timetz", sql: "TIME WITH TIME ZONE", database: "TIMETZ", associatedArray: 1270},
		{id: Bit, name: "bit", sql: "BIT", database: "BIT"},
		{id: VarBit, name: "varbit", sql: "BIT VARYING", database: "VARBIT"},
		{id: Numeric, name: "numeric", sql: "NUMERIC", database: "NUMERIC", associatedArray: 1231},
		{id: UUID, name: "uuid", sql: "UUID", database: "UUID", associatedArray: 2951},
		{id: Regclass, name: "regclass", sql: "REGCLASS", database: "REGCLASS", associatedArray: 2210},
		{id: Regtype, name: "regtype", sql: "REGTYPE", database: "REGTYPE", associatedArray: 2211},
		{id: Regproc, name: "regproc", sql: "REGPROC", database: "REGPROC", associatedArray: 1008},
		{id: Regrole, name: "regrole", sql: "REGROLE", database: "REGROLE", associatedArray: 4097},
		{id: Regoper, name: "regoper", sql: "REGOPER", database: "REGOPER", associatedArray: 2208},
		{id: Regoperator, name: "regoperator", sql: "REGOPERATOR", database: "REGOPERATOR", associatedArray: 2209},
		{id: Regprocedure, name: "regprocedure", sql: "REGPROCEDURE", database: "REGPROCEDURE", associatedArray: 2207},
		{id: Regcollation, name: "regcollation", sql: "REGCOLLATION", database: "REGCOLLATION", associatedArray: 4192},
		{id: Regnamespace, name: "regnamespace", sql: "REGNAMESPACE", database: "REGNAMESPACE", associatedArray: 4090},
		{id: Regconfig, name: "regconfig", sql: "REGCONFIG", database: "REGCONFIG", associatedArray: 3735},
		{id: Regdictionary, name: "regdictionary", sql: "REGDICTIONARY", database: "REGDICTIONARY", associatedArray: 3770},
		{id: Void, name: "void", sql: "VOID", database: "VOID"},
		{id: Unknown, name: "unknown"},
	}
	for _, d := range types {
		if d.id == Int2Vector || d.id == OidVector {
			element := Int2
			if d.id == OidVector {
				element = Oid
			}
			for _, candidate := range types {
				if candidate.id == element {
					d.element = candidate
					break
				}
			}
		}
	}
	for _, family := range []struct {
		rangeID, subtypeID, companionID ID
		name                            string
	}{
		{Int4Range, Int4, Int4Multirange, "int4range"},
		{NumRange, Numeric, NumMultirange, "numrange"},
		{Int8Range, Int8, Int8Multirange, "int8range"},
		{DateRange, Date, 0, "daterange"},
		{TimestampRange, Timestamp, 0, "tsrange"},
		{TimestamptzRange, Timestamptz, 0, "tstzrange"},
	} {
		name := strings.ToUpper(family.name)
		r := &Descriptor{id: family.rangeID, name: family.name, sql: name, database: name}
		for _, subtype := range types {
			if subtype.id == Bool {
				r.rangeBoolean = subtype
			}
			if subtype.id == family.subtypeID {
				r.rangeSubtype = subtype
			}
		}
		types = append(types, r)
		if family.companionID != 0 {
			companion := strings.TrimSuffix(family.name, "range") + "multirange"
			name = strings.ToUpper(companion)
			m := &Descriptor{id: family.companionID, name: companion, sql: name, database: name, multirangeRange: r}
			r.multirangeCompanion = m
			types = append(types, m)
		}
	}
	types = completeBuiltinIdentities(types)
	byID := make(map[ID]*Descriptor, len(types))
	for _, d := range types {
		byID[d.id] = d
	}
	peers := &builtinPeers{
		networkCidr:            byID[Cidr],
		networkMasklen:         byID[Int4],
		networkBoolean:         byID[Bool],
		geometryPoint:          byID[Point],
		geometryCircleBoolean:  byID[Bool],
		geometryCircleFloat:    byID[Float8],
		geometryPointBoolean:   byID[Bool],
		geometryPointFloat:     byID[Float8],
		geometryPolygonBoolean: byID[Bool],
		geometryPolygonPoint:   byID[Point],
		geometryPolygonInt:     byID[Int4],
		geometryPathInt:        byID[Int4],
		ftsBoolean:             byID[Bool],
		ftsDistance:            byID[Int4],
		ftsText:                byID[Text],
		ftsChar:                byID[Char],
		ftsTextArray:           byID[TextArray],
		ftsCharArray:           byID[CharArray],
		ftsVector:              byID[TSVector],
		ftsQuery:               byID[TSQuery],
		ftsReal:                byID[Float4],
		ftsRealArray:           byID[Float4Array],
		ftsConfig:              byID[Regconfig],
	}
	for _, d := range types {
		if d.id == PgMCVList || d.id == PgNodeTree {
			d.statisticsProducerOwner = d
		}
		d.peers = peers
		d.captureTimeStampDefault()
	}
	return types, peers
}

var _ codec = (*Descriptor)(nil)
