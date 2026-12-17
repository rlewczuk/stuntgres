package sqltype

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"strconv"
	"testing"

	"stuntgres/internal/sqlstate"
)

type scalarLayoutExpectation struct {
	id        ID
	typlen    int16
	alignment string
	storage   string
	byValue   bool
	fixedWire int
}

// expectedScalarLayouts is copied independently from the pre-table switches in
// PostgreSQLTypeLength, AttributeFacts, binaryReceive and AppendBinaryWithEnvironment.
var expectedScalarLayouts = [...]scalarLayoutExpectation{
	{id: Bool, typlen: 1, alignment: "c", storage: "p", byValue: true, fixedWire: 1},
	{id: Bytea, typlen: -1, alignment: "i", storage: "x"},
	{id: Char, typlen: 1, alignment: "c", storage: "p", byValue: true, fixedWire: 1},
	{id: Name, typlen: 64, alignment: "c", storage: "p"},
	{id: Int8, typlen: 8, alignment: "d", storage: "p", byValue: true, fixedWire: 8},
	{id: Int2, typlen: 2, alignment: "s", storage: "p", byValue: true, fixedWire: 2},
	{id: Int4, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Regproc, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Text, typlen: -1, alignment: "i", storage: "x"},
	{id: Oid, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Tid, typlen: 6, alignment: "s", storage: "p"},
	{id: Xid, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Cid, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: PgDDLCommand, typlen: int16(strconv.IntSize / 8), alignment: "d", storage: "p", byValue: true},
	{id: PgType, typlen: -1, alignment: "d", storage: "x"},
	{id: PgAttribute, typlen: -1, alignment: "d", storage: "x"},
	{id: PgProc, typlen: -1, alignment: "d", storage: "x"},
	{id: PgClass, typlen: -1, alignment: "d", storage: "x"},
	{id: JSON, typlen: -1, alignment: "i", storage: "x"},
	{id: XML, typlen: -1, alignment: "i", storage: "x"},
	{id: PgNodeTree, typlen: -1, alignment: "i", storage: "x"},
	{id: TableAMHandler, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: IndexAMHandler, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: Point, typlen: 16, alignment: "d", storage: "p", fixedWire: 16},
	{id: Lseg, typlen: 32, alignment: "d", storage: "p", fixedWire: 32},
	{id: Path, typlen: -1, alignment: "d", storage: "x"},
	{id: Box, typlen: 32, alignment: "d", storage: "p", fixedWire: 32},
	{id: Polygon, typlen: -1, alignment: "d", storage: "x"},
	{id: Line, typlen: 24, alignment: "d", storage: "p", fixedWire: 24},
	{id: Cidr, typlen: -1, alignment: "i", storage: "m"},
	{id: Float4, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Float8, typlen: 8, alignment: "d", storage: "p", byValue: true, fixedWire: 8},
	{id: Unknown, typlen: -2, alignment: "c", storage: "p"},
	{id: Circle, typlen: 24, alignment: "d", storage: "p", fixedWire: 24},
	{id: Macaddr8, typlen: 8, alignment: "i", storage: "p"},
	{id: Money, typlen: 8, alignment: "d", storage: "p", byValue: true, fixedWire: 8},
	{id: Macaddr, typlen: 6, alignment: "i", storage: "p"},
	{id: Inet, typlen: -1, alignment: "i", storage: "m"},
	{id: ACLItem, typlen: 16, alignment: "d", storage: "p"},
	{id: BPChar, typlen: -1, alignment: "i", storage: "x"},
	{id: VarChar, typlen: -1, alignment: "i", storage: "x"},
	{id: Date, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Time, typlen: 8, alignment: "d", storage: "p", byValue: true, fixedWire: 8},
	{id: Timestamp, typlen: 8, alignment: "d", storage: "p", byValue: true, fixedWire: 8},
	{id: Timestamptz, typlen: 8, alignment: "d", storage: "p", byValue: true, fixedWire: 8},
	{id: Interval, typlen: 16, alignment: "d", storage: "p", fixedWire: 16},
	{id: Timetz, typlen: 12, alignment: "d", storage: "p", fixedWire: 8},
	{id: Bit, typlen: -1, alignment: "i", storage: "x"},
	{id: VarBit, typlen: -1, alignment: "i", storage: "x"},
	{id: Numeric, typlen: -1, alignment: "i", storage: "m"},
	{id: Refcursor, typlen: -1, alignment: "i", storage: "x"},
	{id: Regprocedure, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Regoper, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Regoperator, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Regclass, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Regtype, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Record, typlen: -1, alignment: "d", storage: "x"},
	{id: CString, typlen: -2, alignment: "c", storage: "p"},
	{id: Any, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: AnyArray, typlen: -1, alignment: "d", storage: "x"},
	{id: Void, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: Trigger, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: LanguageHandler, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: Internal, typlen: int16(strconv.IntSize / 8), alignment: "d", storage: "p", byValue: true},
	{id: AnyElement, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: AnyNonArray, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: UUID, typlen: 16, alignment: "c", storage: "p", fixedWire: 16},
	{id: TxidSnapshot, typlen: -1, alignment: "d", storage: "x"},
	{id: FDWHandler, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: PgLSN, typlen: 8, alignment: "d", storage: "p", byValue: true, fixedWire: 8},
	{id: TSMHandler, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: PgNDistinct, typlen: -1, alignment: "i", storage: "x"},
	{id: PgDependencies, typlen: -1, alignment: "i", storage: "x"},
	{id: AnyEnum, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: TSVector, typlen: -1, alignment: "i", storage: "x"},
	{id: Regconfig, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Regdictionary, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: JSONB, typlen: -1, alignment: "i", storage: "x"},
	{id: AnyRange, typlen: -1, alignment: "d", storage: "x"},
	{id: EventTrigger, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: JSONPath, typlen: -1, alignment: "i", storage: "x"},
	{id: Regnamespace, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Regrole, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: Regcollation, typlen: 4, alignment: "i", storage: "p", byValue: true, fixedWire: 4},
	{id: TimestampMultirange, typlen: -1, alignment: "d", storage: "x"},
	{id: TimestamptzMultirange, typlen: -1, alignment: "d", storage: "x"},
	{id: DateMultirange, typlen: -1, alignment: "i", storage: "x"},
	{id: AnyMultirange, typlen: -1, alignment: "d", storage: "x"},
	{id: AnyCompatibleMultirange, typlen: -1, alignment: "d", storage: "x"},
	{id: PgBrinBloomSummary, typlen: -1, alignment: "i", storage: "x"},
	{id: PgBrinMinmaxMultiSummary, typlen: -1, alignment: "i", storage: "x"},
	{id: PgMCVList, typlen: -1, alignment: "i", storage: "x"},
	{id: PgSnapshot, typlen: -1, alignment: "d", storage: "x"},
	{id: Xid8, typlen: 8, alignment: "d", storage: "p", byValue: true, fixedWire: 8},
	{id: AnyCompatible, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: AnyCompatibleArray, typlen: -1, alignment: "d", storage: "x"},
	{id: AnyCompatibleNonArray, typlen: 4, alignment: "i", storage: "p", byValue: true},
	{id: AnyCompatibleRange, typlen: -1, alignment: "d", storage: "x"},
}

func TestScalarLayout(t *testing.T) {
	if len(scalarLayouts) != len(expectedScalarLayouts) {
		t.Fatalf("table rows = %d, want %d", len(scalarLayouts), len(expectedScalarLayouts))
	}
	for i, row := range scalarLayouts {
		if i > 0 && scalarLayouts[i-1].id >= row.id {
			t.Fatalf("scalarLayouts not strictly sorted at %d: %d <= %d", i, row.id, scalarLayouts[i-1].id)
		}
	}
	types := testTypes()
	for i, want := range expectedScalarLayouts {
		if got := scalarLayouts[i].id; got != want.id {
			t.Fatalf("row %d id = %d, want %d", i, got, want.id)
		}
		wantLayout := scalarLayout{
			typlen:    want.typlen,
			alignment: want.alignment,
			storage:   want.storage,
			byValue:   want.byValue,
			fixedWire: want.fixedWire,
		}
		if got := scalarLayoutFor(want.id); got != wantLayout {
			t.Fatalf("layout %d = %+v, want %+v", want.id, got, wantLayout)
		}
		d := types[want.id]
		if d == nil {
			t.Fatalf("missing builtin descriptor %d", want.id)
		}
		if got := d.PostgreSQLTypeLength(); got != want.typlen {
			t.Fatalf("PostgreSQLTypeLength(%d) = %d, want %d", want.id, got, want.typlen)
		}
		wantFacts := PostgreSQLAttributeFacts{
			Length:    want.typlen,
			ByValue:   want.byValue,
			Alignment: want.alignment,
			Storage:   want.storage,
		}
		if got := d.AttributeFacts(); got != wantFacts {
			t.Fatalf("AttributeFacts(%d) = %+v, want %+v", want.id, got, wantFacts)
		}
	}
	defaultLayout := scalarLayout{typlen: -1, alignment: "i", storage: "p"}
	for _, id := range []ID{0, ID(1 << 30)} {
		if got := scalarLayoutFor(id); got != defaultLayout {
			t.Fatalf("absent layout %d = %+v, want %+v", id, got, defaultLayout)
		}
	}
	for _, want := range expectedScalarLayouts {
		if want.fixedWire == 0 {
			continue
		}
		t.Run("wire/"+itoad(want.id), func(t *testing.T) {
			testScalarLayoutWire(t, types[want.id], want)
		})
	}
}

func itoad(id ID) string { return strconv.FormatUint(uint64(id), 10) }

func testScalarLayoutWire(t *testing.T, d *Descriptor, want scalarLayoutExpectation) {
	t.Helper()
	sample := scalarLayoutWireSample(t, want.id)
	sendLen := want.fixedWire
	if want.id == Timetz {
		sendLen = 12
	}
	if len(sample) != sendLen {
		t.Fatalf("sample length = %d, want %d", len(sample), sendLen)
	}
	v, err := d.BinaryInputWithEnvironment(context.Background(), sample, -1, InputEnvironment{})
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	out, err := d.AppendBinaryWithEnvironment(context.Background(), nil, v, OutputEnvironment{})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(out) != sendLen || !bytes.Equal(out, sample) {
		t.Fatalf("send = %x (len %d), want %x (len %d)", out, len(out), sample, sendLen)
	}
	wantCode, wantMessage := "08P01", "insufficient data left in message"
	short := sample[:want.fixedWire-1]
	if want.fixedWire == 1 {
		short = nil
		wantCode, wantMessage = "08P01", "no data left in message"
	}
	testScalarLayoutShort(t, d, short, wantCode, wantMessage)
	if want.id == Timetz {
		// Receive admits the 8-byte Timetz guard, then validates the 12-byte zone layout.
		testScalarLayoutShort(t, d, sample[:8], "08P01", "insufficient data left in message")
	}
}

func testScalarLayoutShort(t *testing.T, d *Descriptor, input []byte, wantCode, wantMessage string) {
	t.Helper()
	_, err := d.BinaryInputWithEnvironment(context.Background(), input, -1, InputEnvironment{})
	var se *sqlstate.Error
	if !errors.As(err, &se) || se.Code != wantCode || se.Message != wantMessage {
		t.Fatalf("short receive len %d: %v, want %s %q", len(input), err, wantCode, wantMessage)
	}
}

func scalarLayoutFloats(values ...float64) []byte {
	out := make([]byte, 0, 8*len(values))
	for _, n := range values {
		out = binary.BigEndian.AppendUint64(out, math.Float64bits(n))
	}
	return out
}

func scalarLayoutWireSample(t *testing.T, id ID) []byte {
	t.Helper()
	switch id {
	case Bool:
		return []byte{1}
	case Char:
		return []byte{'A'}
	case Int2:
		return binary.BigEndian.AppendUint16(nil, 7)
	case Int4, Oid, Xid, Cid, Regclass, Regtype, Regrole, Regoper, Regoperator, Regproc, Regprocedure, Regcollation, Regnamespace, Regconfig, Regdictionary, Date:
		return binary.BigEndian.AppendUint32(nil, 7)
	case Int8, Xid8, PgLSN, Money, Time, Timestamp, Timestamptz:
		return binary.BigEndian.AppendUint64(nil, 7)
	case Float4:
		return binary.BigEndian.AppendUint32(nil, math.Float32bits(1.5))
	case Float8:
		return binary.BigEndian.AppendUint64(nil, math.Float64bits(1.5))
	case UUID:
		return []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	case Interval:
		return binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint64(nil, 7), 3), 2)
	case Timetz:
		return binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint64(nil, 7), 3600)
	case Point:
		return scalarLayoutFloats(1.5, 2.5)
	case Circle:
		return scalarLayoutFloats(1.5, 2.5, 3.5)
	case Line:
		return scalarLayoutFloats(1.5, 2.5, 3.5)
	case Lseg:
		return scalarLayoutFloats(1.5, 2.5, 3.5, 4.5)
	case Box:
		return scalarLayoutFloats(3.5, 4.5, 1.5, 2.5)
	default:
		t.Fatalf("missing wire sample for %d", id)
		return nil
	}
}
