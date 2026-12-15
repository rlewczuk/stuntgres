package reference_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

// TestReferenceMACADDRBinary exercises the macaddr receive/send codec through
// raw Bind/Execute: pgx has no macaddr[] codec, so the array payload is built by
// hand from the PostgreSQL binary array framing.
func TestReferenceMACADDRBinary(t *testing.T) {
	payload, err := hex.DecodeString("08002b010203")
	if err != nil {
		t.Fatal(err)
	}
	array := make([]byte, 0, 12+4+2*(4+6))
	array = binary.BigEndian.AppendUint32(array, 1)   // rank
	array = binary.BigEndian.AppendUint32(array, 0)   // flags: no NULLs
	array = binary.BigEndian.AppendUint32(array, 829) // element type macaddr
	array = binary.BigEndian.AppendUint32(array, 2)   // dimension length
	array = binary.BigEndian.AppendUint32(array, 1)   // dimension lower bound
	for _, element := range [][]byte{payload, {0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}} {
		array = binary.BigEndian.AppendUint32(array, uint32(len(element)))
		array = append(array, element...)
	}
	const arrayText = "{08:00:2b:01:02:03,aa:bb:cc:dd:ee:ff}"

	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := pgconn.Connect(f.Ctx, f.DSNFor(b))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := conn.Close(f.Ctx); err != nil {
					t.Errorf("close wire connection: %v", err)
				}
			}()

			checkText := func(route string, result *pgconn.Result, want string) {
				t.Helper()
				if result.Err != nil || len(result.Rows) != 1 || len(result.Rows[0]) != 1 ||
					string(result.Rows[0][0]) != want {
					t.Fatalf("%s: result=%+v, want one row %q", route, result, want)
				}
			}

			// Binary Bind: parameter OID 829, format 1, six octets MSB first.
			checkText("binary input", conn.ExecParams(f.Ctx, `SELECT $1::macaddr::text`,
				[][]byte{payload}, []uint32{829}, []int16{1}, nil).Read(), macaddrSample)

			// Binary send: the same six bytes and a macaddr field in binary format.
			result := conn.ExecParams(f.Ctx, `SELECT $1::macaddr AS v`,
				[][]byte{payload}, []uint32{829}, []int16{1}, []int16{1}).Read()
			if result.Err != nil || len(result.Rows) != 1 || len(result.Rows[0]) != 1 ||
				!bytes.Equal(result.Rows[0][0], payload) {
				t.Fatalf("binary output: result=%+v, want one field %x", result, payload)
			}
			if fields := result.FieldDescriptions; len(fields) != 1 ||
				fields[0].DataTypeOID != 829 || fields[0].Format != 1 {
				t.Fatalf("binary output fields=%+v, want one macaddr field in binary format", fields)
			}

			for n := 0; n <= 5; n++ {
				result := conn.ExecParams(f.Ctx, `SELECT $1::macaddr::text`,
					[][]byte{payload[:n]}, []uint32{829}, []int16{1}, nil).Read()
				if got := fixture.ExtractDiagnostic(t, result.Err); got.Code != "08P01" || got.Message != "no data left in message" {
					t.Fatalf("%d-byte payload: diagnostic=%+v, want 08P01 no data left in message", n, got)
				}
			}
			trailing := append(append([]byte(nil), payload...), 0)
			result = conn.ExecParams(f.Ctx, `SELECT $1::macaddr::text`,
				[][]byte{trailing}, []uint32{829}, []int16{1}, nil).Read()
			if got := fixture.ExtractDiagnostic(t, result.Err); got.Code != "22P03" || got.Message != "incorrect binary data format in bind parameter 1" {
				t.Fatalf("trailing byte: diagnostic=%+v, want 22P03 incorrect binary data format in bind parameter 1", got)
			}

			// Binary macaddr[] bind: element codec through the generic array codec.
			checkText("binary array input", conn.ExecParams(f.Ctx, `SELECT $1::macaddr[]::text`,
				[][]byte{array}, []uint32{1040}, []int16{1}, nil).Read(), arrayText)

			// A text-format bind with the same OID still parses text input.
			checkText("text-format bind", conn.ExecParams(f.Ctx, `SELECT $1::macaddr::text`,
				[][]byte{[]byte("08:00:2B:01:02:03")}, []uint32{829}, []int16{0}, nil).Read(), macaddrSample)
		})
	}
}
