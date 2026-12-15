package sqltype

// PGTypeMetadata is immutable family-owned catalog evidence, never input,
// storage, cast or function-call authority. Identity/ownership stay in catalogs.
type PGTypeMetadata struct {
	PostgreSQLAttributeFacts
	Kind, Category                                                  string
	Preferred                                                       bool
	Element, Base                                                   ID
	Subscript, Input, Output, Receive, Send, ModIn, ModOut, Analyze uint32
	Modifier                                                        int32
	Collation                                                       uint32
	Relation                                                        uint32 // Fixed descriptive catalog identity; grants no reader.
	DefaultTree, Default                                            string
	DefaultTreePayload                                              *NodeTreePayload
	HasDefaultTree, HasDefault                                      bool
}

// CompositePGTypeMetadata also describes real registered relation identities
// whose lookup-only sqltype descriptor intentionally has no composite codec.
func CompositePGTypeMetadata() PGTypeMetadata {
	return PGTypeMetadata{
		PostgreSQLAttributeFacts: PostgreSQLAttributeFacts{Length: -1, Alignment: "d", Storage: "x"},
		Kind:                     "c",
		Category:                 "C",
		Input:                    2290,
		Output:                   2291,
		Receive:                  2402,
		Send:                     2403,
		Modifier:                 -1,
	}
}

// PGTypeArrayMetadata requires independently admitted canonical element facts.
// It does not grant codecs or decide which element identities a catalog owns.
func (d *Descriptor) PGTypeArrayMetadata(element PGTypeMetadata) PGTypeMetadata {
	f := PGTypeMetadata{
		PostgreSQLAttributeFacts: d.AttributeFacts(),
		Kind:                     "b",
		Category:                 "A",
		Element:                  d.element.ID(),
		Subscript:                6179,
		Input:                    750,
		Output:                   751,
		Receive:                  2400,
		Send:                     2401,
		Analyze:                  3816,
		Modifier:                 -1,
		Collation:                element.Collation,
	}
	f.Alignment = "i"
	if element.Alignment == "d" {
		f.Alignment = "d"
	}
	if d.IsBuiltin() {
		f.ModIn, f.ModOut = element.ModIn, element.ModOut
	}
	if d.id == RecordArray {
		f.Kind, f.Category = "p", "P"
	}
	return f
}

// PGTypeDomainMetadata requires complete, independently admitted immediate-base
// facts. Catalog-owned routines must be resolved before applying inheritance.
func (d *Descriptor) PGTypeDomainMetadata(base PGTypeMetadata) PGTypeMetadata {
	base.Kind, base.Preferred, base.Element, base.Base = "d", false, 0, d.base.Type.ID()
	base.Subscript, base.Input, base.Receive, base.ModIn, base.ModOut = 0, 2597, 2598, 0, 0
	base.Modifier, base.Collation = d.base.Typmod, d.base.Collation.ID
	if d.IsBuiltin() && d.id == InfoTimeStamp {
		// Preserve the pinned18.6 builtin inventory tree alongside its cooked recipe.
		base.DefaultTree = "{SQLVALUEFUNCTION :op 4 :type 1184 :typmod 2 :location -1}"
		base.DefaultTreePayload = d.pgTypeDefaultTree
		base.Default = "CURRENT_TIMESTAMP(2)"
		base.HasDefaultTree, base.HasDefault = true, true
	}
	return base
}

// PGTypeMetadata supplies family facts without catalog-owned routine addresses.
// Catalog projections compose domains through PGTypeDomainMetadata only after
// resolving complete immediate-base facts in their captured catalog.
func (d *Descriptor) PGTypeMetadata() (PGTypeMetadata, bool) {
	if d == nil {
		return PGTypeMetadata{}, false
	}
	if f, ok := pseudoPGTypeMetadata(d); ok {
		return f, true
	}
	if d.IsCatalogVector() && d.IsBuiltin() {
		f := PGTypeMetadata{PostgreSQLAttributeFacts: d.AttributeFacts(), Kind: "b", Category: "A", Element: d.element.id, Subscript: 6179, Modifier: -1}
		if d.id == Int2Vector {
			f.Input, f.Output, f.Receive, f.Send = 40, 41, 2410, 2411
		} else {
			f.Input, f.Output, f.Receive, f.Send = 54, 55, 2420, 2421
		}
		return f, true
	}
	if d.IsArray() {
		if d.element.ID() == Refcursor && !d.IsBuiltinRefcursorCompanion() {
			return PGTypeMetadata{}, false
		}
		element, ok := d.element.PGTypeMetadata()
		if !ok {
			return PGTypeMetadata{}, false
		}
		return d.PGTypeArrayMetadata(element), true
	}
	if d.IsDomain() {
		if !d.Concrete() {
			return PGTypeMetadata{}, false
		}
		f, ok := d.base.Type.PGTypeMetadata()
		if !ok {
			return PGTypeMetadata{}, false
		}
		return d.PGTypeDomainMetadata(f), true
	}
	if d.IsEnum() {
		return PGTypeMetadata{
			PostgreSQLAttributeFacts: d.AttributeFacts(),
			Kind:                     "e",
			Category:                 "E",
			Input:                    3506,
			Output:                   3507,
			Receive:                  3532,
			Send:                     3533,
			Modifier:                 -1,
		}, true
	}
	if d.IsComposite() {
		f := CompositePGTypeMetadata()
		if d.id == PgStatistic && d.Usage().CatalogNullUsage() {
			f.Relation = 2619
		}
		return f, true
	}
	if d.IsCitext() {
		return PGTypeMetadata{PostgreSQLAttributeFacts: d.AttributeFacts(), Kind: "b", Category: "S", Collation: 100, Modifier: -1}, true
	}
	if d.IsHstore() ||
		d.IsSeg() ||
		d.IsQueryInt() ||
		d.IsIntbigGkey() ||
		d.IsGtrgm() ||
		d.IsGiSTStorageKey() ||
		d.IsGhstore() ||
		d.IsLtreeGiST() ||
		d.IsLquery() ||
		d.IsLtree() ||
		d.IsLtxtquery() ||
		d.IsCube() ||
		d.IsVector() ||
		d.IsHalfvec() ||
		d.IsSparsevec() ||
		d.IsISN() {
		return PGTypeMetadata{PostgreSQLAttributeFacts: d.AttributeFacts(), Kind: "b", Category: "U", Modifier: -1}, true
	}
	if d.IsRange() {
		return PGTypeMetadata{
			PostgreSQLAttributeFacts: d.AttributeFacts(),
			Kind:                     "r",
			Category:                 "R",
			Input:                    3834,
			Output:                   3835,
			Receive:                  3836,
			Send:                     3837,
			Analyze:                  3916,
			Modifier:                 -1,
		}, true
	}
	if d.IsMultirange() {
		return PGTypeMetadata{
			PostgreSQLAttributeFacts: d.AttributeFacts(),
			Kind:                     "m",
			Category:                 "R",
			Input:                    4231,
			Output:                   4232,
			Receive:                  4233,
			Send:                     4234,
			Analyze:                  4242,
			Modifier:                 -1,
		}, true
	}
	if !d.IsBuiltin() {
		return PGTypeMetadata{}, false
	}
	var f PGTypeMetadata
	// REL_18_6 pg_type.dat and pg_proc.dat. No lookup-identity fallback.
	switch d.id {
	case Refcursor:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 46, Output: 47, Receive: 2414, Send: 2415}
	case Point:
		f = PGTypeMetadata{Kind: "b", Category: "G", Element: Float8, Subscript: 6180, Input: 117, Output: 118, Receive: 2428, Send: 2429}
	case Box:
		f = PGTypeMetadata{Kind: "b", Category: "G", Element: Point, Subscript: 6180, Input: 123, Output: 124, Receive: 2484, Send: 2485}
	case Lseg:
		f = PGTypeMetadata{Kind: "b", Category: "G", Element: Point, Subscript: 6180, Input: 119, Output: 120, Receive: 2480, Send: 2481}
	case Circle:
		f = PGTypeMetadata{Kind: "b", Category: "G", Input: 1450, Output: 1451, Receive: 2490, Send: 2491}
	case Polygon:
		f = PGTypeMetadata{Kind: "b", Category: "G", Input: 347, Output: 348, Receive: 2486, Send: 2487}
	case Line:
		f = PGTypeMetadata{Kind: "b", Category: "G", Element: Float8, Subscript: 6180, Input: 1490, Output: 1491, Receive: 2488, Send: 2489}
	case Path:
		f = PGTypeMetadata{Kind: "b", Category: "G", Input: 121, Output: 122, Receive: 2482, Send: 2483}
	case TSVector:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 3610, Output: 3611, Receive: 3639, Send: 3638, Analyze: 3688}
	case TSQuery:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 3612, Output: 3613, Receive: 3641, Send: 3640}
	case Bool:
		f = PGTypeMetadata{Kind: "b", Category: "B", Preferred: true, Input: 1242, Output: 1243, Receive: 2436, Send: 2437}
	case Bytea:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 1244, Output: 31, Receive: 2412, Send: 2413}
	case Char:
		f = PGTypeMetadata{Kind: "b", Category: "Z", Input: 1245, Output: 33, Receive: 2434, Send: 2435}
	case Name:
		f = PGTypeMetadata{Kind: "b", Category: "S", Element: 18, Subscript: 6180, Input: 34, Output: 35, Receive: 2422, Send: 2423}
	case Int8:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 460, Output: 461, Receive: 2408, Send: 2409}
	case Int2:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 38, Output: 39, Receive: 2404, Send: 2405}
	case Int4:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 42, Output: 43, Receive: 2406, Send: 2407}
	case Text:
		f = PGTypeMetadata{Kind: "b", Category: "S", Preferred: true, Input: 46, Output: 47, Receive: 2414, Send: 2415}
	case Oid:
		f = PGTypeMetadata{Kind: "b", Category: "N", Preferred: true, Input: 1798, Output: 1799, Receive: 2418, Send: 2419}
	case Tid:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 48, Output: 49, Receive: 2438, Send: 2439}
	case Macaddr:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 436, Output: 437, Receive: 2494, Send: 2495}
	case Macaddr8:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 4110, Output: 4111, Receive: 3446, Send: 3447}
	case Xid:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 50, Output: 51, Receive: 2440, Send: 2441}
	case Cid:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 52, Output: 53, Receive: 2442, Send: 2443}
	case Xid8:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 5070, Output: 5081, Receive: 5082, Send: 5083}
	case PgLSN:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 3229, Output: 3230, Receive: 3238, Send: 3239}
	case TxidSnapshot:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 2939, Output: 2940, Receive: 2941, Send: 2942}
	case PgSnapshot:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 5055, Output: 5056, Receive: 5057, Send: 5058}
	case JSON:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 321, Output: 322, Receive: 323, Send: 324}
	case XML:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 2893, Output: 2894, Receive: 2898, Send: 2899}
	case PgNodeTree:
		f = PGTypeMetadata{Kind: "b", Category: "Z", Input: 195, Output: 196, Receive: 197, Send: 198}
	case PgNDistinct:
		f = PGTypeMetadata{Kind: "b", Category: "Z", Input: 3355, Output: 3356, Receive: 3357, Send: 3358}
	case PgDependencies:
		f = PGTypeMetadata{Kind: "b", Category: "Z", Input: 3404, Output: 3405, Receive: 3406, Send: 3407}
	case PgMCVList:
		f = PGTypeMetadata{Kind: "b", Category: "Z", Input: 5018, Output: 5019, Receive: 5020, Send: 5021}
	case JSONB:
		f = PGTypeMetadata{Kind: "b", Category: "U", Subscript: 6098, Input: 3806, Output: 3804, Receive: 3805, Send: 3803}
	case JSONPath:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 4001, Output: 4003, Receive: 4002, Send: 4004}
	case BPChar:
		f = PGTypeMetadata{Kind: "b", Category: "S", Input: 1044, Output: 1045, Receive: 2430, Send: 2431, ModIn: 2913, ModOut: 2914}
	case VarChar:
		f = PGTypeMetadata{Kind: "b", Category: "S", Input: 1046, Output: 1047, Receive: 2432, Send: 2433, ModIn: 2915, ModOut: 2916}
	case Float4:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 200, Output: 201, Receive: 2424, Send: 2425}
	case Float8:
		f = PGTypeMetadata{Kind: "b", Category: "N", Preferred: true, Input: 214, Output: 215, Receive: 2426, Send: 2427}
	case Numeric:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 1701, Output: 1702, Receive: 2460, Send: 2461, ModIn: 2917, ModOut: 2918}
	case Money:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 886, Output: 887, Receive: 2492, Send: 2493}
	case Cidr:
		f = PGTypeMetadata{Kind: "b", Category: "I", Input: 1267, Output: 1427, Receive: 2498, Send: 2499}
	case Inet:
		f = PGTypeMetadata{Kind: "b", Category: "I", Preferred: true, Input: 910, Output: 911, Receive: 2496, Send: 2497}
	case ACLItem:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 1031, Output: 1032}
	case UUID:
		f = PGTypeMetadata{Kind: "b", Category: "U", Input: 2952, Output: 2953, Receive: 2961, Send: 2962}
	case Bit:
		f = PGTypeMetadata{Kind: "b", Category: "V", Input: 1564, Output: 1565, Receive: 2456, Send: 2457, ModIn: 2919, ModOut: 2920}
	case VarBit:
		f = PGTypeMetadata{Kind: "b", Category: "V", Preferred: true, Input: 1579, Output: 1580, Receive: 2458, Send: 2459, ModIn: 2902, ModOut: 2921}
	case Date:
		f = PGTypeMetadata{Kind: "b", Category: "D", Input: 1084, Output: 1085, Receive: 2468, Send: 2469}
	case Time:
		f = PGTypeMetadata{Kind: "b", Category: "D", Input: 1143, Output: 1144, Receive: 2470, Send: 2471, ModIn: 2909, ModOut: 2910}
	case Timestamp:
		f = PGTypeMetadata{Kind: "b", Category: "D", Input: 1312, Output: 1313, Receive: 2474, Send: 2475, ModIn: 2905, ModOut: 2906}
	case Timestamptz:
		f = PGTypeMetadata{Kind: "b", Category: "D", Preferred: true, Input: 1150, Output: 1151, Receive: 2476, Send: 2477, ModIn: 2907, ModOut: 2908}
	case Interval:
		f = PGTypeMetadata{Kind: "b", Category: "T", Preferred: true, Input: 1160, Output: 1161, Receive: 2478, Send: 2479, ModIn: 2903, ModOut: 2904}
	case Timetz:
		f = PGTypeMetadata{Kind: "b", Category: "D", Input: 1350, Output: 1351, Receive: 2472, Send: 2473, ModIn: 2911, ModOut: 2912}
	case Regproc:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 44, Output: 45, Receive: 2444, Send: 2445}
	case Regprocedure:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 2212, Output: 2213, Receive: 2446, Send: 2447}
	case Regoper:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 2214, Output: 2215, Receive: 2448, Send: 2449}
	case Regoperator:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 2216, Output: 2217, Receive: 2450, Send: 2451}
	case Regclass:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 2218, Output: 2219, Receive: 2452, Send: 2453}
	case Regtype:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 2220, Output: 2221, Receive: 2454, Send: 2455}
	case Regnamespace:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 4084, Output: 4085, Receive: 4087, Send: 4088}
	case Regrole:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 4098, Output: 4092, Receive: 4094, Send: 4095}
	case Regcollation:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 4193, Output: 4194, Receive: 4196, Send: 4197}
	case Regconfig:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 3736, Output: 3737, Receive: 3738, Send: 3739}
	case Regdictionary:
		f = PGTypeMetadata{Kind: "b", Category: "N", Input: 3771, Output: 3772, Receive: 3773, Send: 3774}
	case Unknown:
		f = PGTypeMetadata{Kind: "p", Category: "X", Input: 109, Output: 110, Receive: 2416, Send: 2417}
	case Void:
		f = PGTypeMetadata{Kind: "p", Category: "P", Input: 2298, Output: 2299, Receive: 3120, Send: 3121}
	case Record:
		f = PGTypeMetadata{Kind: "p", Category: "P", Input: 2290, Output: 2291, Receive: 2402, Send: 2403}
	case AnyArray:
		f = PGTypeMetadata{Kind: "p", Category: "P", Input: 2296, Output: 2297, Receive: 2502, Send: 2503}
	default:
		return PGTypeMetadata{}, false
	}
	f.PostgreSQLAttributeFacts = d.AttributeFacts()
	f.Modifier = -1
	f.Collation = d.Usage().Collation.ID
	return f, true
}
