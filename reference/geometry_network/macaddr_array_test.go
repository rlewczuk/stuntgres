package reference_test

import (
	"bytes"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	macaddrArrayDDL   = `CREATE TABLE public.mac_array_values (id integer NOT NULL, addresses macaddr[])`
	macaddrArrayEmpty = `SELECT addresses FROM public.mac_array_values LIMIT 0`
	macaddrArrayRead  = `SELECT id, addresses FROM public.mac_array_values ORDER BY id`
)

func TestReferenceMACADDRArrayStorage(t *testing.T) {
	macaddrScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		run(fixture.Exec(macaddrArrayDDL, 0))
		catalog := fixture.Select(`SELECT a.attname::text AS col, a.attnum, a.attlen, a.atttypmod,
       t.typname::text AS array_name, t.oid::bigint AS array_oid,
       t.typelem::bigint AS element_oid, e.typarray::bigint AS companion_oid
FROM pg_catalog.pg_attribute AS a
JOIN pg_catalog.pg_type AS t ON t.oid = a.atttypid
JOIN pg_catalog.pg_type AS e ON e.oid = t.typelem
WHERE a.attrelid = 'public.mac_array_values'::regclass::oid AND a.attname = 'addresses' AND NOT a.attisdropped`,
			[]string{"col", "attnum", "attlen", "atttypmod", "array_name", "array_oid", "element_oid", "companion_oid"},
			[]string{"TEXT", "INT2", "INT2", "INT4", "TEXT", "INT8", "INT8", "INT8"},
			[][]any{{"addresses", int64(2), int64(-1), int64(-1), "_macaddr", int64(1040), int64(829), int64(1040)}})
		run(catalog)
		empty := fixture.ArrayReferenceSelect(macaddrArrayEmpty, []string{"addresses"}, []string{"_MACADDR"}, []string{"_MACADDR"}, nil, b.PG)
		run(empty)
		run(fixture.Prepared(empty))

		run(fixture.Exec(`INSERT INTO public.mac_array_values VALUES
(1, '{0800.2b01.0203,NULL,AA-BB-CC-DD-EE-FF}'), (2, '{}'), (3, NULL)`, 3))
		run(fixture.Prepared(fixture.Exec(`INSERT INTO public.mac_array_values VALUES (4, $1), (5, $2), (6, $3)`, 3,
			"{08002B010203,NULL,AA:BB:CC:DD:EE:FF}", "{}", nil)))
		run(fixture.Exec(`INSERT INTO public.mac_array_values VALUES (7, $1)`, 1, "{FF:FF:FF:FF:FF:FF}"))

		duplicate := fixture.ImplicitError(`CREATE TABLE public.mac_array_rejected (addresses macaddr[], addresses macaddr[])`,
			fixture.Diagnostic{Code: "42701", Message: `column "addresses" specified more than once`})
		missing := fixture.Select(`SELECT to_regclass('public.mac_array_rejected') IS NULL AS no_table,
       to_regtype('public.mac_array_rejected') IS NULL AS no_row_type,
       to_regtype('public._mac_array_rejected') IS NULL AS no_array_type`,
			[]string{"no_table", "no_row_type", "no_array_type"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true}})
		violation := fixture.Diagnostic{
			Code: "23502", Message: `null value in column "id" of relation "mac_array_values" violates not-null constraint`,
			Detail: "Failing row contains (null, {}).", Schema: "public", Table: "mac_array_values", Column: "id",
		}
		stored := fixture.ArrayReferenceSelect(macaddrArrayRead, []string{"id", "addresses"}, []string{"INT4", "_MACADDR"},
			[]string{"INT4", "_MACADDR"}, [][]any{
				{int64(1), "{08:00:2b:01:02:03,NULL,aa:bb:cc:dd:ee:ff}"}, {int64(2), "{}"}, {int64(3), nil},
				{int64(4), "{08:00:2b:01:02:03,NULL,aa:bb:cc:dd:ee:ff}"}, {int64(5), "{}"}, {int64(6), nil},
				{int64(7), "{ff:ff:ff:ff:ff:ff}"},
			}, b.PG)
		for _, prepared := range []bool{false, true} {
			duplicate.Prepared = prepared
			run(duplicate)
			run(missing)
			rejected := fixture.ImplicitError(`INSERT INTO public.mac_array_values VALUES (8, '{}'), (NULL, '{}')`, violation)
			rejected.Prepared = prepared
			run(rejected)
			stored.Prepared = prepared
			run(stored)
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
			fixture.RunStep(t, p.Ctx, read, recorder, catalog)
			fixture.RunStep(t, p.Ctx, read, recorder, stored)
		}
	})
}

func TestReferenceMACADDRArrayExpressions(t *testing.T) {
	macaddrScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, s := range []fixture.Step{
			fixture.Select(`SELECT ARRAY[MACADDR '08:00:2b:01:02:03'] AS v`, []string{"v"}, []string{"_MACADDR"}, [][]any{{"{08:00:2b:01:02:03}"}}),
			fixture.Select(`SELECT '{}'::macaddr[] AS v`, []string{"v"}, []string{"_MACADDR"}, [][]any{{"{}"}}),
		} {
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Prepared(s))
		}
	})
}

func TestReferenceMACADDRArrayDomainBoundary(t *testing.T) {
	macaddrScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, tc := range []struct {
			ddl, name string
			want      fixture.Diagnostic
		}{
			{`CREATE DOMAIN mac_list AS macaddr[]`, "mac_list",
				fixture.Diagnostic{Code: "0A000", Message: "unsupported column type", Position: "27"}},
			{`CREATE DOMAIN mac_alias AS _macaddr`, "mac_alias",
				fixture.Diagnostic{Code: "42804", Message: `"_macaddr" is not a valid base type for a domain`, Position: "28"}},
		} {
			step := fixture.Exec(tc.ddl, 0)
			if !b.PG {
				step = fixture.ImplicitError(tc.ddl, tc.want)
			}
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select(
				`SELECT to_regtype($1) IS NOT NULL AS base, to_regtype($2) IS NOT NULL AS companion`,
				[]string{"base", "companion"}, []string{"BOOL", "BOOL"}, [][]any{{b.PG, b.PG}}, tc.name, "_"+tc.name))
		}
	})
}
