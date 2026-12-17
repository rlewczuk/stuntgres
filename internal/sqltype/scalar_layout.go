package sqltype

import "strconv"

// scalarLayout is the immutable per-ID physical layout shared by catalog
// metadata and scalar wire codecs.
type scalarLayout struct {
	typlen    int16
	alignment string
	storage   string
	byValue   bool
	fixedWire int
}

type scalarLayoutRow struct {
	id ID
	scalarLayout
}

// scalarLayouts is sorted by ID and covers every builtin scalar identity present
// in the catalog metadata and fixed-width wire switches. Unlisted identities use
// the variable-width defaults from scalarLayoutFor.
var scalarLayouts = [...]scalarLayoutRow{
	{id: Bool, scalarLayout: scalarLayout{typlen: 1, alignment: "c", byValue: true, fixedWire: 1}},
	{id: Bytea, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: Char, scalarLayout: scalarLayout{typlen: 1, alignment: "c", byValue: true, fixedWire: 1}},
	{id: Name, scalarLayout: scalarLayout{typlen: 64, alignment: "c"}},
	{id: Int8, scalarLayout: scalarLayout{typlen: 8, alignment: "d", byValue: true, fixedWire: 8}},
	{id: Int2, scalarLayout: scalarLayout{typlen: 2, alignment: "s", byValue: true, fixedWire: 2}},
	{id: Int4, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Regproc, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Text, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: Oid, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Tid, scalarLayout: scalarLayout{typlen: 6, alignment: "s"}},
	{id: Xid, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Cid, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: PgDDLCommand, scalarLayout: scalarLayout{typlen: int16(strconv.IntSize / 8), alignment: "d", byValue: true}},
	{id: PgType, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: PgAttribute, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: PgProc, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: PgClass, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: JSON, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: XML, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: PgNodeTree, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: TableAMHandler, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: IndexAMHandler, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: Point, scalarLayout: scalarLayout{typlen: 16, alignment: "d", fixedWire: 16}},
	{id: Lseg, scalarLayout: scalarLayout{typlen: 32, alignment: "d", fixedWire: 32}},
	{id: Path, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: Box, scalarLayout: scalarLayout{typlen: 32, alignment: "d", fixedWire: 32}},
	{id: Polygon, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: Line, scalarLayout: scalarLayout{typlen: 24, alignment: "d", fixedWire: 24}},
	{id: Cidr, scalarLayout: scalarLayout{typlen: -1, storage: "m"}},
	{id: Float4, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Float8, scalarLayout: scalarLayout{typlen: 8, alignment: "d", byValue: true, fixedWire: 8}},
	{id: Unknown, scalarLayout: scalarLayout{typlen: -2, alignment: "c"}},
	{id: Circle, scalarLayout: scalarLayout{typlen: 24, alignment: "d", fixedWire: 24}},
	{id: Macaddr8, scalarLayout: scalarLayout{typlen: 8}},
	{id: Money, scalarLayout: scalarLayout{typlen: 8, alignment: "d", byValue: true, fixedWire: 8}},
	{id: Macaddr, scalarLayout: scalarLayout{typlen: 6}},
	{id: Inet, scalarLayout: scalarLayout{typlen: -1, storage: "m"}},
	{id: ACLItem, scalarLayout: scalarLayout{typlen: 16, alignment: "d"}},
	{id: BPChar, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: VarChar, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: Date, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Time, scalarLayout: scalarLayout{typlen: 8, alignment: "d", byValue: true, fixedWire: 8}},
	{id: Timestamp, scalarLayout: scalarLayout{typlen: 8, alignment: "d", byValue: true, fixedWire: 8}},
	{id: Timestamptz, scalarLayout: scalarLayout{typlen: 8, alignment: "d", byValue: true, fixedWire: 8}},
	{id: Interval, scalarLayout: scalarLayout{typlen: 16, alignment: "d", fixedWire: 16}},
	{id: Timetz, scalarLayout: scalarLayout{typlen: 12, alignment: "d", fixedWire: 8}},
	{id: Bit, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: VarBit, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: Numeric, scalarLayout: scalarLayout{typlen: -1, storage: "m"}},
	{id: Refcursor, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: Regprocedure, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Regoper, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Regoperator, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Regclass, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Regtype, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Record, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: CString, scalarLayout: scalarLayout{typlen: -2, alignment: "c"}},
	{id: Any, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: AnyArray, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: Void, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: Trigger, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: LanguageHandler, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: Internal, scalarLayout: scalarLayout{typlen: int16(strconv.IntSize / 8), alignment: "d", byValue: true}},
	{id: AnyElement, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: AnyNonArray, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: UUID, scalarLayout: scalarLayout{typlen: 16, alignment: "c", fixedWire: 16}},
	{id: TxidSnapshot, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: FDWHandler, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: PgLSN, scalarLayout: scalarLayout{typlen: 8, alignment: "d", byValue: true, fixedWire: 8}},
	{id: TSMHandler, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: PgNDistinct, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: PgDependencies, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: AnyEnum, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: TSVector, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: Regconfig, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Regdictionary, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: JSONB, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: AnyRange, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: EventTrigger, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: JSONPath, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: Regnamespace, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Regrole, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: Regcollation, scalarLayout: scalarLayout{typlen: 4, byValue: true, fixedWire: 4}},
	{id: TimestampMultirange, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: TimestamptzMultirange, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: DateMultirange, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: AnyMultirange, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: AnyCompatibleMultirange, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: PgBrinBloomSummary, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: PgBrinMinmaxMultiSummary, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: PgMCVList, scalarLayout: scalarLayout{typlen: -1, storage: "x"}},
	{id: PgSnapshot, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: Xid8, scalarLayout: scalarLayout{typlen: 8, alignment: "d", byValue: true, fixedWire: 8}},
	{id: AnyCompatible, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: AnyCompatibleArray, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
	{id: AnyCompatibleNonArray, scalarLayout: scalarLayout{typlen: 4, byValue: true}},
	{id: AnyCompatibleRange, scalarLayout: scalarLayout{typlen: -1, alignment: "d", storage: "x"}},
}

// scalarLayoutFor returns the normalized facts for id, or the variable-width
// defaults for an absent ID. The table is a sorted slice: no map lookup or
// allocation occurs on codec and datum paths.
func scalarLayoutFor(id ID) scalarLayout {
	lo, hi := 0, len(scalarLayouts)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		row := scalarLayouts[mid]
		switch {
		case row.id < id:
			lo = mid + 1
		case row.id > id:
			hi = mid
		default:
			layout := row.scalarLayout
			if layout.alignment == "" {
				layout.alignment = "i"
			}
			if layout.storage == "" {
				layout.storage = "p"
			}
			return layout
		}
	}
	return scalarLayout{typlen: -1, alignment: "i", storage: "p"}
}
