package reference_test

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	geometryArraysDDL = `CREATE TABLE public.geom_arrays_values (
    id integer NOT NULL, points point[], boxes box[], circles circle[], lines line[],
    segments lseg[], paths path[], polygons polygon[]
)`
	geometryArrayColumns = `points, boxes, circles, lines, segments, paths, polygons`
)

var geometryArrayTypes = [...]struct {
	column, scalar      string
	arrayOID, scalarOID uint32
	delimiter           string
}{
	{"points", "point", 1017, 600, ","},
	{"boxes", "box", 1020, 603, ";"},
	{"circles", "circle", 719, 718, ","},
	{"lines", "line", 629, 628, ","},
	{"segments", "lseg", 1018, 601, ","},
	{"paths", "path", 1019, 602, ","},
	{"polygons", "polygon", 1027, 604, ","},
}

func TestReferenceGeometryCompanionArrays(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
			}
			run(fixture.Exec(geometryArraysDDL, 0))
			for _, s := range geometryArrayCatalogSteps() {
				run(s)
			}

			run(fixture.Exec(`INSERT INTO public.geom_arrays_values VALUES
(1, '{"(1,2)",NULL,"(3,4)"}'::point[], '{(1,4),(3,2);NULL;(5,6),(7,8)}'::box[],
    '{"<(1,2),3>",NULL}'::circle[], '{"{ 2 , 4 , 6 }",NULL}'::line[],
    '{"[(3,2),(1,4)]",NULL}'::lseg[], '{"[(1,2),(3,4)]",NULL,"((9,8),(3,4),(1,2))"}'::path[],
    '{"((0,0),(4,0),(0,4))",NULL}'::polygon[]),
(2, '{}', '{}', '{}', '{}', '{}', '{}', '{}'),
(3, NULL, NULL, NULL, NULL, NULL, NULL, NULL)`, 3))
			run(fixture.Prepared(fixture.Exec(`INSERT INTO public.geom_arrays_values VALUES
(4, $1, $2, $3, $4, $5, $6, $7),
(5, $8, $9, $10, $11, $12, $13, $14),
(6, $15, $16, $17, $18, $19, $20, $21)`, 3,
				`{"(7,8)",NULL}`, `{(0,0),(2,2);NULL;(8,9),(6,7)}`, `{"<(5,6),2>",NULL}`,
				`{"{1,-2,3}",NULL}`, `{"[(5,6),(7,8)]",NULL}`, `{"((1,2),(3,4),(9,8))",NULL}`, `{"((10,10),(13,10),(10,13))",NULL}`,
				"{}", "{}", "{}", "{}", "{}", "{}", "{}",
				nil, nil, nil, nil, nil, nil, nil)))
			stored := geometryArrayStoredStep(b.PG)
			run(stored)
			run(fixture.Prepared(stored))

			run(fixture.Exec(`CREATE TABLE public.geom_arrays_required (p point[] NOT NULL)`, 0))
			duplicate := fixture.ImplicitError(`CREATE TABLE public.geom_arrays_rejected (p point[], p point[])`,
				fixture.Diagnostic{Code: "42701", Message: `column "p" specified more than once`})
			required := fixture.ImplicitError(`INSERT INTO public.geom_arrays_required VALUES ('{"(1,2)",NULL}'::point[]), (NULL)`,
				fixture.Diagnostic{Code: "23502", Message: `null value in column "p" of relation "geom_arrays_required" violates not-null constraint`,
					Detail: "Failing row contains (null).", Schema: "public", Table: "geom_arrays_required", Column: "p"})
			for _, prepared := range []bool{false, true} {
				duplicate.Prepared = prepared
				run(duplicate)
				run(geometryArrayMissingTable("geom_arrays_rejected"))
				required.Prepared = prepared
				run(required)
				run(fixture.ArrayReferenceSelect(`SELECT p FROM public.geom_arrays_required`,
					[]string{"p"}, []string{"_POINT"}, []string{"_POINT"}, nil, b.PG))
			}

			if !b.PG {
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				driver := &stuntgres.Driver{}
				connector, err := driver.OpenConnector(t.Name())
				if err != nil {
					t.Fatal(err)
				}
				target := sql.OpenDB(connector)
				defer target.Close()
				if err := stuntgres.Restore(p.Ctx, target, &dump); err != nil {
					t.Fatal(err)
				}
				read, recorder := fixture.RecordedNativePool(t, connector)
				for _, s := range geometryArrayCatalogSteps() {
					fixture.RunStep(t, p.Ctx, read, recorder, s)
				}
				fixture.RunStep(t, p.Ctx, read, recorder, stored)
				fixture.RunStep(t, p.Ctx, read, recorder, fixture.Prepared(stored))
			}
		})
	}
}

func TestReferenceGeometryCompanionArraysSignedReplay(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			const (
				signedPoint   = `{"(-NaN,1)","(-0,2)",NULL}`
				boxes         = `{(NaN,2),(1,1);(3,4),(0,0);NULL}`
				signedCircle  = `{"<(-NaN,1),2>","<(1,2),0>",NULL}`
				lines         = `{"{NaN,1,0}","{1,0,4}",NULL}`
				signedLseg    = `{"[(-NaN,1),(2,3)]","[(0,0),(3,4)]",NULL}`
				signedPath    = `[2:3]={"[(-NaN,1)]",NULL}`
				signedPolygon = `{"((0,-NaN))",NULL}`
			)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			run(fixture.Exec(`CREATE TABLE public.geom_arrays_signed (
    id integer NOT NULL, points point[], boxes box[], circles circle[], lines line[],
    segments lseg[], paths path[], polygons polygon[]
)`, 0))
			input := [...]string{signedPoint, boxes, signedCircle, lines, signedLseg, signedPath, signedPolygon}
			var names, types, literals []string
			for i, typ := range geometryArrayTypes {
				names = append(names, typ.column)
				types = append(types, "_"+strings.ToUpper(typ.scalar))
				literals = append(literals, fixture.ArrayReferenceQuote(input[i])+`::`+typ.scalar+`[]`)
			}
			run(fixture.Exec(`INSERT INTO public.geom_arrays_signed VALUES
    (1, `+strings.Join(literals, ", ")+`), (2, '{}', '{}', '{}', '{}', '{}', '{}', '{}')`, 2))
			display := fixture.ArrayReferenceSelect(`SELECT `+geometryArrayColumns+` FROM public.geom_arrays_signed ORDER BY id`,
				names, types, types, [][]any{
					{`{"(NaN,1)","(-0,2)",NULL}`, boxes, `{"<(NaN,1),2>","<(1,2),0>",NULL}`, lines,
						`{"[(NaN,1),(2,3)]","[(0,0),(3,4)]",NULL}`, `[2:3]={"[(NaN,1)]",NULL}`, `{"((0,NaN))",NULL}`},
					{"{}", "{}", "{}", "{}", "{}", "{}", "{}"},
				}, b.PG)
			run(display)
			run(fixture.Prepared(display))
			if b.PG {
				return
			}

			// Display hides the sign; the actual SQL literals in Dump must retain it.
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			for _, signed := range []string{signedPoint, signedCircle, signedLseg, signedPath, signedPolygon} {
				if !bytes.Contains(dump.Bytes(), []byte(fixture.ArrayReferenceQuote(signed))) {
					t.Fatalf("dump lacks signed array literal %q:\n%s", signed, dump.Bytes())
				}
			}
			driver := &stuntgres.Driver{}
			connector, err := driver.OpenConnector(t.Name())
			if err != nil {
				t.Fatal(err)
			}
			target := sql.OpenDB(connector)
			defer target.Close()
			if err := stuntgres.Restore(p.Ctx, target, bytes.NewReader(dump.Bytes())); err != nil {
				t.Fatal(err)
			}
			read, recorder := fixture.RecordedNativePool(t, connector)
			fixture.RunStep(t, p.Ctx, read, recorder, display)
			fixture.RunStep(t, p.Ctx, read, recorder, fixture.Prepared(display))
			var redump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, target, &redump); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(dump.Bytes(), redump.Bytes()) {
				t.Fatalf("signed array replay changed SQL\nbefore:\n%s\nafter:\n%s", dump.Bytes(), redump.Bytes())
			}
		})
	}
}

func geometryArrayCatalogSteps() []fixture.Step {
	attributes := [][]any{{"id", int64(1), int64(23), int64(-1), true}}
	var arrays, scalars [][]any
	var arrayNames, scalarNames []string
	for i, typ := range geometryArrayTypes {
		array := "_" + typ.scalar
		attributes = append(attributes, []any{typ.column, int64(i + 2), int64(typ.arrayOID), int64(-1), false})
		arrays = append(arrays, []any{array, int64(typ.arrayOID), int64(typ.scalarOID), typ.delimiter})
		scalars = append(scalars, []any{typ.scalar, int64(typ.scalarOID), int64(typ.arrayOID)})
		arrayNames = append(arrayNames, fixture.ArrayReferenceQuote(array))
		scalarNames = append(scalarNames, fixture.ArrayReferenceQuote(typ.scalar))
	}
	columns := fixture.Select(`SELECT attname::text AS col, attnum, atttypid::bigint AS type_oid, atttypmod, attnotnull
FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.geom_arrays_values'::regclass::oid AND attnum > 0 AND NOT attisdropped
ORDER BY attnum`,
		[]string{"col", "attnum", "type_oid", "atttypmod", "attnotnull"}, []string{"TEXT", "INT2", "INT8", "INT4", "BOOL"}, attributes)
	arrayTypes := fixture.Select(`SELECT typname::text AS name, oid::bigint AS type_oid, typelem::bigint AS element_oid, typdelim::text AS delimiter
FROM pg_catalog.pg_type WHERE typnamespace = 'pg_catalog'::regnamespace::oid AND typname IN (`+strings.Join(arrayNames, ", ")+`)`,
		[]string{"name", "type_oid", "element_oid", "delimiter"}, []string{"TEXT", "INT8", "INT8", "TEXT"}, arrays)
	arrayTypes.Bag = true
	scalarTypes := fixture.Select(`SELECT typname::text AS name, oid::bigint AS type_oid, typarray::bigint AS companion_oid
FROM pg_catalog.pg_type WHERE typnamespace = 'pg_catalog'::regnamespace::oid AND typname IN (`+strings.Join(scalarNames, ", ")+`)`,
		[]string{"name", "type_oid", "companion_oid"}, []string{"TEXT", "INT8", "INT8"}, scalars)
	scalarTypes.Bag = true
	return []fixture.Step{columns, arrayTypes, scalarTypes}
}

func geometryArrayStoredStep(pg bool) fixture.Step {
	names, types := []string{"id"}, []string{"INT4"}
	for _, typ := range geometryArrayTypes {
		names = append(names, typ.column)
		types = append(types, "_"+strings.ToUpper(typ.scalar))
	}
	return fixture.ArrayReferenceSelect(`SELECT id, `+geometryArrayColumns+` FROM public.geom_arrays_values ORDER BY id`, names, types, types, [][]any{
		{int64(1), `{"(1,2)",NULL,"(3,4)"}`, `{(3,4),(1,2);NULL;(7,8),(5,6)}`,
			`{"<(1,2),3>",NULL}`, `{"{2,4,6}",NULL}`, `{"[(3,2),(1,4)]",NULL}`,
			`{"[(1,2),(3,4)]",NULL,"((9,8),(3,4),(1,2))"}`, `{"((0,0),(4,0),(0,4))",NULL}`},
		{int64(2), "{}", "{}", "{}", "{}", "{}", "{}", "{}"},
		{int64(3), nil, nil, nil, nil, nil, nil, nil},
		{int64(4), `{"(7,8)",NULL}`, `{(2,2),(0,0);NULL;(8,9),(6,7)}`,
			`{"<(5,6),2>",NULL}`, `{"{1,-2,3}",NULL}`, `{"[(5,6),(7,8)]",NULL}`,
			`{"((1,2),(3,4),(9,8))",NULL}`, `{"((10,10),(13,10),(10,13))",NULL}`},
		{int64(5), "{}", "{}", "{}", "{}", "{}", "{}", "{}"},
		{int64(6), nil, nil, nil, nil, nil, nil, nil},
	}, pg)
}

func geometryArrayMissingTable(name string) fixture.Step {
	return fixture.Select(`SELECT to_regclass($1) IS NULL AS no_table,
       to_regtype($1) IS NULL AS no_row_type, to_regtype($2) IS NULL AS no_array_type`,
		[]string{"no_table", "no_row_type", "no_array_type"}, []string{"BOOL", "BOOL", "BOOL"},
		[][]any{{true, true, true}}, "public."+name, "public._"+name)
}
