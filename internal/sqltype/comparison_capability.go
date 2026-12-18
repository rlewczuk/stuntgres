package sqltype

type comparisonFamily uint8

const (
	comparisonFamilyUnknown comparisonFamily = iota
	comparisonFamilyBool
	comparisonFamilyNumeric
	comparisonFamilyFloat
	comparisonFamilyMoney
	comparisonFamilyCharacter
	comparisonFamilyName
	comparisonFamilyBytea
	comparisonFamilyCharCatalog
	comparisonFamilyBitString
	comparisonFamilyDatetime
	comparisonFamilyTime
	comparisonFamilyTimetz
	comparisonFamilyInterval
	comparisonFamilyNetwork
	comparisonFamilyUUID
	comparisonFamilyOid
	comparisonFamilyReg
	comparisonFamilyJSONB
	comparisonFamilyTid
	comparisonFamilyMac
	comparisonFamilyTransaction
	comparisonFamilyPgLSN
	comparisonFamilyPgNodeTree
	comparisonFamilyACLItem
	comparisonFamilyGeometry
	comparisonFamilyEnum
	comparisonFamilyComposite
	comparisonFamilyCube
	comparisonFamilyHstore
	comparisonFamilyLtree
	comparisonFamilyISN
	comparisonFamilyRange
	comparisonFamilyMultirange
	comparisonFamilyArray
)

type comparisonCapability struct {
	equality, ordering bool
	family             comparisonFamily
}

var builtinComparisonCapabilities = map[ID]comparisonCapability{
	Bool:          {equality: true, ordering: true, family: comparisonFamilyBool},
	Bytea:         {equality: true, ordering: true, family: comparisonFamilyBytea},
	Char:          {equality: true, ordering: true, family: comparisonFamilyCharCatalog},
	Name:          {equality: true, ordering: true, family: comparisonFamilyName},
	Int2:          {equality: true, ordering: true, family: comparisonFamilyNumeric},
	Int4:          {equality: true, ordering: true, family: comparisonFamilyNumeric},
	Int8:          {equality: true, ordering: true, family: comparisonFamilyNumeric},
	Float4:        {equality: true, ordering: true, family: comparisonFamilyFloat},
	Float8:        {equality: true, ordering: true, family: comparisonFamilyFloat},
	Numeric:       {equality: true, ordering: true, family: comparisonFamilyNumeric},
	Money:         {equality: true, ordering: true, family: comparisonFamilyMoney},
	Text:          {equality: true, ordering: true, family: comparisonFamilyCharacter},
	BPChar:        {equality: true, ordering: true, family: comparisonFamilyCharacter},
	VarChar:       {equality: true, ordering: true, family: comparisonFamilyCharacter},
	Bit:           {equality: true, ordering: true, family: comparisonFamilyBitString},
	VarBit:        {equality: true, ordering: true, family: comparisonFamilyBitString},
	Date:          {equality: true, ordering: true, family: comparisonFamilyDatetime},
	Time:          {equality: true, ordering: true, family: comparisonFamilyTime},
	Timetz:        {equality: true, ordering: true, family: comparisonFamilyTimetz},
	Timestamp:     {equality: true, ordering: true, family: comparisonFamilyDatetime},
	Timestamptz:   {equality: true, ordering: true, family: comparisonFamilyDatetime},
	Interval:      {equality: true, ordering: true, family: comparisonFamilyInterval},
	Oid:           {equality: true, ordering: true, family: comparisonFamilyOid},
	Tid:           {equality: true, ordering: true, family: comparisonFamilyTid},
	Macaddr:       {equality: true, ordering: true, family: comparisonFamilyMac},
	Macaddr8:      {equality: true, ordering: true, family: comparisonFamilyMac},
	Xid8:          {equality: true, ordering: true, family: comparisonFamilyTransaction},
	PgLSN:         {equality: true, ordering: true, family: comparisonFamilyPgLSN},
	UUID:          {equality: true, ordering: true, family: comparisonFamilyUUID},
	Inet:          {equality: true, ordering: true, family: comparisonFamilyNetwork},
	Cidr:          {equality: true, ordering: true, family: comparisonFamilyNetwork},
	JSONB:         {equality: true, ordering: true, family: comparisonFamilyJSONB},
	Regclass:      {equality: true, ordering: true, family: comparisonFamilyReg},
	Regtype:       {equality: true, ordering: true, family: comparisonFamilyReg},
	Regrole:       {equality: true, ordering: true, family: comparisonFamilyReg},
	Regproc:       {equality: true, ordering: true, family: comparisonFamilyReg},
	Regprocedure:  {equality: true, ordering: true, family: comparisonFamilyReg},
	Regoper:       {equality: true, ordering: true, family: comparisonFamilyReg},
	Regoperator:   {equality: true, ordering: true, family: comparisonFamilyReg},
	Regcollation:  {equality: true, ordering: true, family: comparisonFamilyReg},
	Regnamespace:  {equality: true, ordering: true, family: comparisonFamilyReg},
	Regconfig:     {equality: true, ordering: true, family: comparisonFamilyReg},
	Regdictionary: {equality: true, ordering: true, family: comparisonFamilyReg},
	PgNodeTree:    {equality: true, ordering: true, family: comparisonFamilyPgNodeTree},
	ACLItem:       {equality: true, family: comparisonFamilyACLItem},
	Cid:           {equality: true, family: comparisonFamilyTransaction},
	Xid:           {equality: true, family: comparisonFamilyTransaction},
	Box:           {family: comparisonFamilyGeometry},
	Lseg:          {family: comparisonFamilyGeometry},
}

func comparisonCapabilityOf(d *Descriptor) comparisonCapability {
	if d == nil || !d.Concrete() {
		return comparisonCapability{}
	}
	d = d.BaseType()
	if d.IsEnum() {
		return comparisonCapability{equality: true, ordering: true, family: comparisonFamilyEnum}
	}
	if d.IsComposite() {
		return comparisonCapability{equality: true, ordering: true, family: comparisonFamilyComposite}
	}
	if d.IsCube() {
		return comparisonCapability{equality: true, ordering: true, family: comparisonFamilyCube}
	}
	if d.IsHstore() {
		return comparisonCapability{equality: true, ordering: true, family: comparisonFamilyHstore}
	}
	if d.IsLtree() {
		return comparisonCapability{equality: true, ordering: true, family: comparisonFamilyLtree}
	}
	if d.IsISN() {
		return comparisonCapability{equality: true, ordering: true, family: comparisonFamilyISN}
	}
	if d.IsArray() {
		capability := comparisonCapabilityOf(d.Element())
		capability.family = comparisonFamilyArray
		return capability
	}
	if d.IsRange() {
		return comparisonCapability{equality: true, ordering: true, family: comparisonFamilyRange}
	}
	if d.IsMultirange() {
		return comparisonCapability{equality: true, ordering: true, family: comparisonFamilyMultirange}
	}
	return builtinComparisonCapabilities[d.ID()]
}

func comparisonFamilyOf(d *Descriptor) comparisonFamily {
	return comparisonCapabilityOf(d).family
}

// ComparisonCapabilities reports exact default datum-provider capabilities, not
// whether an implicit scalar operator can be selected for the source type.
// Structural consumers refine their reached-field demand independently.
func ComparisonCapabilities(d *Descriptor) (equality, ordering bool) {
	if d == nil || !d.Concrete() {
		return false, false
	}
	d = d.BaseType()
	capability := comparisonCapabilityOf(d)
	return capability.equality, capability.ordering
}
