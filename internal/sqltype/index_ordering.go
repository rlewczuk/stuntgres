package sqltype

import (
	"context"
	"fmt"
	"strings"

	"stuntgres/internal/sqlstate"
)

// IndexClass is an immutable released method-specific class identity. Its input
// and family belong here, not to namespace lookup or expression coercion.
type IndexClass struct {
	Name                      string
	Family                    string
	input                     ID
	oid                       uint32
	method, family, storage   uint32
	authority                 *IndexAuthority
	enum                      bool
	hash                      bool
	gist                      bool
	brin                      bool
	spgist                    bool
	bloom                     bool
	gin                       bool
	support                   [6]IndexSupport
	search                    [IndexSearchSlots]IndexSearch
	trigramStorage            *Descriptor
	ginHstore, ginHstoreTexts *Descriptor
	ginIntarrayQuery          *Descriptor
}

// OID is the released identity. Unowned B-tree diagnostic classes do not
// advertise an implemented ordering provider.
func (c IndexClass) OID() uint32 { return c.oid }

func (c IndexClass) MethodOID() uint32  { return c.method }
func (c IndexClass) FamilyOID() uint32  { return c.family }
func (c IndexClass) StorageOID() uint32 { return c.storage }
func (c IndexClass) InputOID() uint32 {
	if c.enum {
		return 3500
	}
	return uint32(c.input)
}

// IndexAuthority is the sealed installation token for a provider-owned class.
func (c IndexClass) IndexAuthority() *IndexAuthority { return c.authority }

// IndexClassDefinition contains catalog-selected identity and provider input.
// Construction never resolves a class name or substitutes a builtin class.
type IndexClassDefinition struct {
	OID, Method, Family, Input, Storage  uint32
	Name, FamilyName                     string
	Hash, GiST, Brin, SPGiST, Bloom, Gin bool
	Authority                            *IndexAuthority
}

func NewIndexClass(d IndexClassDefinition) IndexClass {
	return IndexClass{Name: d.Name, Family: d.FamilyName, oid: d.OID,
		method: d.Method, family: d.Family, storage: d.Storage, authority: d.Authority,
		input: ID(d.Input), enum: d.Input == 3500, hash: d.Hash, gist: d.GiST, brin: d.Brin, spgist: d.SPGiST, bloom: d.Bloom, gin: d.Gin}
}

func (c IndexClass) IsHash() bool   { return c.hash }
func (c IndexClass) IsGiST() bool   { return c.gist }
func (c IndexClass) IsBrin() bool   { return c.brin }
func (c IndexClass) IsSPGiST() bool { return c.spgist }
func (c IndexClass) IsBloom() bool  { return c.bloom }
func (c IndexClass) IsGin() bool    { return c.gin }

// SameIdentity compares the declared class and its installation authority,
// independently of captured execution members and current presentation names.
func (c IndexClass) SameIdentity(other IndexClass) bool {
	c.support, other.support = [6]IndexSupport{}, [6]IndexSupport{}
	c.search, other.search = [IndexSearchSlots]IndexSearch{}, [IndexSearchSlots]IndexSearch{}
	c.trigramStorage, other.trigramStorage = nil, nil
	c.ginHstore, other.ginHstore, c.ginHstoreTexts, other.ginHstoreTexts = nil, nil, nil, nil
	c.ginIntarrayQuery, other.ginIntarrayQuery = nil, nil
	c.Name, other.Name, c.Family, other.Family = "", "", "", ""
	return c == other
}

// OIDKeyValue supplies the physical oid_ops datum for diagnostic output only.
// Like comparison and HASH normalization, it reinterprets binary-compatible
// input bits; it is not a SQL cast and never evaluates domain constraints.
func (c IndexClass) OIDKeyValue(v Value, oid *Descriptor) (Value, error) {
	if c.input != Oid || oid == nil || oid.id != Oid || !c.Accepts(v.typ) {
		return Value{}, fmt.Errorf("invalid OID index output value")
	}
	if !v.null {
		switch v.typ.BaseType().id {
		case Int4:
			v.oid = uint32(v.integer)
		case Regclass:
			if v.integer != 1 {
				return Value{}, fmt.Errorf("invalid canonical regclass index key")
			}
		}
	}
	v.typ = oid
	return v, nil
}

// Inference compares the declared input and family, not class aliases or
// CREATE's broader binary-compatible admission set.
func (c IndexClass) SameInferenceIdentity(other IndexClass) bool {
	return c.family == other.family &&
		c.method == other.method &&
		c.input == other.input &&
		c.enum == other.enum &&
		c.hash == other.hash &&
		c.gist == other.gist &&
		c.brin == other.brin &&
		c.spgist == other.spgist &&
		c.bloom == other.bloom &&
		c.gin == other.gin
}

func LookupIndexClass(name string) (IndexClass, bool) {
	c := IndexClass{Name: name, Family: name}
	switch name {
	case "bool_ops":
		c.input = Bool
		c.oid = 10003
	case "bytea_ops":
		c.input = Bytea
		c.oid = 10006
	case "char_ops":
		c.input = Char
		c.oid = 10007
	case "name_ops":
		c.input = Name
		c.Family = "text_ops"
		c.oid = 10028
	case "int2_ops":
		c.input = Int2
		c.Family = "integer_ops"
		c.oid = 1979
	case "int4_ops":
		c.input = Int4
		c.Family = "integer_ops"
		c.oid = 1978
	case "int8_ops":
		c.input = Int8
		c.Family = "integer_ops"
		c.oid = 3124
	case "text_ops", "varchar_ops":
		c.input = Text
		c.Family = "text_ops"
		c.oid = 3126
		if name == "varchar_ops" {
			c.oid = 10044
		}
	case "bpchar_ops":
		c.input = BPChar
		c.oid = 10004
	case "oid_ops":
		c.input = Oid
		c.oid = 1981
	case "oidvector_ops":
		c.input, c.oid = OidVector, 10032
	case "xid8_ops":
		c.input = Xid8
		c.oid = 10053 // Observed on the pinned PostgreSQL 18.0 oracle.
	case "pg_lsn_ops":
		c.input, c.oid = PgLSN, 10067 // Allocated identity observed on the pinned PostgreSQL 18.6 oracle.
	case "float4_ops":
		c.input = Float4
		c.Family = "float_ops"
		c.oid = 10012
	case "float8_ops":
		c.input = Float8
		c.Family = "float_ops"
		c.oid = 3123
	case "date_ops":
		c.input = Date
		c.Family = "datetime_ops"
		c.oid = 3122
	case "time_ops":
		c.input = Time
		c.oid = 10038
	case "timestamp_ops":
		c.input = Timestamp
		c.Family = "datetime_ops"
		c.oid = 3128
	case "timestamptz_ops":
		c.input = Timestamptz
		c.Family = "datetime_ops"
		c.oid = 3127
	case "timetz_ops":
		c.input = Timetz
		c.oid = 10041
	case "interval_ops":
		c.input = Interval
		c.oid = 10022
	case "numeric_ops":
		c.input = Numeric
		c.oid = 3125
	case "money_ops":
		c.input = Money
		c.oid = 10047
	case "uuid_ops":
		c.input = UUID
		c.oid = 10065
	case "inet_ops":
		c.input = Inet
		c.Family = "network_ops"
		c.oid = 10015
	case "jsonb_ops":
		c.input = JSONB
		c.oid = 10088
	case "text_pattern_ops", "varchar_pattern_ops":
		c.input = Text
		c.Family = "text_pattern_ops"
		c.oid = 4217
		if name == "varchar_pattern_ops" {
			c.oid = 4218
		}
	case "bpchar_pattern_ops":
		c.input = BPChar
		c.oid = 4219
	case "enum_ops":
		c.oid = 10069
		c.enum = true
	case "array_ops":
		// Released btree array_ops takes polymorphic anyarray 2277, not the
		// diagnostic name[] identity; family 397 arrives from the seed table.
		c.input, c.oid = AnyArray, 10000
	case "tid_ops":
		c.input, c.oid = Tid, 10050
	case "macaddr_ops":
		c.input, c.oid = Macaddr, 10024 // Observed on the pinned PostgreSQL 18.6 oracle.
	// Released classes without an owned input/comparator. They cannot authorize
	// an implemented scalar just because their spelling exists in pg_catalog.
	case "record_ops", "record_image_ops", "range_ops", "multirange_ops", "bit_ops", "varbit_ops", "tsquery_ops", "tsvector_ops":
	default:
		return IndexClass{}, false
	}
	return c.withSeedIdentity(403), true
}

// withSeedIdentity stamps bootstrap/test values only. Catalog construction uses
// NewIndexClass and never resolves a released class spelling.
func (c IndexClass) withSeedIdentity(method uint32) IndexClass {
	c.method, c.family, c.storage = method, 0, 0
	for _, fact := range supportedIndexClasses {
		if fact.method == method && fact.name == c.Name {
			c.family, c.storage = fact.family, fact.keyType
			break
		}
	}
	return c
}

func DefaultIndexClass(t *Descriptor) (IndexClass, bool) {
	if !t.Concrete() {
		return IndexClass{}, false
	}
	if t.BaseType().id == OidVector {
		return defaultIndexClassID(OidVector)
	}
	// Every true array type is binary-coercible to anyarray, so the released
	// default is the polymorphic array_ops class rather than a concrete name[].
	if t.BaseType().IsArray() {
		return LookupIndexClass("array_ops")
	}
	if t.BaseType().IsEnum() {
		return LookupIndexClass("enum_ops")
	}
	return defaultIndexClassID(t.BaseType().id)
}

// defaultIndexClassID supports released system-attribute diagnostic identities
// without constructing/admitting a new storage type or comparison provider.
func defaultIndexClassID(id ID) (IndexClass, bool) {
	var name string
	switch id {
	case Bool:
		name = "bool_ops"
	case Bytea:
		name = "bytea_ops"
	case Char:
		name = "char_ops"
	case Name:
		name = "name_ops"
	case Int2:
		name = "int2_ops"
	case Int4:
		name = "int4_ops"
	case Int8:
		name = "int8_ops"
	case Text, VarChar, PgNodeTree:
		name = "text_ops"
	case BPChar:
		name = "bpchar_ops"
	case Oid, Regclass, Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		name = "oid_ops"
	case OidVector:
		name = "oidvector_ops"
	case Float4:
		name = "float4_ops"
	case Float8:
		name = "float8_ops"
	case Date:
		name = "date_ops"
	case Time:
		name = "time_ops"
	case Timestamp:
		name = "timestamp_ops"
	case Timestamptz:
		name = "timestamptz_ops"
	case Timetz:
		name = "timetz_ops"
	case Interval:
		name = "interval_ops"
	case Numeric:
		name = "numeric_ops"
	case Money:
		name = "money_ops"
	case UUID:
		name = "uuid_ops"
	case Inet, Cidr:
		name = "inet_ops"
	case JSONB:
		name = "jsonb_ops"
	case Xid8:
		name = "xid8_ops"
	case PgLSN:
		name = "pg_lsn_ops"
	case NameArray:
		name = "array_ops"
	case Tid:
		name = "tid_ops"
	case Macaddr:
		name = "macaddr_ops"
	default:
		return IndexClass{}, false
	}
	return LookupIndexClass(name)
}

// Accepts models executable keys with released directional binary compatibility,
// never catalog identity alone or general implicit/assignment casts. Diagnostic
// system identities use AcceptsID instead. Domains flatten; values stay typed.
func (c IndexClass) Accepts(t *Descriptor) bool {
	if !t.Concrete() {
		return false
	}
	// anyarray is the released input of btree, hash and GIN array_ops alike.
	// Domains flatten; execution authority still comes from the method's own
	// provider, so a catalog-only identity never implies a native hash.
	if c.input == AnyArray {
		return t.BaseType().IsArray()
	}
	if c.enum {
		return t.BaseType().IsEnum()
	}
	if (c.gist || c.spgist) && c.input == AnyRange {
		return t.BaseType().IsRange()
	}
	if c.gist && c.input == AnyMultirange {
		return t.BaseType().IsMultirange()
	}
	return c.AcceptsID(t.BaseType().id)
}

// AcceptsID checks released input identity only; it grants no runtime provider.
func (c IndexClass) AcceptsID(id ID) bool {
	if (c.gist || c.spgist) && c.input == AnyRange {
		return isRange(id)
	}
	if c.gist && c.input == AnyMultirange {
		return isMultirange(id)
	}
	if c.input == 0 {
		return false
	}
	if id == c.input {
		return true
	}
	if (c.gin || c.gist) && (c.input == Bit || c.input == VarBit) {
		return id == Bit || id == VarBit
	}
	switch c.input {
	case Inet:
		return id == Cidr
	case Text:
		return id == VarChar
	case VarChar:
		return id == Text
	case BPChar:
		return id == Text || id == VarChar
	case Oid:
		return id == Int4 || id == Regclass || id == Regtype || id == Regrole || IsOperatorAlias(id) || IsRoutineAlias(id) || IsRegObjectAlias(id) || IsRegTS(id)
	}
	return false
}

// SystemAttributeType supplies only released diagnostic identity. These are
// not concrete descriptors, codecs, comparisons or new SQL type admission.
func SystemAttributeType(name string) (ID, string) {
	switch name {
	case "ctid":
		return 27, "tid"
	case "xmin", "xmax":
		return 28, "xid"
	case "cmin", "cmax":
		return 29, "cid"
	case "tableoid":
		return Oid, "oid"
	}
	return 0, ""
}

// IndexSupport is an immutable catalog-selected member, never a type resolver.
// Routine is checked against the native provider's released formal signature.
type IndexSupportProvider uint8

const (
	BuiltinIndexSupport IndexSupportProvider = iota
	CubeIndexSupport
	HstoreIndexSupport
	LtreeIndexSupport
	IsnIndexSupport
	TrigramIndexSupport
	HstoreGinSupport
	IntarrayGINIndexSupport
)

// IndexAuthority is an opaque process-local installed-provider token. Owners
// embed it in a sealed immutable recipe; equal numeric catalog IDs are not
// sufficient to transfer executable index authority between installations.
type IndexAuthority struct{ identity byte }

type IndexSupport struct {
	Provider                                       IndexSupportProvider
	Authority                                      *IndexAuthority
	Class, Family, Member, Routine, Left, Right    uint32
	Revision                                       uint64
	ClassRevision, FamilyRevision, RoutineRevision uint64
}

// IndexSearchSlots bounds the declared search ordinals captured by IndexClass.
const IndexSearchSlots = 8

// IndexSearch captures a selected GIN member and its executable generations.
// Its ordinal is the declared strategy-list position, not the strategy number.
// Declared class identity excludes these stamps; a bound class never does.
type IndexSearch struct {
	Member, Operator, Routine                         uint32
	MemberRevision, OperatorRevision, RoutineRevision uint64
}

func (c IndexClass) WithSearch(strategy int, search IndexSearch) IndexClass {
	if strategy >= 1 && strategy <= len(c.search) {
		c.search[strategy-1] = search
	}
	return c
}

func (c IndexClass) Search(strategy int) IndexSearch {
	if strategy < 1 || strategy > len(c.search) {
		return IndexSearch{}
	}
	return c.search[strategy-1]
}

func (c IndexClass) WithSupport(slot int, support IndexSupport) IndexClass {
	if slot >= 1 && slot <= len(c.support) {
		c.support[slot-1] = support
	}
	return c
}

func (c IndexClass) Support(slot int) IndexSupport {
	if slot < 1 || slot > len(c.support) {
		return IndexSupport{}
	}
	return c.support[slot-1]
}

type IndexComparison struct {
	comparison Comparison
	input      ID
	routine    uint32
	support    IndexSupport
}

func BindIndexOrdering(u Usage, c IndexClass) (IndexComparison, error) {
	if c.hash || c.gist || c.brin || c.spgist || c.gin {
		return IndexComparison{}, fmt.Errorf("non-btree class has no ordering provider")
	}
	if !c.Accepts(u.Type) {
		return IndexComparison{}, sqlstate.New("42804", fmt.Sprintf("operator class %q does not accept data type %s", c.Name, u.Type.DiagnosticName()))
	}
	if isBitString(u.Type.BaseType().ID()) {
		return IndexComparison{}, sqlstate.New("0A000", "index operator class is unsupported")
	}
	s := c.Support(1)
	if u.Type.BaseType().IsISN() {
		if s.Provider != IsnIndexSupport ||
			c.input != u.Type.BaseType().ID() ||
			c.method != 403 ||
			s.Family != c.family ||
			s.Left != uint32(c.input) ||
			s.Right != s.Left ||
			s.Member == 0 ||
			s.Routine == 0 ||
			s.Revision == 0 ||
			s.ClassRevision == 0 ||
			s.FamilyRevision == 0 ||
			s.RoutineRevision == 0 ||
			!u.validCollation() {
			return IndexComparison{}, fmt.Errorf("invalid installed ISN index support")
		}
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return IndexComparison{}, err
		}
		p.orderingBound, p.defaultBtreeOpclass = true, c.OID()
		return IndexComparison{comparison: p, input: c.input, routine: s.Routine, support: s}, nil
	}
	if u.Type.BaseType().IsLtree() {
		if !validLtreeIndexSupport(u, c, s, 403) {
			return IndexComparison{}, fmt.Errorf("invalid installed ltree index support")
		}
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return IndexComparison{}, err
		}
		p.orderingBound, p.defaultBtreeOpclass = true, c.OID()
		return IndexComparison{comparison: p, input: c.input, routine: s.Routine, support: s}, nil
	}
	if u.Type.BaseType().IsHstore() && s.Provider != HstoreIndexSupport {
		return IndexComparison{}, fmt.Errorf("missing installed hstore index support")
	}
	if s.Provider == HstoreIndexSupport {
		if !validHstoreIndexSupport(u, c, s, 403) {
			return IndexComparison{}, fmt.Errorf("invalid installed hstore index support")
		}
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return IndexComparison{}, err
		}
		p.orderingBound, p.defaultBtreeOpclass = true, c.OID()
		return IndexComparison{comparison: p, input: c.input, routine: s.Routine, support: s}, nil
	}
	if s.Provider == CubeIndexSupport {
		if !u.Type.BaseType().IsCube() ||
			c.input != u.Type.BaseType().ID() ||
			c.method != 403 ||
			s.Family != c.family ||
			s.Left != uint32(c.input) ||
			s.Right != s.Left ||
			s.Member == 0 ||
			s.Routine == 0 ||
			s.Revision == 0 ||
			s.FamilyRevision == 0 ||
			s.RoutineRevision == 0 ||
			!u.validCollation() {
			return IndexComparison{}, fmt.Errorf("invalid installed cube index support")
		}
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return IndexComparison{}, err
		}
		p.orderingBound, p.defaultBtreeOpclass = true, c.OID()
		return IndexComparison{comparison: p, input: c.input, routine: s.Routine, support: s}, nil
	}
	if s.Provider != BuiltinIndexSupport {
		return IndexComparison{}, fmt.Errorf("unknown index support provider")
	}
	n, ok := NativeIndexRoutineByOID(s.Routine)
	if !ok || n.Kind != IndexCompareRoutine || n.Left != s.Left || n.Right != s.Right || s.Member == 0 {
		return IndexComparison{}, fmt.Errorf("index comparison has no registered native support")
	}
	if !u.validCollation() {
		return IndexComparison{}, fmt.Errorf("invalid ordering collation")
	}
	if c.input == AnyArray || c.input == OidVector {
		// The array kernel is the element type's default btree comparison
		// (btarraycmp 382), with NULL elements, length, rank, dimensions and
		// lower bounds handled by compareArrays. A missing element comparator
		// stays a demand-time 42883, never a CREATE INDEX rejection.
		// btoidvectorcmp (404) orders the length before the unsigned elements.
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return IndexComparison{}, err
		}
		p.orderingBound, p.defaultBtreeOpclass = true, c.OID()
		return IndexComparison{comparison: p, input: c.input, routine: n.OID, support: s}, nil
	}
	// The selected operation owns admission. Comparison supplies only typed
	// datum primitives and retained collation, not another class lookup.
	p := Comparison{left: u.Type, right: u.Type, inputCollation: u.Collation, orderingBound: true, defaultBtreeOpclass: c.OID()}
	if n.Pattern {
		p.inputCollation = CollationRef{ID: 950, Derivation: Default}
	}
	return IndexComparison{comparison: p, input: ID(n.Left), routine: n.OID, support: s}, nil
}

func (p IndexComparison) Support() IndexSupport { return p.support }

func (p IndexComparison) DatumComparison() Comparison {
	comparison := p.comparison
	if p.support.Provider != BuiltinIndexSupport {
		comparison.orderingSupport = p.support
	}
	return comparison
}

// SameOperation ignores ACL/name-only descriptor revisions. Captures still
// retain those revisions, but metadata publication is not an ordering change.
func (p IndexComparison) SameOperation(other IndexComparison) bool {
	p.support.Revision, p.support.FamilyRevision, p.support.RoutineRevision = 0, 0, 0
	other.support.Revision, other.support.FamilyRevision, other.support.RoutineRevision = 0, 0, 0
	p.support.ClassRevision, other.support.ClassRevision = 0, 0
	p.comparison.defaultBtreeOpclass, other.comparison.defaultBtreeOpclass = 0, 0
	// A rebound array kernel owns a fresh element comparison pointer, so the
	// operation identity must compare that child structurally rather than by
	// pointer like the flat scalar struct does. Collation is part of the
	// comparison authority and still distinguishes text[] orderings.
	return p.input == other.input && p.routine == other.routine && p.support == other.support && p.comparison.Equal(other.comparison)
}

func bindIndexPair(left, right Usage, support IndexSupport) (IndexComparison, error) {
	n, ok := NativeIndexRoutineByOID(support.Routine)
	if !ok || n.Kind != IndexCompareRoutine || n.Left != support.Left || n.Right != support.Right || support.Member == 0 {
		return IndexComparison{}, fmt.Errorf("foreign-key pair has no registered native comparison")
	}
	p := Comparison{left: left.Type, right: right.Type, inputCollation: left.Collation, orderingBound: true}
	if n.OID == 404 {
		var err error
		if p, err = BindComparison(left.Type, right.Type, left.Collation, false); err != nil {
			return IndexComparison{}, err
		}
		p.orderingBound = true
	}
	return IndexComparison{comparison: p, input: ID(n.Left), routine: n.OID, support: support}, nil
}

func (p *IndexComparison) Compare(ctx context.Context, a, b Value, input InputEnvironment) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.typ != p.comparison.left || b.typ != p.comparison.right || a.null || b.null || !a.typ.Concrete() {
		return 0, fmt.Errorf("invalid index comparison values")
	}
	body, err := enterIndexSupport(input, p.support, 1)
	if err != nil {
		return 0, err
	}
	defer body.Leave()
	if p.support.Provider == CubeIndexSupport ||
		p.support.Provider == HstoreIndexSupport ||
		p.support.Provider == LtreeIndexSupport ||
		p.support.Provider == IsnIndexSupport {
		return p.comparison.Compare(ctx, a, b, input)
	}
	if p.routine == 351 {
		return nativeInt4Compare(a.integer, b.integer), nil
	}
	if p.routine == 836 {
		// MACADDR stores the unsigned six octets in network order, in 48 bits.
		av, bv := uint64(a.integer), uint64(b.integer)
		if av < bv {
			return -1, nil
		}
		if av > bv {
			return 1, nil
		}
		return 0, nil
	}
	if p.routine == 181 {
		n := a.integer - b.integer
		if n < -2147483648 || n > 2147483647 {
			return 0, sqlstate.New("22003", "integer out of range")
		}
		return int(n), nil
	}
	if p.input == Oid && a.typ.BaseType().id == Int4 {
		return compareIndexOIDInt4(a, b), nil
	}
	if p.input == BPChar {
		return compareIndexBPChar(ctx, p.comparison.inputCollation, a, b)
	}
	return p.comparison.Compare(ctx, a, b, input)
}

// compareIndexBPChar applies the selected class's space-insensitive semantics
// to lawful source datums without changing their generations or stored bytes.
func compareIndexBPChar(ctx context.Context, collation CollationRef, a, b Value) (int, error) {
	return collation.CompareText(ctx, strings.TrimRight(a.text, " "), strings.TrimRight(b.text, " "))
}

// compareIndexOIDInt4 applies OID's unsigned interpretation to lawful INT4
// inputs. Callers validate concrete source generations and non-NULL datums.
func compareIndexOIDInt4(a, b Value) int {
	av, bv := uint32(a.integer), uint32(b.integer)
	if av < bv {
		return -1
	}
	if av > bv {
		return 1
	}
	return 0
}
