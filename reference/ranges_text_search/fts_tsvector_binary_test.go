package reference_test

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

// ftsTsvectorBinaryPayload is pgx's binary encoding of 'cat':3A 'fat':2,4 'rat':5B:
// int32 lexeme count, then per lexeme the null-terminated word, uint16 position
// count and the packed weight<<14|position words (A=3, B=2, C=1, D=0).
const ftsTsvectorBinaryHex = "00000003636174000001c003666174000002000200047261740000018005"

const ftsTsvectorBinaryText = `'cat':3A 'fat':2,4 'rat':5B`

func TestReferenceFTSTsvectorBinary(t *testing.T) {
	payload, err := hex.DecodeString(ftsTsvectorBinaryHex)
	if err != nil {
		t.Fatal(err)
	}
	truncatedCount := payload[:3] // the count's last byte is missing
	trailing := append(append([]byte(nil), payload...), 0)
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

			results, err := conn.Exec(f.Ctx, `CREATE TABLE public.fts_tsvector_binary (id integer PRIMARY KEY, v tsvector)`).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "CREATE TABLE" {
				t.Fatalf("create tsvector table: results=%v err=%v", results, err)
			}

			insert := func(route string, result *pgconn.Result) {
				t.Helper()
				if result.Err != nil || result.CommandTag.String() != "INSERT 0 1" {
					t.Fatalf("%s: tag=%q err=%v, want INSERT 0 1", route, result.CommandTag, result.Err)
				}
			}
			checkText := func(route string, result *pgconn.Result) {
				t.Helper()
				if result.Err != nil || len(result.Rows) != 1 || len(result.Rows[0]) != 1 ||
					string(result.Rows[0][0]) != ftsTsvectorBinaryText {
					t.Fatalf("%s: result=%+v, want one row %q", route, result, ftsTsvectorBinaryText)
				}
			}
			selectText := func(route, id string) {
				t.Helper()
				checkText(route, conn.ExecParams(f.Ctx,
					`SELECT v::text FROM public.fts_tsvector_binary WHERE id = $1`,
					[][]byte{[]byte(id)}, []uint32{23}, nil, nil).Read())
			}

			// Binary Bind: parameter OID 3614, format 1.
			insert("binary ExecParams INSERT", conn.ExecParams(f.Ctx,
				`INSERT INTO public.fts_tsvector_binary (id, v) VALUES (1, $1)`,
				[][]byte{payload}, []uint32{3614}, []int16{1}, nil).Read())
			selectText("binary input", "1")

			// Text Bind with the same explicit OID still parses the text format.
			checkText("text-format bind", conn.ExecParams(f.Ctx, `SELECT $1::tsvector::text`,
				[][]byte{[]byte(ftsTsvectorBinaryText)}, []uint32{3614}, []int16{0}, nil).Read())

			const insertName, selectName = "fts_tsvector_binary_insert", "fts_tsvector_binary_select"
			insertDesc, err := conn.Prepare(f.Ctx, insertName,
				`INSERT INTO public.fts_tsvector_binary (id, v) VALUES ($1, $2)`, nil)
			if err != nil || len(insertDesc.ParamOIDs) != 2 ||
				insertDesc.ParamOIDs[0] != 23 || insertDesc.ParamOIDs[1] != 3614 {
				t.Fatalf("prepare insert: desc=%+v err=%v", insertDesc, err)
			}
			selectDesc, err := conn.Prepare(f.Ctx, selectName,
				`SELECT v FROM public.fts_tsvector_binary WHERE id = $1`, nil)
			if err != nil || len(selectDesc.ParamOIDs) != 1 || selectDesc.ParamOIDs[0] != 23 {
				t.Fatalf("prepare select: desc=%+v err=%v", selectDesc, err)
			}

			for _, id := range []string{"2", "3"} {
				insert("prepared binary INSERT id "+id, conn.ExecPrepared(f.Ctx, insertName,
					[][]byte{[]byte(id), payload}, []int16{0, 1}, nil).Read())
			}
			for _, id := range []string{"1", "2", "3"} {
				selectText("prepared text select id "+id, id)
			}

			// Binary send: the prepared SELECT with format 1 returns the repro bytes.
			for _, id := range []string{"2", "3"} {
				result := conn.ExecPrepared(f.Ctx, selectName,
					[][]byte{[]byte(id)}, nil, []int16{1}).Read()
				if result.Err != nil || len(result.Rows) != 1 || len(result.Rows[0]) != 1 ||
					!bytes.Equal(result.Rows[0][0], payload) {
					t.Fatalf("binary select id %s: result=%+v, want one field %x", id, result, payload)
				}
				if fields := result.FieldDescriptions; len(fields) != 1 ||
					fields[0].DataTypeOID != 3614 || fields[0].Format != 1 {
					t.Fatalf("binary select id %s fields=%+v, want one tsvector field in binary format", id, fields)
				}
			}

			for _, tc := range []struct {
				route, code, message string
				value                []byte
			}{
				{"trailing byte", "22P03", "incorrect binary data format in bind parameter 1", trailing},
				{"truncated count", "08P01", "insufficient data left in message", truncatedCount},
			} {
				result := conn.ExecParams(f.Ctx,
					`INSERT INTO public.fts_tsvector_binary (id, v) VALUES (4, $1)`,
					[][]byte{tc.value}, []uint32{3614}, []int16{1}, nil).Read()
				if got := fixture.ExtractDiagnostic(t, result.Err); got.Code != tc.code || got.Message != tc.message {
					t.Fatalf("%s: diagnostic=%+v, want code %q and message %q", tc.route, got, tc.code, tc.message)
				}
			}
		})
	}
}
