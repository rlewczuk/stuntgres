package reference_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"stuntgres/reference/fixture"
)

// geometryBinaryCase pins one repro value of each geometric type: its pgx
// binding, the PostgreSQL 18.6 *_recv and *_send payloads, and the text form of
// the scalar and of its array.
type geometryBinaryCase struct {
	column, typname string
	value, array    any
	text, arrayText string
	recv, send      []byte
}

func geometryBinaryFloats(values ...float64) []byte {
	out := make([]byte, 0, 8*len(values))
	for _, n := range values {
		out = binary.BigEndian.AppendUint64(out, math.Float64bits(n))
	}
	return out
}

func geometryBinaryInt32(n int32) []byte { return binary.BigEndian.AppendUint32(nil, uint32(n)) }

func geometryBinaryPath(closed byte, points ...float64) []byte {
	out := append([]byte{closed}, geometryBinaryInt32(int32(len(points)/2))...)
	return append(out, geometryBinaryFloats(points...)...)
}

// The repro's values: pgtype.Point(1,2), Line(1,-1,0), Lseg((1,2),(3,4)),
// Box((1,2),(3,4)), closed Path((1,2),(3,4)), Polygon((1,2),(3,4),(5,1)) and
// Circle((1,2),3). BOX input is (1,2),(3,4); its receive reorders the corners.
func geometryBinaryCases() []geometryBinaryCase {
	v := func(x, y float64) pgtype.Vec2 { return pgtype.Vec2{X: x, Y: y} }
	point := geometryBinaryFloats(1, 2)
	line := geometryBinaryFloats(1, -1, 0)
	lseg := geometryBinaryFloats(1, 2, 3, 4)
	box := geometryBinaryFloats(1, 2, 3, 4)
	path := geometryBinaryPath(1, 1, 2, 3, 4)
	polygon := append(geometryBinaryInt32(3), geometryBinaryFloats(1, 2, 3, 4, 5, 1)...)
	return []geometryBinaryCase{
		{"pt", "point", pgtype.Point{P: v(1, 2), Valid: true}, []pgtype.Point{{P: v(1, 2), Valid: true}}, "(1,2)", `{"(1,2)"}`, point, point},
		{"ln", "line", pgtype.Line{A: 1, B: -1, C: 0, Valid: true}, []pgtype.Line{{A: 1, B: -1, C: 0, Valid: true}}, "{1,-1,0}", `{"{1,-1,0}"}`, line, line},
		{"ls", "lseg", pgtype.Lseg{P: [2]pgtype.Vec2{v(1, 2), v(3, 4)}, Valid: true}, []pgtype.Lseg{{P: [2]pgtype.Vec2{v(1, 2), v(3, 4)}, Valid: true}}, "[(1,2),(3,4)]", `{"[(1,2),(3,4)]"}`, lseg, lseg},
		{"bx", "box", pgtype.Box{P: [2]pgtype.Vec2{v(1, 2), v(3, 4)}, Valid: true}, []pgtype.Box{{P: [2]pgtype.Vec2{v(1, 2), v(3, 4)}, Valid: true}}, "(3,4),(1,2)", `{(3,4),(1,2)}`, box, geometryBinaryFloats(3, 4, 1, 2)},
		{"pa", "path", pgtype.Path{P: []pgtype.Vec2{v(1, 2), v(3, 4)}, Closed: true, Valid: true}, []pgtype.Path{{P: []pgtype.Vec2{v(1, 2), v(3, 4)}, Closed: true, Valid: true}}, "((1,2),(3,4))", `{"((1,2),(3,4))"}`, path, path},
		{"poly", "polygon", pgtype.Polygon{P: []pgtype.Vec2{v(1, 2), v(3, 4), v(5, 1)}, Valid: true}, []pgtype.Polygon{{P: []pgtype.Vec2{v(1, 2), v(3, 4), v(5, 1)}, Valid: true}}, "((1,2),(3,4),(5,1))", `{"((1,2),(3,4),(5,1))"}`, polygon, polygon},
		{"ci", "circle", pgtype.Circle{P: v(1, 2), R: 3, Valid: true}, []pgtype.Circle{{P: v(1, 2), R: 3, Valid: true}}, "<(1,2),3>", `{"<(1,2),3>"}`, geometryBinaryFloats(1, 2, 3), geometryBinaryFloats(1, 2, 3)},
	}
}

func TestReferenceGeometryBinary(t *testing.T) {
	f := fixture.NewServerFixture(t)
	cases := geometryBinaryCases()
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			t.Run("pgx", func(t *testing.T) { geometryBinaryPGX(t, f, b, cases) })
			t.Run("wire", func(t *testing.T) { geometryBinaryWire(t, f, b, cases) })
		})
	}
}

// geometryBinaryPGX binds the repro values the way pgx v5 does: each geometric
// codec prefers binary format, for scalars and for array elements alike.
func geometryBinaryPGX(t *testing.T, f *fixture.ServerFixture, b fixture.Backend, cases []geometryBinaryCase) {
	t.Helper()
	conn, err := pgx.Connect(f.Ctx, f.DSNFor(b))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := conn.Close(ctx); err != nil {
			t.Errorf("close pgx connection: %v", err)
		}
	}()
	if _, err := conn.Exec(f.Ctx, `CREATE TABLE public.geom_binary_io (id integer PRIMARY KEY,
		pt point, ln line, ls lseg, bx box, pa path, poly polygon, ci circle)`); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		if _, err := conn.Exec(f.Ctx, `INSERT INTO public.geom_binary_io (id, `+c.column+`) VALUES ($1, $2)`, i+1, c.value); err != nil {
			t.Fatalf("%s binary parameter: %v", c.column, err)
		}
		var text string
		if err := conn.QueryRow(f.Ctx, `SELECT `+c.column+`::text FROM public.geom_binary_io WHERE id = $1`, i+1).Scan(&text); err != nil {
			t.Fatalf("%s binary parameter select: %v", c.column, err)
		}
		if text != c.text {
			t.Fatalf("%s binary parameter text %q, want %q", c.column, text, c.text)
		}
		var arrayText string
		if err := conn.QueryRow(f.Ctx, `SELECT $1::`+c.typname+`[]::text`, c.array).Scan(&arrayText); err != nil {
			t.Fatalf("%s binary array parameter: %v", c.column, err)
		}
		if arrayText != c.arrayText {
			t.Fatalf("%s binary array parameter text %q, want %q", c.column, arrayText, c.arrayText)
		}
	}
}

// geometryBinaryWire binds and returns exact wire payloads, so receive and send
// bytes, field metadata and malformed-input diagnostics are the pinned values.
func geometryBinaryWire(t *testing.T, f *fixture.ServerFixture, b fixture.Backend, cases []geometryBinaryCase) {
	t.Helper()
	conn, err := pgconn.Connect(f.Ctx, f.DSNFor(b))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(f.Ctx); err != nil {
			t.Errorf("close wire connection: %v", err)
		}
	}()
	oid := func(typname string) uint32 {
		t.Helper()
		result := conn.ExecParams(f.Ctx, `SELECT oid::bigint FROM pg_catalog.pg_type
WHERE typnamespace = 'pg_catalog'::regnamespace AND typname = $1`,
			[][]byte{[]byte(typname)}, []uint32{25}, nil, nil).Read()
		if result.Err != nil || len(result.Rows) != 1 || len(result.Rows[0]) != 1 {
			t.Fatalf("%s oid: result=%+v err=%v", typname, result, result.Err)
		}
		var n uint64
		if n, err = strconv.ParseUint(string(result.Rows[0][0]), 10, 32); err != nil || n == 0 {
			t.Fatalf("%s oid %q: %v", typname, result.Rows[0][0], err)
		}
		return uint32(n)
	}
	bind := func(c geometryBinaryCase, payload []byte) *pgconn.Result {
		return conn.ExecParams(f.Ctx, `SELECT $1::`+c.typname,
			[][]byte{payload}, []uint32{oid(c.typname)}, []int16{1}, []int16{1}).Read()
	}
	// CIRCLE already had a receive/send codec before this Issue; its wire form is
	// pinned by TestReferenceCircleBinary, so only the six new ones round trip.
	for _, c := range cases[:len(cases)-1] {
		result := bind(c, c.recv)
		if result.Err != nil || len(result.Rows) != 1 || len(result.Rows[0]) != 1 || !bytes.Equal(result.Rows[0][0], c.send) {
			t.Fatalf("%s round trip: result=%+v err=%v, want %x", c.typname, result, result.Err, c.send)
		}
		if fields := result.FieldDescriptions; len(fields) != 1 || fields[0].DataTypeOID != oid(c.typname) || fields[0].Format != 1 {
			t.Fatalf("%s round trip fields=%+v, want one binary field", c.typname, fields)
		}
	}
	for _, tc := range []struct {
		route, code, message string
		c                    geometryBinaryCase
		payload              []byte
	}{
		{"truncated point", "08P01", "insufficient data left in message", cases[0], cases[0].recv[:len(cases[0].recv)-1]},
		{"truncated line", "08P01", "insufficient data left in message", cases[1], cases[1].recv[:len(cases[1].recv)-1]},
		{"truncated lseg", "08P01", "insufficient data left in message", cases[2], cases[2].recv[:len(cases[2].recv)-1]},
		{"truncated box", "08P01", "insufficient data left in message", cases[3], cases[3].recv[:len(cases[3].recv)-1]},
		{"truncated path", "08P01", "insufficient data left in message", cases[4], cases[4].recv[:len(cases[4].recv)-1]},
		{"truncated polygon", "08P01", "insufficient data left in message", cases[5], cases[5].recv[:len(cases[5].recv)-1]},
		{"empty path", "08P01", "no data left in message", cases[4], []byte{}},
		{"path without count", "08P01", "insufficient data left in message", cases[4], []byte{1}},
		{"path count zero", "22P03", `invalid number of points in external "path" value`, cases[4], geometryBinaryPath(1)},
		{"polygon count zero", "22P03", `invalid number of points in external "polygon" value`, cases[5], geometryBinaryInt32(0)},
		{"line A and B zero", "22P03", "invalid line specification: A and B cannot both be zero", cases[1], geometryBinaryFloats(0, 0, 1)},
		{"trailing byte", "22P03", "incorrect binary data format in bind parameter 1", cases[0], append(append([]byte(nil), cases[0].recv...), 0)},
	} {
		result := bind(tc.c, tc.payload)
		got := fixture.ExtractDiagnostic(t, result.Err)
		if got.Code != tc.code || got.Message != tc.message {
			t.Fatalf("%s: diagnostic=%+v, want code %q and message %q", tc.route, got, tc.code, tc.message)
		}
	}
}
