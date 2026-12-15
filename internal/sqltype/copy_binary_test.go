package sqltype

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"stuntgres/internal/sqlstate"
	"testing"
)

func binaryUnitTypes() map[ID]*Descriptor {
	m := make(map[ID]*Descriptor)
	for _, d := range Builtins() {
		m[d.id] = d
	}
	return m
}
func binaryUnitHex(t *testing.T, s string) []byte {
	t.Helper()
	p, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func binaryUnitCase(t *testing.T, d *Descriptor, input, want string) {
	t.Helper()
	p := binaryUnitHex(t, input)
	v, err := d.BinaryInputWithEnvironment(context.Background(), p, -1, InputEnvironment{})
	if err != nil {
		t.Fatal(d.name, err)
	}
	if v.typ != d || v.null {
		t.Fatal("binary descriptor identity", v)
	}
	if d.id == Regclass {
		text, err := d.Input(context.Background(), v.text, -1)
		if err != nil || v.integer != text.integer || v.oid != text.oid || !SameDatum(v, text) {
			t.Fatal("binary regclass lost canonical identity", v, text, err)
		}
	}
	// A nonempty prefix also proves appending preserves caller-owned scratch.
	out, err := d.AppendBinaryWithEnvironment(context.Background(), []byte{7, 9}, v, OutputEnvironment{})
	expected := append([]byte{7, 9}, binaryUnitHex(t, want)...)
	if err != nil || !bytes.Equal(out, expected) {
		t.Fatalf("%s output=%x expected=%x err=%v", d.name, out, expected, err)
	}
	if len(p) > 0 {
		before := v
		p[0] ^= 255
		again, err := d.AppendBinaryWithEnvironment(context.Background(), nil, before, OutputEnvironment{})
		if err != nil || !bytes.Equal(again, expected[2:]) {
			t.Fatal("value borrowed mutable input", d.name, err)
		}
	}
}
func TestBinaryScalar(t *testing.T) {
	types := binaryUnitTypes()
	for _, tc := range []struct {
		id          ID
		input, want string
	}{{Bool, "02", "01"}, {Char, "00", "00"}, {Char, "ff", "ff"}, {Int2, "fffe", "fffe"}, {Int4, "0000002a", "0000002a"}, {Int8, "ffffffffffffffff", "ffffffffffffffff"}, {Oid, "ffffffff", "ffffffff"}, {Xid, "0000002a", "0000002a"}, {Regtype, "00000017", "00000017"}, {Regclass, "0000002a", "0000002a"}, {Float4, "80000000", "80000000"}, {Float8, "7ff0000000000000", "7ff0000000000000"}, {Money, "00000000000004d2", "00000000000004d2"}, {UUID, "00112233445566778899aabbccddeeff", "00112233445566778899aabbccddeeff"}, {Bytea, "00ff5c", "00ff5c"}, {Text, "6869", "6869"}, {Name, "6162", "6162"}} {
		t.Run(tc.input+"/"+types[tc.id].name, func(t *testing.T) { binaryUnitCase(t, types[tc.id], tc.input, tc.want) })
	}
	for _, tc := range []struct {
		id                  ID
		wire, code, message string
	}{
		{Int4, "00", "08P01", "insufficient data left in message"},
		{Char, "", "08P01", "no data left in message"},
		{Char, "0000", "22P03", "incorrect binary data format"},
		{Xid, "00", "08P01", "insufficient data left in message"},
		{Xid, "0000002a00", "22P03", "incorrect binary data format"},
	} {
		t.Run(types[tc.id].name+"/"+tc.wire+"/diagnostic", func(t *testing.T) {
			_, err := types[tc.id].BinaryInputWithEnvironment(context.Background(), binaryUnitHex(t, tc.wire), -1, InputEnvironment{})
			var diagnostic *sqlstate.Error
			want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: tc.code, Message: tc.message}
			if !errors.As(err, &diagnostic) || *diagnostic != want {
				t.Fatal(err)
			}
		})
	}
}
func TestBinaryMacaddr(t *testing.T) {
	ctx := context.Background()
	d := binaryUnitTypes()[Macaddr]
	binaryUnitCase(t, d, "08002b010203", "08002b010203")
	v, err := d.BinaryInputWithEnvironment(ctx, binaryUnitHex(t, "08002b010203"), -1, InputEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	if address, err := v.MACADDR(); err != nil || address != 0x08002b010203 {
		t.Fatal("received address", address, err)
	}
	for n := 0; n <= 5; n++ {
		_, err := d.BinaryInputWithEnvironment(ctx, make([]byte, n), -1, InputEnvironment{})
		var diagnostic *sqlstate.Error
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "08P01", Message: "no data left in message"}
		if !errors.As(err, &diagnostic) || *diagnostic != want {
			t.Fatalf("%d-byte payload: diagnostic=%#v err=%v", n, diagnostic, err)
		}
	}
	_, err = d.BinaryInputWithEnvironment(ctx, binaryUnitHex(t, "08002b01020300"), -1, InputEnvironment{})
	var diagnostic *sqlstate.Error
	want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22P03", Message: "incorrect binary data format"}
	if !errors.As(err, &diagnostic) || *diagnostic != want {
		t.Fatal("trailing byte", diagnostic, err)
	}
	for _, err := range []error{d.CheckBinaryInputDeclaration(), d.CheckBinaryInput(), d.CheckBinaryOutput()} {
		if err != nil {
			t.Fatal("binary boundary", err)
		}
	}
}

func TestBinaryTemporal(t *testing.T) {
	types := binaryUnitTypes()
	for _, tc := range []struct {
		id   ID
		wire string
	}{{Date, "ffffffff"}, {Date, "7fffffff"}, {Time, "000000141dd76000"}, {Timetz, "0000000000000000ffffe3e0"}, {Timestamp, "ffffffffffffffff"}, {Timestamptz, "7fffffffffffffff"}, {Interval, "00000000000000010000000200000003"}} {
		t.Run(types[tc.id].name+"/"+tc.wire, func(t *testing.T) { binaryUnitCase(t, types[tc.id], tc.wire, tc.wire) })
	}
	for _, wire := range []string{"00000000000000000000e0ff", "0000000000000000ffff1f01"} {
		binaryUnitCase(t, types[Timetz], wire, wire)
	}
	for _, tc := range []struct{ wire, code, message string }{
		{"00000000000000000000e100", "22009", "time zone displacement out of range"},
		{"0000000000000000ffff1f00", "22009", "time zone displacement out of range"},
		{"000000141dd76001", "22008", "time out of range"},
		{"000000141dd760010000e100", "22008", "time out of range"},
	} {
		t.Run("timetz/"+tc.wire+"/diagnostic", func(t *testing.T) {
			_, err := types[Timetz].BinaryInputWithEnvironment(context.Background(), binaryUnitHex(t, tc.wire), -1, InputEnvironment{})
			var diagnostic *sqlstate.Error
			want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: tc.code, Message: tc.message}
			if !errors.As(err, &diagnostic) || *diagnostic != want {
				t.Fatal(err)
			}
		})
	}
}
func TestBinaryStructured(t *testing.T) {
	types := binaryUnitTypes()
	for _, tc := range []struct {
		id          ID
		input, want string
	}{{Numeric, "0002000000000002000c0d48", "0002000000000002000c0d48"}, {Numeric, "0002000000000000000c0d48", "0001000000000000000c"}, {Numeric, "00000000d0000000", "00000000d0000020"}, {JSON, "7b2261223a317d", "7b2261223a317d"}, {JSONB, "017b2261223a317d", "017b2261223a20317d"}, {JSONPath, "01242e61", "01242e226122"}, {Bit, "00000003bf", "00000003a0"}, {Inet, "02180104c0000201", "02180004c0000201"}, {Cidr, "02180004c0000200", "02180104c0000200"}} {
		t.Run(types[tc.id].name+"/"+tc.input, func(t *testing.T) { binaryUnitCase(t, types[tc.id], tc.input, tc.want) })
	}
	t.Run("SpecialNativeInvariant", binaryReviewSpecialNative)
}
func TestBinaryTSVector(t *testing.T) {
	ctx := context.Background()
	d := binaryUnitTypes()[TSVector]
	repro := "00000003636174000001c003666174000002000200047261740000018005"
	binaryUnitCase(t, d, repro, repro)

	v, err := d.BinaryInputWithEnvironment(ctx, binaryUnitHex(t, repro), -1, InputEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	if text, err := d.Output(ctx, v); err != nil || text != `'cat':3A 'fat':2,4 'rat':5B` {
		t.Fatalf("output=%q err=%v", text, err)
	}

	for _, tc := range []struct{ name, wire, code, message string }{
		{"trailing byte", repro + "00", "22P03", "incorrect binary data format"},
		{"truncated count", "000000", "08P01", "insufficient data left in message"},
		{"unterminated word", "0000000161", "08P01", "invalid string in message"},
		{"misordered positions", "000000016100000200020002", "XX000", "position information is misordered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := d.BinaryInputWithEnvironment(ctx, binaryUnitHex(t, tc.wire), -1, InputEnvironment{})
			var diagnostic *sqlstate.Error
			want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: tc.code, Message: tc.message}
			if !errors.As(err, &diagnostic) || *diagnostic != want {
				t.Fatalf("diagnostic=%#v err=%v", diagnostic, err)
			}
		})
	}

	binaryUnitCase(t, d, "00000000", "00000000")
	empty, err := d.BinaryInputWithEnvironment(ctx, binaryUnitHex(t, "00000000"), -1, InputEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	if text, err := d.Output(ctx, empty); err != nil || text != "" {
		t.Fatalf("empty output=%q err=%v", text, err)
	}

	// Lexemes are client-encoding data: receive converts to UTF-8 and send
	// converts back, independent of the raw bytes carried in the value.
	policy := clientPolicy(t, "LATIN1")
	wire := binaryUnitHex(t, "00000001e9000000")
	input := InputEnvironment{ByteTransport: true, Transport: policy}
	latin, err := d.BinaryInputWithEnvironment(ctx, wire, -1, input)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := d.Output(ctx, latin); err != nil || text != `'é'` {
		t.Fatalf("LATIN1 output=%q err=%v", text, err)
	}
	out, err := d.AppendBinaryWithEnvironment(ctx, nil, latin, OutputEnvironment{ByteTransport: true, Transport: policy})
	if err != nil || !bytes.Equal(out, wire) {
		t.Fatalf("LATIN1 send=%x err=%v, want %x", out, err, wire)
	}
}
func TestBinaryNested(t *testing.T) {
	types := binaryUnitTypes()
	a, err := Array(50000, "_owned", types[Int4])
	if err != nil {
		t.Fatal(err)
	}
	binaryUnitCase(t, a, "0000000100000000000000170000000100000001ffffffff", "0000000100000001000000170000000100000001ffffffff")
	c, err := Composite(50001, "pair", "public.pair", 0, []CompositeMember{{Attribute: 1, Name: "i", Usage: types[Int4].Usage()}, {Attribute: 2, Name: "t", Usage: types[Text].Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	binaryUnitCase(t, c, "0000000200000017000000040000002a00000019000000026869", "0000000200000017000000040000002a00000019000000026869")
	binaryUnitCase(t, types[Int4Range], "0200000004000000010000000400000003", "0200000004000000010000000400000003")
	binaryUnitCase(t, types[Int4Multirange], "00000001000000110200000004000000010000000400000003", "00000001000000110200000004000000010000000400000003")
	domain, err := Domain(50002, "positive", "public.positive", types[Int4].Usage())
	if err != nil {
		t.Fatal(err)
	}
	binaryUnitCase(t, domain, "0000002a", "0000002a")
	// Enum arrays have a real descriptor codec even though table DDL excludes
	// them. User OIDs are advisory on receive; send uses the owned descriptor.
	mood, err := Enum(50003, "mood", "public.mood", []string{"happy"})
	if err != nil {
		t.Fatal(err)
	}
	moods, err := Array(50004, "_mood", mood)
	if err != nil {
		t.Fatal(err)
	}
	binaryUnitCase(t, moods, "00000001000000000000c3530000000200000001000000056861707079ffffffff", "00000001000000010000c3530000000200000001000000056861707079ffffffff")
	binaryUnitCase(t, moods, "00000001000000000000c3550000000100000001000000056861707079", "00000001000000000000c3530000000100000001000000056861707079")
	t.Run("ReviewNestedRegressions", binaryReviewNestedRegressions)
}

func binaryReviewSpecialNative(t *testing.T) {
	types := binaryUnitTypes()
	ctx := context.Background()
	for _, tc := range []struct {
		input, canonical, text string
		special                uint8
	}{
		{"00000000d0000020", "00000000d0000020", "Infinity", numericInfinity},
		{"00000000f0000020", "00000000f0000020", "-Infinity", numericNegativeInfinity},
		{"00000000c0000020", "00000000c0000000", "NaN", numericNaN},
	} {
		t.Run(tc.text, func(t *testing.T) {
			v, err := types[Numeric].BinaryInputWithEnvironment(ctx, binaryUnitHex(t, tc.input), -1, InputEnvironment{})
			if err != nil || v.special != tc.special || v.scale != 0 || v.exponent != 0 || v.negative || v.text != "" {
				t.Fatal("special native invariant", v, err)
			}
			binaryUnitCase(t, types[Numeric], tc.input, tc.canonical)
			rangeWire := "1200000008" + tc.canonical
			for _, nested := range []struct {
				d          *Descriptor
				wire, text string
			}{
				{types[NumRange], rangeWire, "[" + tc.text + ",)"},
				{types[NumMultirange], "000000010000000d" + rangeWire, "{[" + tc.text + ",)}"},
			} {
				actual, err := nested.d.BinaryInputWithEnvironment(ctx, binaryUnitHex(t, nested.wire), -1, InputEnvironment{})
				if err != nil {
					t.Fatal(err)
				}
				textual, err := nested.d.Input(ctx, nested.text, -1)
				if err != nil {
					t.Fatal(err)
				}
				if nested.d.id == NumRange {
					if !actual.validRange() || actual.rangeDatum != textual.rangeDatum {
						t.Fatal("binary/text range identity", actual)
					}
				} else if !actual.validMultirange() || len(actual.multirangePayload().members) != 1 || actual.multirangePayload().members[0] != textual.multirangePayload().members[0] {
					t.Fatal("binary/text multirange identity", actual)
				}
				out, err := nested.d.Output(ctx, actual)
				if err != nil || out != nested.text {
					t.Fatal(out, err)
				}
				binaryUnitCase(t, nested.d, nested.wire, nested.wire)
			}
		})
	}
}

func binaryReviewNestedRegressions(t *testing.T) {
	types := binaryUnitTypes()
	record, err := Composite(50010, "one", "public.one", 0, []CompositeMember{{Attribute: 1, Name: "i", Usage: types[Int4].Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                string
		d                   *Descriptor
		wire, code, message string
	}{
		{"array_utf8_before_missing", types[ID(1009)], "000000010000000000000019000000020000000100000001ff", "22021", "invalid byte sequence for encoding \"UTF8\": 0xff"},
		{"array_valid_before_missing", types[ID(1009)], "00000001000000000000001900000002000000010000000161", "08P01", "insufficient data left in message"},
		{"array_declared_truncated", types[ID(1007)], "00000001000000000000001700000001000000010000000400", "22P03", "insufficient data left in message"},
		{"record_declared_truncated", record, "00000001000000170000000400", "22P03", "insufficient data left in message"},
		{"array_incomplete_length", types[ID(1007)], "0000000100000000000000170000000100000001000000", "08P01", "insufficient data left in message"},
		{"record_incomplete_length", record, "0000000100000017000000", "08P01", "insufficient data left in message"},
		{"array_complete_short_child", types[ID(1007)], "00000001000000000000001700000001000000010000000100", "08P01", "insufficient data left in message"},
		{"record_complete_short_child", record, "00000001000000170000000100", "08P01", "insufficient data left in message"},
		{"range_underflow_unchanged", types[Int4Range], "020000000400", "08P01", "insufficient data left in message"},
		{"multirange_underflow_unchanged", types[Int4Multirange], "000000010000000402", "08P01", "insufficient data left in message"},
		{"multirange_reversed_before_missing", types[Int4Multirange], "00000006000000110200000004000000020000000400000001", "22000", "range lower bound must be less than or equal to range upper bound"},
		{"multirange_empty_input_before_missing", types[Int4Multirange], "0000000200000000", "08P01", "no data left in message"},
		{"multirange_negative_count_unchanged", types[Int4Multirange], "ffffffff", "XX000", "invalid memory alloc request size 34359738360"},
		{"multirange_oversized_count_unchanged", types[Int4Multirange], "08000000", "XX000", "invalid memory alloc request size 1073741824"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.d.BinaryInputWithEnvironment(context.Background(), binaryUnitHex(t, tc.wire), -1, InputEnvironment{})
			var diagnostic *sqlstate.Error
			want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: tc.code, Message: tc.message}
			if !errors.As(err, &diagnostic) || *diagnostic != want {
				t.Fatal(err)
			}
		})
	}
	t.Run("AnnouncedCardinalityDoesNotAllocateElements", func(t *testing.T) {
		small := binaryUnitHex(t, "0000000100000000000000170000000100000001")
		large := binaryUnitHex(t, "00000001000000000000001707ffffff00000001")
		allocations := func(payload []byte) float64 {
			return testing.AllocsPerRun(5, func() {
				_, err := types[ID(1007)].BinaryInputWithEnvironment(context.Background(), payload, -1, InputEnvironment{})
				var diagnostic *sqlstate.Error
				if !errors.As(err, &diagnostic) || diagnostic.Code != "08P01" {
					t.Fatal(err)
				}
			})
		}
		if smallAllocs, largeAllocs := allocations(small), allocations(large); largeAllocs > smallAllocs {
			t.Fatal("allocation grew with absent announced elements", smallAllocs, largeAllocs)
		}
	})
	t.Run("MultirangeFailedFirstMemberDoesNotAllocateStorage", func(t *testing.T) {
		ctx := context.Background()
		env := InputEnvironment{}
		member := binaryUnitHex(t, "0200000004000000020000000400000001")
		// Bound the test's announced capacity even if eager allocation returns.
		container := binaryUnitHex(t, "00001000000000110200000004000000020000000400000001")
		allocations := func(receive func() error) float64 {
			return testing.AllocsPerRun(5, func() {
				err := receive()
				var diagnostic *sqlstate.Error
				want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22000", Message: "range lower bound must be less than or equal to range upper bound"}
				if !errors.As(err, &diagnostic) || *diagnostic != want {
					t.Fatal(err)
				}
			})
		}
		memberAllocs := allocations(func() error { _, _, err := types[Int4Range].binaryRange(ctx, member, env); return err })
		containerAllocs := allocations(func() error { _, _, err := types[Int4Multirange].binaryMultirange(ctx, container, env); return err })
		if containerAllocs > memberAllocs {
			t.Fatal("multirange allocated storage before first successful member", memberAllocs, containerAllocs)
		}
	})
	for _, tc := range []struct {
		expected ID
		supplied uint32
		column   int
		message  string
	}{
		{VarChar, 1114, 0, "binary data has array element type 1114 (timestamp without time zone) instead of expected 1043 (character varying)"},
		{Timestamp, 1043, 1, "binary data has type 1043 (character varying) instead of expected 1114 (timestamp without time zone) in record column 1"},
		{Timetz, 1083, 1, "binary data has type 1083 (time without time zone) instead of expected 1266 (time with time zone) in record column 1"},
		{ID(1007), 1009, 1, "binary data has type 1009 (text[]) instead of expected 1007 (integer[]) in record column 1"},
		{Int4, 9999, 0, "binary data has array element type 9999 (9999) instead of expected 23 (integer)"},
	} {
		err := binaryOIDMismatch(types[tc.expected], tc.supplied, tc.column)
		var diagnostic *sqlstate.Error
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42804", Message: tc.message}
		if !errors.As(err, &diagnostic) || *diagnostic != want {
			t.Fatal(err)
		}
	}
	if err := binaryOIDMismatch(types[Int4], 50010, 0); err != nil {
		t.Fatal("user OID permissiveness changed", err)
	}
}

func binaryGeometryFloats(values ...float64) []byte {
	out := make([]byte, 0, 8*len(values))
	for _, n := range values {
		out = binary.BigEndian.AppendUint64(out, math.Float64bits(n))
	}
	return out
}
func binaryGeometryCount(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
func binaryGeometryPath(closed byte, values ...float64) []byte {
	out := append([]byte{closed}, binaryGeometryCount(uint32(len(values)/2))...)
	return append(out, binaryGeometryFloats(values...)...)
}
func binaryGeometryPolygon(values ...float64) []byte {
	return append(binaryGeometryCount(uint32(len(values)/2)), binaryGeometryFloats(values...)...)
}
func binaryGeometryUnitCase(t *testing.T, d *Descriptor, input, want []byte) {
	t.Helper()
	binaryUnitCase(t, d, hex.EncodeToString(input), hex.EncodeToString(want))
}
func binaryGeometryUnitError(t *testing.T, d *Descriptor, input []byte, code, message string) {
	t.Helper()
	_, err := d.BinaryInputWithEnvironment(context.Background(), input, -1, InputEnvironment{})
	var diagnostic *sqlstate.Error
	want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message}
	if !errors.As(err, &diagnostic) || *diagnostic != want {
		t.Fatalf("%s %x: diagnostic %#v, want %s / %s", d.name, input, diagnostic, code, message)
	}
}
func TestBinaryGeometry(t *testing.T) {
	types := binaryUnitTypes()
	ctx := context.Background()
	nan := math.Float64frombits(0x7ff8000000000001)
	negativeZero := math.Copysign(0, -1)
	for _, tc := range []struct {
		name        string
		id          ID
		input, want []byte
	}{
		{"point", Point, binaryGeometryFloats(1, 2), binaryGeometryFloats(1, 2)},
		{"line", Line, binaryGeometryFloats(1, -1, 0), binaryGeometryFloats(1, -1, 0)},
		{"lseg", Lseg, binaryGeometryFloats(1, 2, 3, 4), binaryGeometryFloats(1, 2, 3, 4)},
		// BOX alone normalizes corners; float8_lt treats NaN as greater than any number.
		{"box reorder", Box, binaryGeometryFloats(1, 2, 3, 4), binaryGeometryFloats(3, 4, 1, 2)},
		{"box ordered", Box, binaryGeometryFloats(3, 4, 1, 2), binaryGeometryFloats(3, 4, 1, 2)},
		{"box NaN high", Box, binaryGeometryFloats(nan, 3, 1, 2), binaryGeometryFloats(nan, 3, 1, 2)},
		{"box NaN low", Box, binaryGeometryFloats(1, 3, nan, 2), binaryGeometryFloats(nan, 3, 1, 2)},
		{"box signed zero", Box, binaryGeometryFloats(negativeZero, 2, 0, 0), binaryGeometryFloats(negativeZero, 2, 0, 0)},
		{"path closed", Path, binaryGeometryPath(1, 1, 2, 3, 4), binaryGeometryPath(1, 1, 2, 3, 4)},
		{"path open", Path, binaryGeometryPath(0, 1, 2, 3, 4), binaryGeometryPath(0, 1, 2, 3, 4)},
		{"path flag closes", Path, binaryGeometryPath(2, 1, 2, 3, 4), binaryGeometryPath(1, 1, 2, 3, 4)},
		{"polygon", Polygon, binaryGeometryPolygon(1, 2, 3, 4, 5, 1), binaryGeometryPolygon(1, 2, 3, 4, 5, 1)},
		{"circle unchanged", Circle, binaryGeometryFloats(1, 2, 3), binaryGeometryFloats(1, 2, 3)},
	} {
		t.Run(tc.name, func(t *testing.T) { binaryGeometryUnitCase(t, types[tc.id], tc.input, tc.want) })
	}
	// Received variable-length payloads own their point slices.
	for _, tc := range []struct {
		id   ID
		wire []byte
	}{{Path, binaryGeometryPath(1, 1, 2, 3, 4)}, {Polygon, binaryGeometryPolygon(1, 2, 3, 4, 5, 1)}} {
		d := types[tc.id]
		payload := append([]byte(nil), tc.wire...)
		v, err := d.BinaryInputWithEnvironment(ctx, payload, -1, InputEnvironment{})
		if err != nil {
			t.Fatal(tc.id, err)
		}
		want, err := d.AppendBinaryWithEnvironment(ctx, nil, v, OutputEnvironment{})
		if err != nil {
			t.Fatal(tc.id, err)
		}
		for i := range payload {
			payload[i] ^= 0xff
		}
		got, err := d.AppendBinaryWithEnvironment(ctx, nil, v, OutputEnvironment{})
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal("value borrowed mutable input", tc.id, err)
		}
	}
	for _, tc := range []struct {
		name, code, message string
		id                  ID
		input               []byte
	}{
		{"point short", "08P01", "insufficient data left in message", Point, binaryGeometryFloats(1)[:7]},
		{"line short", "08P01", "insufficient data left in message", Line, binaryGeometryFloats(1, -1)[:15]},
		{"lseg short", "08P01", "insufficient data left in message", Lseg, binaryGeometryFloats(1, 2, 3)[:23]},
		{"box short", "08P01", "insufficient data left in message", Box, binaryGeometryFloats(1, 2, 3, 4)[:31]},
		{"path empty", "08P01", "no data left in message", Path, nil},
		{"path without count", "08P01", "insufficient data left in message", Path, []byte{1}},
		{"path short points", "08P01", "insufficient data left in message", Path, binaryGeometryPath(1, 1, 2, 3, 4)[:len(binaryGeometryPath(1, 1, 2, 3, 4))-1]},
		{"path zero points", "22P03", `invalid number of points in external "path" value`, Path, binaryGeometryPath(1)},
		{"path negative points", "22P03", `invalid number of points in external "path" value`, Path, append([]byte{1}, binaryGeometryCount(0xffffffff)...)},
		{"path at limit", "22P03", `invalid number of points in external "path" value`, Path, append([]byte{1}, binaryGeometryCount(134217726)...)},
		{"path below limit short", "08P01", "insufficient data left in message", Path, append([]byte{1}, binaryGeometryCount(134217725)...)},
		{"polygon empty", "08P01", "insufficient data left in message", Polygon, nil},
		{"polygon short points", "08P01", "insufficient data left in message", Polygon, binaryGeometryPolygon(1, 2, 3, 4)[:len(binaryGeometryPolygon(1, 2, 3, 4))-1]},
		{"polygon zero points", "22P03", `invalid number of points in external "polygon" value`, Polygon, binaryGeometryPolygon()},
		{"polygon negative points", "22P03", `invalid number of points in external "polygon" value`, Polygon, binaryGeometryCount(0xffffffff)},
		{"polygon at limit", "22P03", `invalid number of points in external "polygon" value`, Polygon, binaryGeometryCount(134217725)},
		{"polygon below limit short", "08P01", "insufficient data left in message", Polygon, binaryGeometryCount(134217724)},
		{"line zero", "22P03", "invalid line specification: A and B cannot both be zero", Line, binaryGeometryFloats(0, 0, 1)},
		{"line fuzzy zero", "22P03", "invalid line specification: A and B cannot both be zero", Line, binaryGeometryFloats(1e-7, -1e-6, 1)},
		{"point trailing byte", "22P03", "incorrect binary data format", Point, append(binaryGeometryFloats(1, 2), 0)},
		{"line trailing byte", "22P03", "incorrect binary data format", Line, append(binaryGeometryFloats(1, -1, 0), 0)},
	} {
		t.Run(tc.name, func(t *testing.T) { binaryGeometryUnitError(t, types[tc.id], tc.input, tc.code, tc.message) })
	}
	// An untrusted count must not size an allocation before the payload proves it.
	for _, tc := range []struct {
		name string
		id   ID
	}{
		{"path", Path}, {"polygon", Polygon},
	} {
		t.Run(tc.name+"/absent points do not allocate", func(t *testing.T) {
			d := types[tc.id]
			count := binaryGeometryCount(1)
			if tc.id == Path {
				count = append([]byte{1}, count...)
			}
			large := append([]byte(nil), count...)
			large = append(large[:len(large)-1], 0x07, 0xff, 0xff, 0xfd)
			allocations := func(payload []byte) float64 {
				return testing.AllocsPerRun(5, func() {
					_, err := d.BinaryInputWithEnvironment(ctx, payload, -1, InputEnvironment{})
					var diagnostic *sqlstate.Error
					if !errors.As(err, &diagnostic) || diagnostic.Code != "08P01" {
						t.Fatal(err)
					}
				})
			}
			if smallAllocs, largeAllocs := allocations(count), allocations(large); largeAllocs > smallAllocs {
				t.Fatal("allocation grew with absent announced points", smallAllocs, largeAllocs)
			}
		})
	}
}
