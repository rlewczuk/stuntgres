package reference_test

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

func TestReferenceXID8ArrayWire(t *testing.T) {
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

			const table = "public.xid8_array_wire_values"
			results, err := conn.Exec(f.Ctx, `CREATE TABLE `+table+` (id integer PRIMARY KEY, v pg_catalog.xid8[])`).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "CREATE TABLE" {
				t.Fatalf("create xid8[] table: results=%v err=%v", results, err)
			}
			results, err = conn.Exec(f.Ctx, `SELECT attrelid::bigint, attnum
FROM pg_catalog.pg_attribute
WHERE attrelid = '`+table+`'::regclass::oid AND attname::text = 'v' AND NOT attisdropped`).ReadAll()
			if err != nil || len(results) != 1 || len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 2 {
				t.Fatalf("live v attribute: results=%v err=%v", results, err)
			}
			row := results[0].Rows[0]
			oid, err := strconv.ParseUint(string(row[0]), 10, 32)
			if err != nil || oid == 0 || string(row[1]) != "2" {
				t.Fatalf("live v attribute: invalid relation OID %q or attribute number %q: %v", row[0], row[1], err)
			}
			field := pgconn.FieldDescription{
				Name: "v", TableOID: uint32(oid), TableAttributeNumber: 2,
				DataTypeOID: 271, DataTypeSize: -1, TypeModifier: -1,
			}
			checkFields := func(route string, fields []pgconn.FieldDescription, format int16) {
				t.Helper()
				want := field
				want.Format = format
				if len(fields) != 1 || fields[0] != want {
					t.Errorf("%s fields: got %+v, want %+v", route, fields, want)
				}
			}
			checkSelect := func(route string, r *pgconn.ResultReader, format int16, want ...[]byte) {
				t.Helper()
				// pgconn.Read only retains field descriptions if there is a row.
				checkFields(route, r.FieldDescriptions(), format)
				for _, cell := range want {
					if !r.NextRow() {
						t.Errorf("%s: missing row", route)
						break
					}
					row := r.Values()
					if len(row) != 1 || (row[0] == nil) != (cell == nil) || !bytes.Equal(row[0], cell) {
						t.Errorf("%s row: got %#v, want one field %#v", route, row, cell)
					}
				}
				if r.NextRow() {
					t.Errorf("%s returned an unexpected extra row", route)
				}
				if tag, err := r.Close(); err != nil || tag.String() != "SELECT "+strconv.Itoa(len(want)) {
					t.Errorf("%s: tag=%q err=%v, want SELECT %d", route, tag, err, len(want))
				}
			}

			const insertName, selectName = "insert_xid8_array", "select_xid8_array"
			insert, err := conn.Prepare(f.Ctx, insertName, `INSERT INTO `+table+` VALUES ($1::integer,$2::pg_catalog.xid8[])`, nil)
			if err != nil {
				t.Fatal("prepare insert:", err)
			}
			if !slices.Equal(insert.ParamOIDs, []uint32{23, 271}) || len(insert.Fields) != 0 {
				t.Fatalf("insert Describe: got parameters %v fields %+v, want [23 271] and no fields", insert.ParamOIDs, insert.Fields)
			}
			selectRow, err := conn.Prepare(f.Ctx, selectName, `SELECT v FROM `+table+` WHERE id=$1::integer`, nil)
			if err != nil {
				t.Fatal("prepare select:", err)
			}
			if !slices.Equal(selectRow.ParamOIDs, []uint32{23}) {
				t.Errorf("select Describe: got parameters %v, want [23]", selectRow.ParamOIDs)
			}
			checkFields("select Describe", selectRow.Fields, 0)

			simple := conn.Exec(f.Ctx, `SELECT v FROM `+table+` LIMIT 0`)
			if !simple.NextResult() {
				t.Fatalf("empty simple SELECT: %v", simple.Close())
			}
			checkSelect("empty simple SELECT", simple.ResultReader(), 0)
			if simple.NextResult() {
				t.Error("simple SELECT returned an additional result")
			}
			if err := simple.Close(); err != nil {
				t.Fatal(err)
			}

			// REL_18_6 array_send: rank, NULL flag, element OID (5069), then
			// dimension length/lower bound, field length and bytes, and -1 for NULL.
			cases := []struct {
				id           string
				binary, text []byte
			}{
				{"1", []byte("\x00\x00\x00\x01" + "\x00\x00\x00\x01" + "\x00\x00\x13\xcd" +
					"\x00\x00\x00\x02" + "\x00\x00\x00\x01" + "\x00\x00\x00\x08" +
					"\xff\xff\xff\xff\xff\xff\xff\xff" + "\xff\xff\xff\xff"), []byte("{18446744073709551615,NULL}")},
				{"2", []byte("\x00\x00\x00\x00" + "\x00\x00\x00\x00" + "\x00\x00\x13\xcd"), []byte("{}")},
				{"3", nil, nil},
			}
			for _, tc := range cases {
				r := conn.ExecPrepared(f.Ctx, insertName, [][]byte{[]byte(tc.id), tc.binary}, []int16{0, 1}, nil)
				if tag, err := r.Close(); err != nil || tag.String() != "INSERT 0 1" {
					t.Fatalf("insert id %s: tag=%q err=%v, want INSERT 0 1", tc.id, tag, err)
				}
			}
			for _, tc := range cases {
				for format, cell := range [][]byte{tc.text, tc.binary} {
					r := conn.ExecPrepared(f.Ctx, selectName, [][]byte{[]byte(tc.id)}, nil, []int16{int16(format)})
					checkSelect(fmt.Sprintf("select id %s format %d", tc.id, format), r, int16(format), cell)
				}
			}
			checkSelect("missing id", conn.ExecPrepared(f.Ctx, selectName, [][]byte{[]byte("4")}, nil, []int16{1}), 1)
		})
	}
}
