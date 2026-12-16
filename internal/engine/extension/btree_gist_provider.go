package extension

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// The stock provider owns catalog declarations and native scalar semantics,
// not the on-disk GiST representation or the C pointer ABI.
type btreeGiSTProvider struct{ identity byte }

func (*btreeGiSTProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if btreeGiSTStorageOrigin(in.v, in.t) {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

func (p *btreeGiSTProvider) usesInstalledTypes(*catalog.Procedure) bool { return p == StockBtreeGiST }

var StockBtreeGiST = &btreeGiSTProvider{}

func (*btreeGiSTProvider) Control() catalog.ExtensionControl {
	return catalog.ExtensionControl{
		Version: "1.8", Trusted: true, Superuser: true, Relocatable: true,
		Comment: new("support for indexing common datatypes in GiST"),
	}
}

func (*btreeGiSTProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.8"}}
}

func (p *btreeGiSTProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}

func (p *btreeGiSTProvider) ValidateProcedure(v catalog.Read, d *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, d, p)
}
func (*btreeGiSTProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockBtreeGiST.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	roles := make([]installedTypeRole, 0, len(btreeGiSTKeys))
	for i, key := range btreeGiSTKeys {
		typ, ok := v.Type(ext.Installation.Members[btreeGiSTKeySlot(i)])
		if ok && catalog.SameInstallation(typ, ext.Installation) {
			roles = append(roles, installedTypeRole{key.name, typ})
		}
	}
	return roles, nil
}
func (*btreeGiSTProvider) OwnsInstalledArrayRole(v catalog.Read, _ *catalog.Extension, t *catalog.Type, role installedTypeRole) (string, bool, error) {
	if t.Address() != (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(role.Type.Array)}) {
		return "", false, nil
	}
	return role.Name + "[]", true, nil
}

func (p *btreeGiSTProvider) validateRecipe(v catalog.Read, e *catalog.Extension) error {
	if p != StockBtreeGiST || !currentManifest(v, e) || !btreeGiSTInstallation(e.Installation) || len(e.Members) != len(e.Installation.Members) {
		return InvalidProviderDescriptor()
	}
	for i, member := range e.Members {
		if e.Installation.Members[i] != member || !btreeGiSTMember(v.Get(member), e.Installation, i) {
			return InvalidProviderDescriptor()
		}
	}
	// The stage is still unpublished. Seal the dependency-owned family rows
	// only after checking each released signature and dependency.
	e.Installation.FamilyMembers = make(map[ids.ObjectAddress]catalog.Descriptor, 168+269)
	for _, slots := range btreeGiSTCatalog.classes {
		class, ok := v.OperatorClass(e.Members[slots.class].ObjectID)
		if !ok {
			return InvalidProviderDescriptor()
		}
		if _, err := btreeGiSTClassBindings(v, class, true); err != nil {
			return err
		}
	}
	return p.ValidateExtension(v, e)
}

const (
	btreeGiSTMethod   = 783
	btreeGiSTAny      = 2276
	btreeGiSTCString  = 2275
	btreeGiSTInternal = 2281
	// Placeholder resolved to an installation's generated storage type OID.
	btreeGiSTKey = ^ids.OID(0)
)

var btreeGiSTKeys = [...]struct {
	name   string
	length int16
}{
	{"gbtreekey2", 2}, {"gbtreekey4", 4}, {"gbtreekey8", 8}, {"gbtreekey16", 16}, {"gbtreekey_var", -1}, {"gbtreekey32", 32},
}

type btreeGiSTClassSpec struct {
	suffix     string
	input      ids.OID
	key        int
	search     [6]ids.OID
	sortFamily ids.OID
	distResult ids.OID
	distFunc   string
}

func (c btreeGiSTClassSpec) distanceResult() ids.OID {
	if c.distResult != 0 {
		return c.distResult
	}
	return c.input
}

func (c btreeGiSTClassSpec) distanceFunc() string {
	if c.distFunc != "" {
		return c.distFunc
	}
	return c.suffix + "_dist"
}

func (c btreeGiSTClassSpec) searchType() ids.OID {
	if c.input == 650 {
		return 869
	}
	return c.input
}

var btreeGiSTClasses = [...]btreeGiSTClassSpec{
	{"int2", 21, 1, [6]ids.OID{95, 522, 94, 524, 520, 519}, 1976, 0, ""},
	{"int4", 23, 2, [6]ids.OID{97, 523, 96, 525, 521, 518}, 1976, 0, ""},
	{"int8", 20, 3, [6]ids.OID{412, 414, 410, 415, 413, 411}, 1976, 0, ""},
	{"float4", 700, 2, [6]ids.OID{622, 624, 620, 625, 623, 621}, 1970, 0, ""},
	{"float8", 701, 3, [6]ids.OID{672, 673, 670, 675, 674, 671}, 1970, 0, ""},
	{"numeric", 1700, 4, [6]ids.OID{1754, 1755, 1752, 1757, 1756, 1753}, 0, 0, ""},
	{"bool", 16, 0, [6]ids.OID{58, 1694, 91, 1695, 59, 85}, 0, 0, ""},
	{"text", 25, 4, [6]ids.OID{664, 665, 98, 667, 666, 531}, 0, 0, ""},
	{"bpchar", 1042, 4, [6]ids.OID{1058, 1059, 1054, 1061, 1060, 1057}, 0, 0, ""},
	{"bytea", 17, 4, [6]ids.OID{1957, 1958, 1955, 1960, 1959, 1956}, 0, 0, ""},
	{"cash", 790, 3, [6]ids.OID{902, 904, 900, 905, 903, 901}, 2099, 0, ""},
	{"bit", 1560, 4, [6]ids.OID{1786, 1788, 1784, 1789, 1787, 1785}, 0, 0, ""},
	{"vbit", 1562, 4, [6]ids.OID{1806, 1808, 1804, 1809, 1807, 1805}, 0, 0, ""},
	{"enum", 3500, 2, [6]ids.OID{3518, 3520, 3516, 3521, 3519, 3517}, 0, 0, ""},
	{"date", 1082, 2, [6]ids.OID{1095, 1096, 1093, 1098, 1097, 1094}, 1976, 23, "date_dist"},
	{"time", 1083, 3, [6]ids.OID{1110, 1111, 1108, 1113, 1112, 1109}, 1982, 1186, "time_dist"},
	{"timetz", 1266, 3, [6]ids.OID{1552, 1553, 1550, 1555, 1554, 1551}, 0, 0, ""},
	{"timestamp", 1114, 3, [6]ids.OID{2062, 2063, 2060, 2065, 2064, 2061}, 1982, 1186, "ts_dist"},
	{"timestamptz", 1184, 3, [6]ids.OID{1322, 1323, 1320, 1325, 1324, 1321}, 1982, 1186, "tstz_dist"},
	{"interval", 1186, 5, [6]ids.OID{1332, 1333, 1330, 1335, 1334, 1331}, 1982, 1186, "interval_dist"},
	{"oid", 26, 2, [6]ids.OID{609, 611, 607, 612, 610, 608}, 1989, 0, ""},
	{"inet", 869, 3, [6]ids.OID{1203, 1204, 1201, 1206, 1205, 1202}, 0, 0, ""},
	{"cidr", 650, 3, [6]ids.OID{1203, 1204, 1201, 1206, 1205, 1202}, 0, 0, ""},
	{"macaddr", 829, 3, [6]ids.OID{1222, 1223, 1220, 1225, 1224, 1221}, 0, 0, ""},
	{"macaddr8", 774, 3, [6]ids.OID{3364, 3365, 3362, 3367, 3366, 3363}, 0, 0, ""},
	{"uuid", 2950, 5, [6]ids.OID{2974, 2976, 2972, 2977, 2975, 2973}, 0, 0, ""},
}

// Three declarations per key: storage type, input and output. The implicit
// arrays are enrolled by ordinary installation-companion membership.
func btreeGiSTKeySlot(key int) int { return key * 3 }

type btreeGiSTDeclaration struct {
	class, result ids.OID
	name, source  string
	args          [5]ids.OID
	key           int
	parallel      byte
	// The public distance functions, unlike the C-only support ABI,
	// can participate in the ordinary mutable SQL routine environment.
	scalarDistance bool
}

func (d btreeGiSTDeclaration) signature(b []byte, members []ids.ObjectAddress) ([]byte, ids.OID) {
	resolve := func(oid ids.OID) ids.OID {
		if oid == btreeGiSTKey {
			return members[btreeGiSTKeySlot(d.key)].ObjectID
		}
		return oid
	}
	for i, arg := range d.args {
		if arg == 0 {
			break
		}
		if i != 0 {
			b = append(b, ',')
		}
		b = strconv.AppendUint(b, uint64(resolve(arg)), 10)
	}
	return b, resolve(d.result)
}

func (d btreeGiSTDeclaration) display() catalog.RoutineDisplay {
	return catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: d.source, Binary: "$libdir/btree_gist", HasBinary: true}
}

type btreeGiSTClassSlots struct {
	class, distance, distanceOperator int
	support                           [13]int // by pg_amproc number; zero means absent
}

type btreeGiSTRecipe struct {
	declarations []btreeGiSTDeclaration
	classes      [len(btreeGiSTClasses)]btreeGiSTClassSlots
}

var btreeGiSTCatalog = makeBtreeGiSTRecipe()

func makeBtreeGiSTRecipe() btreeGiSTRecipe {
	r := btreeGiSTRecipe{declarations: make([]btreeGiSTDeclaration, 0, 3*len(btreeGiSTKeys)+4+11*12+4*8+5*9+8+4+2+9+1)}
	add := func(d btreeGiSTDeclaration) int {
		slot := len(r.declarations)
		r.declarations = append(r.declarations, d)
		return slot
	}
	proc := func(name, source string, key int, parallel byte, result ids.OID, args ...ids.OID) int {
		if source == "" {
			source = name
		}
		d := btreeGiSTDeclaration{class: ids.ProcedureClassID, name: name, source: source, key: key, parallel: parallel, result: result}
		copy(d.args[:], args)
		return add(d)
	}
	for key, d := range btreeGiSTKeys {
		add(btreeGiSTDeclaration{class: ids.TypeClassID, name: d.name, key: key})
		proc(d.name+"_in", "gbtreekey_in", key, 's', btreeGiSTKey, btreeGiSTCString)
		proc(d.name+"_out", "gbtreekey_out", key, 's', btreeGiSTCString, btreeGiSTKey)
	}
	decompress := proc("gbt_decompress", "", 0, 's', btreeGiSTInternal, btreeGiSTInternal)
	varDecompress := proc("gbt_var_decompress", "", 0, 's', btreeGiSTInternal, btreeGiSTInternal)
	varFetch := proc("gbt_var_fetch", "", 0, 's', btreeGiSTInternal, btreeGiSTInternal)
	translate := proc("gist_translate_cmptype_btree", "", 0, 's', 21, 23)
	textClass := -1
	var bitSlots, timeSlots, tsSlots, inetSlots *btreeGiSTClassSlots
	for i, c := range btreeGiSTClasses {
		if c.input == 25 {
			textClass = i
		}
		s := &r.classes[i]
		name := "gist_" + c.suffix + "_ops"
		if c.suffix == "vbit" {
			s.support[1] = bitSlots.support[1]
			s.support[2] = bitSlots.support[2]
			s.support[3] = bitSlots.support[3]
			s.support[4] = varDecompress
			s.support[5] = bitSlots.support[5]
			s.support[6] = bitSlots.support[6]
			s.support[7] = bitSlots.support[7]
			s.support[9] = varFetch
			s.support[11] = proc("gbt_varbit_sortsupport", "", c.key, 's', 2278, btreeGiSTInternal)
			s.support[12] = translate
			s.class = add(btreeGiSTDeclaration{class: ids.OperatorClassCatalogID, name: name})
			continue
		}
		if c.suffix == "cidr" {
			s.support[1] = inetSlots.support[1]
			s.support[2] = inetSlots.support[2]
			s.support[3] = inetSlots.support[3]
			s.support[4] = decompress
			s.support[5] = inetSlots.support[5]
			s.support[6] = inetSlots.support[6]
			s.support[7] = inetSlots.support[7]
			s.support[11] = inetSlots.support[11]
			s.support[12] = translate
			s.class = add(btreeGiSTDeclaration{class: ids.OperatorClassCatalogID, name: name})
			continue
		}
		parallel := byte('s')
		if c.input == 16 {
			parallel = 'u' // bool's 1.7 support declarations predate 1.8 sortsupport
		}
		fnPrefix, sortPrefix := c.suffix, c.suffix
		switch c.suffix {
		case "timestamp":
			fnPrefix, sortPrefix = "ts", "ts"
		case "timestamptz":
			fnPrefix, sortPrefix = "tstz", "tstz"
		case "interval":
			fnPrefix, sortPrefix = "intv", "intv"
		case "macaddr":
			fnPrefix, sortPrefix = "macad", "macaddr"
		case "macaddr8":
			fnPrefix, sortPrefix = "macad8", "macad8"
		}
		support := func(number int, suffix string, result ids.OID, args ...ids.OID) {
			p, stem := parallel, fnPrefix
			if number == 11 {
				p, stem = 's', sortPrefix
			}
			s.support[number] = proc("gbt_"+stem+"_"+suffix, "", c.key, p, result, args...)
		}
		support(1, "consistent", 16, btreeGiSTInternal, c.input, 21, 26, btreeGiSTInternal)
		switch {
		case c.suffix == "timetz":
			// gist_timetz_ops shares gbt_time_{union,penalty,picksplit,same,sortsupport}
			// and omits both distance (8) and fetch (9, lossy compress).
			s.support[2] = timeSlots.support[2]
			support(3, "compress", btreeGiSTInternal, btreeGiSTInternal)
			s.support[4] = decompress
			s.support[5] = timeSlots.support[5]
			s.support[6] = timeSlots.support[6]
			s.support[7] = timeSlots.support[7]
			s.support[11] = timeSlots.support[11]
			s.support[12] = translate
			s.class = add(btreeGiSTDeclaration{class: ids.OperatorClassCatalogID, name: name})
			continue
		case c.suffix == "timestamptz":
			// gist_timestamptz_ops shares gbt_ts_{union,penalty,picksplit,same,fetch,sortsupport}.
			s.support[2] = tsSlots.support[2]
			support(3, "compress", btreeGiSTInternal, btreeGiSTInternal)
			s.support[4] = decompress
			s.support[5] = tsSlots.support[5]
			s.support[6] = tsSlots.support[6]
			s.support[7] = tsSlots.support[7]
			support(8, "distance", 701, btreeGiSTInternal, c.input, 21, 26, btreeGiSTInternal)
			s.distance = proc(c.distanceFunc(), "", c.key, 's', c.distanceResult(), c.input, c.input)
			r.declarations[s.distance].scalarDistance = true
			s.distanceOperator = add(btreeGiSTDeclaration{class: ids.OperatorClassID, name: "<->"})
			s.support[9] = tsSlots.support[9]
			s.support[11] = tsSlots.support[11]
			s.support[12] = translate
			s.class = add(btreeGiSTDeclaration{class: ids.OperatorClassCatalogID, name: name})
			continue
		case c.input == 1042 && textClass >= 0:
			// gist_bpchar_ops shares gbt_text_{union,penalty,picksplit,same}.
			t := &r.classes[textClass]
			s.support[2] = t.support[2]
			support(3, "compress", btreeGiSTInternal, btreeGiSTInternal)
			s.support[4] = decompress
			s.support[5] = t.support[5]
			s.support[6] = t.support[6]
			s.support[7] = t.support[7]
		default:
			support(2, "union", btreeGiSTKey, btreeGiSTInternal, btreeGiSTInternal)
			support(3, "compress", btreeGiSTInternal, btreeGiSTInternal)
			if c.suffix == "interval" {
				support(4, "decompress", btreeGiSTInternal, btreeGiSTInternal)
			} else {
				s.support[4] = decompress
			}
			support(5, "penalty", btreeGiSTInternal, btreeGiSTInternal, btreeGiSTInternal, btreeGiSTInternal)
			support(6, "picksplit", btreeGiSTInternal, btreeGiSTInternal, btreeGiSTInternal)
			support(7, "same", btreeGiSTInternal, btreeGiSTKey, btreeGiSTKey, btreeGiSTInternal)
		}
		if c.sortFamily != 0 {
			support(8, "distance", 701, btreeGiSTInternal, c.input, 21, 26, btreeGiSTInternal)
			s.distance = proc(c.distanceFunc(), "", c.key, 's', c.distanceResult(), c.input, c.input)
			r.declarations[s.distance].scalarDistance = true
			s.distanceOperator = add(btreeGiSTDeclaration{class: ids.OperatorClassID, name: "<->"})
		}
		if c.key == 4 {
			s.support[4], s.support[9] = varDecompress, varFetch
		} else if c.suffix != "inet" {
			support(9, "fetch", btreeGiSTInternal, btreeGiSTInternal)
		}
		support(11, "sortsupport", 2278, btreeGiSTInternal)
		s.support[12] = translate
		s.class = add(btreeGiSTDeclaration{class: ids.OperatorClassCatalogID, name: name})
		switch c.suffix {
		case "bit":
			bitSlots = s
		case "time":
			timeSlots = s
		case "timestamp":
			tsSlots = s
		case "inet":
			inetSlots = s
		}
	}
	return r
}

func btreeGiSTInstallation(i *catalog.Installation) bool {
	count := len(btreeGiSTCatalog.declarations)
	return i.Valid() && i.Implementation == StockBtreeGiST && i.Provider == "btree_gist" &&
		i.Version == "1.8" && len(i.Members) >= count && len(i.Members) <= count+len(btreeGiSTClasses)
}

func btreeGiSTCapturedInstallation(v catalog.Read, i *catalog.Installation) bool {
	if !btreeGiSTInstallation(i) {
		return false
	}
	current, exists := v.Extension(i.Cohort)
	return !exists || current.Installation == i
}

func btreeGiSTMember(d catalog.Descriptor, i *catalog.Installation, slot int) bool {
	o := catalog.DescriptorOrigin(d)
	return o != nil && o.Installation == i && o.Declaration == slot && o.Valid(d.Address())
}

// SupportsDistanceRoutine is a recipe hint for routine ALTER. Execution still
// authenticates the actual declaration and signature through ProcedureSymbol.
func (p *btreeGiSTProvider) SupportsDistanceRoutine(d *catalog.Procedure) bool {
	return p == StockBtreeGiST && d != nil && d.Implementation == p && d.Origin.Valid(d.Address()) &&
		btreeGiSTInstallation(d.Origin.Installation) && d.Origin.Declaration < len(btreeGiSTCatalog.declarations) &&
		btreeGiSTCatalog.declarations[d.Origin.Declaration].scalarDistance
}

func (*btreeGiSTProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	if !btreeGiSTCapturedInstallation(in.v, in.ext) || in.slot >= len(btreeGiSTCatalog.declarations) {
		return procedureIdentity{}, false
	}
	d := btreeGiSTCatalog.declarations[in.slot]
	if d.class != ids.ProcedureClassID || in.p.Display != d.display() ||
		in.p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: d.parallel}) {
		return procedureIdentity{}, false
	}
	var buf [54]byte // five uint32 decimals and four delimiters
	signature, result := d.signature(buf[:0], in.ext.Members)
	if string(signature) != string(in.p.Signature) {
		return procedureIdentity{}, false
	}
	return procedureIdentity{
		count: len(in.ext.Members), name: d.source, sqlName: d.name, signature: in.p.Signature,
		result: result, kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true,
	}, true
}

type BtreeGiSTBindings struct {
	SearchInput ids.OID
	Search      [6]ids.OID
	Distance    ids.OID
}

// BtreeGiSTClassBindings authenticates a current class and its required
// support. Individual search and distance members that are absent or no
// longer match the installed publication are not available to the caller.
func BtreeGiSTClassBindings(v catalog.Read, c *catalog.OperatorClass) (BtreeGiSTBindings, error) {
	return btreeGiSTClassBindings(v, c, false)
}

func btreeGiSTClassBindings(v catalog.Read, c *catalog.OperatorClass, fresh bool) (BtreeGiSTBindings, error) {
	invalid := func() (BtreeGiSTBindings, error) {
		return BtreeGiSTBindings{}, fmt.Errorf("stuntgres: invalid btree_gist class binding")
	}
	if c == nil || !c.Origin.Valid(c.Address()) || !btreeGiSTCapturedInstallation(v, c.Origin.Installation) || catalog.ValidateInstalledClassOrigin(v, c) != nil {
		return invalid()
	}
	i := c.Origin.Installation
	for n, slots := range btreeGiSTCatalog.classes {
		if c.Origin.Declaration != slots.class {
			continue
		}
		spec := btreeGiSTClasses[n]
		method, ok := v.AccessMethod(btreeGiSTMethod)
		if !ok || method.Native != catalog.GistAccessMethod || method.Handler != 332 ||
			c.Method != btreeGiSTMethod || !c.Default || c.InputType != spec.input ||
			c.StorageType != i.Members[btreeGiSTKeySlot(spec.key)].ObjectID {
			return invalid()
		}
		if _, ok := v.IndexClassForMethod(c.Address().ObjectID, method); !ok {
			return invalid()
		}
		familyAddress := ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: c.Family}
		family, ok := v.OperatorFamily(familyAddress)
		if !ok || family.Method != c.Method || (catalog.OperatorFamilyProvider{Class: ids.OperatorFamilyClassID}).Validate(v, family) != nil {
			return invalid()
		}
		key, ok := v.Type(i.Members[btreeGiSTKeySlot(spec.key)])
		if !ok || !btreeGiSTMember(key, i, btreeGiSTKeySlot(spec.key)) || ValidateTypeOrigin(v, key) != nil {
			return invalid()
		}
		available := func(m catalog.Descriptor) bool {
			if fresh {
				i.FamilyMembers[m.Address()] = m
				return true
			}
			return catalog.SameOperatorFamilyMember(m, i.FamilyMembers[m.Address()])
		}
		hasSupport := func(number int16) bool {
			slot := slots.support[number]
			input := c.InputType
			if number == 12 {
				input = btreeGiSTAny
			}
			m, present := v.FamilySupport(c.Family, input, input, number)
			if !present || m.Number != number || m.Revision() == 0 || !m.CatalogVisible || !btreeGiSTSupportMatches(v, c, m, i.Members[slot].ObjectID) {
				return false
			}
			p, ok := v.Procedure(i.Members[slot])
			if !ok || !btreeGiSTMember(p, i, slot) {
				return false
			}
			_, err := ProcedureSymbol(v, p)
			return err == nil && available(m)
		}
		for number, slot := range slots.support {
			if slot == 0 {
				continue
			}
			switch number {
			case 1, 2, 5, 6, 7: // Required by GiST; internally owned by the class.
				if !hasSupport(int16(number)) {
					return invalid()
				}
			default:
				if fresh && !hasSupport(int16(number)) {
					return invalid()
				}
			}
		}
		searchInput := spec.searchType()
		binding := BtreeGiSTBindings{SearchInput: searchInput}
		for strategy, oid := range spec.search {
			number := int16(strategy + 1)
			m, ok := v.FamilyOperator(c.Family, searchInput, searchInput, number, 's')
			op, operatorExists := v.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: oid})
			if ok && m.Number == number && m.Purpose == 's' && btreeGiSTOperatorMatches(c, m, searchInput, oid, 0) &&
				operatorExists && op.Revision() != 0 && op.Namespace().ObjectID == ids.PGCatalogNamespaceOID &&
				op.Left == searchInput && op.Right == searchInput && op.Result == 16 && available(m) {
				binding.Search[strategy] = oid
			} else if fresh {
				return invalid()
			}
		}
		if slots.distanceOperator == 0 {
			return binding, nil
		}
		m, present := v.FamilyOperator(c.Family, c.InputType, c.InputType, 15, 'o')
		op, ok := v.Operator(i.Members[slots.distanceOperator])
		sortFamily, sortExists := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: spec.sortFamily})
		if present && m.Number == 15 && m.Purpose == 'o' && ok && btreeGiSTMember(op, i, slots.distanceOperator) &&
			op.Left == spec.input && op.Right == spec.input && op.Result == spec.distanceResult() && op.Commutator == op.Address().ObjectID &&
			op.Function == i.Members[slots.distance].ObjectID && btreeGiSTOperatorMatches(c, m, c.InputType, op.Address().ObjectID, spec.sortFamily) &&
			sortExists && sortFamily.Method == 403 && catalog.OperatorFamilySeeded(sortFamily) &&
			catalog.ValidateInstalledClassOrigin(v, op) == nil && (fresh || hasSupport(8)) && available(m) {
			binding.Distance = op.Address().ObjectID
		} else if fresh {
			return invalid()
		}
		return binding, nil
	}
	return invalid()
}

func btreeGiSTOperatorMatches(c *catalog.OperatorClass, m *catalog.OperatorFamilyOperator, input, operator, sortFamily ids.OID) bool {
	return m.Family == c.Family && m.Left == input && m.Right == input && m.Method == c.Method &&
		m.Operator == operator && m.SortFamily == sortFamily && m.InternalOwner == (ids.ObjectAddress{}) && m.Revision() != 0
}

func btreeGiSTSupportMatches(v catalog.Read, c *catalog.OperatorClass, m *catalog.OperatorFamilySupport, procedure ids.OID) bool {
	input := c.InputType
	if m.Number == 12 {
		input = btreeGiSTAny
	}
	return m.Family == c.Family && m.Left == input && m.Right == input && m.Function == procedure &&
		m.InternalOwner == catalog.FamilyMemberInternalOwner(v, c.Method, c.Family, input, input, m.Number, true, c)
}

func btreeGiSTStorageOrigin(v catalog.Read, t *catalog.Type) bool {
	i := t.Origin.Installation
	slot := t.Origin.Declaration
	if !btreeGiSTCapturedInstallation(v, i) || slot >= 3*len(btreeGiSTKeys) || slot%3 != 0 || !t.SQLType.IsGiSTStorageKey() {
		return false
	}
	return t.SQLType.PostgreSQLTypeLength() == btreeGiSTKeys[slot/3].length && t.Array != 0 &&
		t.SQLType.ID() == sqltype.ID(t.Address().ObjectID)
}
