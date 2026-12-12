package reference_test

import (
	"context"
	"database/sql"
	"reflect"
	"regexp"
	"slices"
	"stuntgres/reference/fixture"
	"testing"
)

func driverCatalogSubset(t *testing.T, ctx context.Context, b fixture.Backend, query string, prepared bool, wantCols, wantTypes []string, requiredByOID map[int64][]any, forbiddenOIDs []int64) {
	t.Helper()
	ctx = context.WithValue(ctx, fixture.RecorderKey{}, b.Recorder)
	var (
		rows *sql.Rows
		err  error
	)
	if prepared {
		stmt, prepErr := b.DB.PrepareContext(ctx, query)
		if prepErr != nil {
			t.Fatal(prepErr)
		}
		defer stmt.Close()
		rows, err = stmt.QueryContext(ctx)
	} else {
		rows, err = b.DB.QueryContext(ctx, query)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cols, wantCols) || len(types) != len(wantTypes) {
		t.Fatalf("schema got cols=%v types=%d want cols=%v types=%d", cols, len(types), wantCols, len(wantTypes))
	}
	for i, typ := range types {
		if typ.DatabaseTypeName() != wantTypes[i] {
			t.Fatalf("col %d type got %s want %s", i, typ.DatabaseTypeName(), wantTypes[i])
		}
		if wantTypes[i] == "OID" {
			scan := reflect.TypeFor[int64]()
			if b.PG {
				scan = reflect.TypeFor[any]()
			}
			if typ.ScanType() != scan {
				t.Fatalf("col %d OID scan got %v want %v", i, typ.ScanType(), scan)
			}
			if _, ok := typ.Length(); ok {
				t.Fatalf("col %d OID unexpected length", i)
			}
			if _, _, ok := typ.DecimalSize(); ok {
				t.Fatalf("col %d OID unexpected precision", i)
			}
		}
	}

	forbidden := make(map[int64]struct{}, len(forbiddenOIDs))
	for _, oid := range forbiddenOIDs {
		forbidden[oid] = struct{}{}
	}
	seen := make(map[int64][]any, len(requiredByOID))
	for rows.Next() {
		row, dest := make([]any, len(wantCols)), make([]any, len(wantCols))
		for i := range dest {
			dest[i] = &row[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		for i := range row {
			row[i] = fixture.OidReferenceValue(t, b.PG, wantTypes[i], row[i])
		}
		oid, ok := row[0].(int64)
		if !ok {
			t.Fatalf("row OID %T %#v", row[0], row[0])
		}
		if _, banned := forbidden[oid]; banned {
			t.Fatalf("unexpected forbidden OID %d: %#v", oid, row)
		}
		if _, wanted := requiredByOID[oid]; wanted {
			if _, dup := seen[oid]; dup {
				t.Fatalf("duplicate OID %d", oid)
			}
			seen[oid] = row
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for oid, want := range requiredByOID {
		got, ok := seen[oid]
		if !ok {
			t.Fatalf("missing required OID %d", oid)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("OID %d got %#v want %#v", oid, got, want)
		}
	}
}

// Source: psycopg/psycopg, psycopg/psycopg/_typeinfo.py (TypeInfo._get_info_query), tag 3.3.9.
func TestReferenceDriverPsycopgTypeLookup(t *testing.T) {
	const q = "SELECT typname AS name, oid, typarray AS array_oid, oid::regtype::text AS regtype, typdelim AS delimiter FROM pg_type t WHERE t.oid = to_regtype($1) ORDER BY t.oid"
	cols := []string{"name", "oid", "array_oid", "regtype", "delimiter"}
	types := []string{"NAME", "OID", "OID", "TEXT", "CHAR"}
	cases := []struct {
		arg  string
		want [][]any
	}{
		{"int4", [][]any{{"int4", int64(23), int64(1007), "integer", ","}}},
		{"text", [][]any{{"text", int64(25), int64(1009), "text", ","}}},
		{"timestamptz", [][]any{{"timestamptz", int64(1184), int64(1185), "timestamp with time zone", ","}}},
		{"numeric", [][]any{{"numeric", int64(1700), int64(1231), "numeric", ","}}},
		{"int4range", [][]any{{"int4range", int64(3904), int64(3905), "int4range", ","}}},
		{"hstore", [][]any{}},
	}
	pgTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, tc := range cases {
			s := fixture.Select(q, cols, types, tc.want, tc.arg)
			fixture.OidReferenceRows(t, p.Ctx, b, b.DB, s)
			fixture.OidReferenceRows(t, p.Ctx, b, b.DB, fixture.Prepared(s))
		}
	})
}

// Source: ged/ruby-pg, lib/pg/basic_type_registry.rb, tag v1.6.3.
func TestReferenceDriverRubyPGTypeRegistry(t *testing.T) {
	const q = "SELECT t.oid, t.typname, t.typelem, t.typdelim, ti.proname AS typinput FROM pg_type as t JOIN pg_proc as ti ON ti.oid = t.typinput"
	cols := []string{"oid", "typname", "typelem", "typdelim", "typinput"}
	types := []string{"OID", "NAME", "OID", "CHAR", "NAME"}
	required := map[int64][]any{
		16:   {int64(16), "bool", int64(0), ",", "boolin"},
		23:   {int64(23), "int4", int64(0), ",", "int4in"},
		25:   {int64(25), "text", int64(0), ",", "textin"},
		1007: {int64(1007), "_int4", int64(23), ",", "array_in"},
		1184: {int64(1184), "timestamptz", int64(0), ",", "timestamptz_in"},
		1700: {int64(1700), "numeric", int64(0), ",", "numeric_in"},
		3904: {int64(3904), "int4range", int64(0), ",", "range_in"},
	}
	pgTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, prepared := range []bool{false, true} {
			driverCatalogSubset(t, p.Ctx, b, q, prepared, cols, types, required, nil)
		}
	})
}

// Source: rails/rails, activerecord/lib/active_record/connection_adapters/postgresql_adapter.rb (load_types_queries), tag v8.1.4.1.
func TestReferenceDriverActiveRecordAdditionalTypes(t *testing.T) {
	cols := []string{"oid", "typname", "typelem", "typdelim", "typinput", "rngsubtype", "typtype", "typbasetype"}
	types := []string{"OID", "NAME", "OID", "CHAR", "REGPROC", "OID", "CHAR", "OID"}
	pgTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		t.Run("bulk-filter", func(t *testing.T) {
			const q = "SELECT t.oid, t.typname, t.typelem, t.typdelim, t.typinput, r.rngsubtype, t.typtype, t.typbasetype FROM pg_type AS t LEFT JOIN pg_range AS r ON oid = rngtypid WHERE t.typtype IN ('r', 'e', 'd')"
			required := map[int64][]any{
				3904: {int64(3904), "int4range", int64(0), ",", "range_in", int64(23), "r", int64(0)},
			}
			forbidden := []int64{16, 23, 25, 1184, 1700, 1007}
			for _, prepared := range []bool{false, true} {
				driverCatalogSubset(t, p.Ctx, b, q, prepared, cols, types, required, forbidden)
			}
		})
		t.Run("oid-filter", func(t *testing.T) {
			const q = "SELECT t.oid, t.typname, t.typelem, t.typdelim, t.typinput, r.rngsubtype, t.typtype, t.typbasetype FROM pg_type AS t LEFT JOIN pg_range AS r ON oid = rngtypid WHERE t.oid IN (23, 25)"
			want := [][]any{
				{int64(23), "int4", int64(0), ",", "int4in", nil, "b", int64(0)},
				{int64(25), "text", int64(0), ",", "textin", nil, "b", int64(0)},
			}
			s := fixture.Select(q, cols, types, want)
			s.Bag = true
			fixture.OidReferenceRows(t, p.Ctx, b, b.DB, s)
			fixture.OidReferenceRows(t, p.Ctx, b, b.DB, fixture.Prepared(s))
		})
	})
}

// Source: pgjdbc/pgjdbc, pgjdbc/src/main/java/org/postgresql/jdbc/TypeInfoCache.java (prepareGetTypeInfoStatement / getSQLTypeQuery), tag REL42.7.13.
func TestReferenceDriverPGJDBCTypeByOID(t *testing.T) {
	const q = "SELECT typinput='pg_catalog.array_in'::regproc as is_array, typtype, typname, pg_type.oid FROM pg_catalog.pg_type LEFT JOIN (select ns.oid as nspoid, ns.nspname, r.r from pg_namespace as ns join (select s.r, (current_schemas(false))[s.r] as nspname from generate_series(1, array_upper(current_schemas(false), 1)) as s(r)) as r using (nspname)) as sp ON sp.nspoid = typnamespace WHERE pg_type.oid = $1 ORDER BY sp.r, pg_type.oid DESC"
	cols := []string{"is_array", "typtype", "typname", "oid"}
	types := []string{"BOOL", "CHAR", "NAME", "OID"}
	cases := []struct {
		oid  int64
		want [][]any
	}{
		{23, [][]any{{false, "b", "int4", int64(23)}}},
		{1007, [][]any{{true, "b", "_int4", int64(1007)}}},
		{25, [][]any{{false, "b", "text", int64(25)}}},
	}
	pgTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, tc := range cases {
			s := fixture.Select(q, cols, types, tc.want, tc.oid)
			fixture.OidReferenceRows(t, p.Ctx, b, b.DB, s)
			fixture.OidReferenceRows(t, p.Ctx, b, b.DB, fixture.Prepared(s))
		}
	})
}

// Source: pgjdbc/pgjdbc, pgjdbc/src/main/java/org/postgresql/jdbc/TypeInfoCache.java (prepareGetArrayDelimiterStatement), tag REL42.7.13.
func TestReferenceDriverPGJDBCArrayDelimiter(t *testing.T) {
	const q = "SELECT e.typdelim FROM pg_catalog.pg_type t, pg_catalog.pg_type e WHERE t.oid = $1 and t.typelem = e.oid"
	s := fixture.Select(q, []string{"typdelim"}, []string{"CHAR"}, [][]any{{","}}, int64(1007))
	pgTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Prepared(s))
	})
}

// Source: pgjdbc/pgjdbc, pgjdbc/src/main/java/org/postgresql/jdbc/TypeInfoCache.java (prepareGetNameStatement), tag REL42.7.13.
func TestReferenceDriverPGJDBCTypeNameByOID(t *testing.T) {
	const q = "SELECT n.nspname = ANY(current_schemas(true)), n.nspname, t.typname FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON t.typnamespace = n.oid WHERE t.oid = $1"
	cols := []string{"?column?", "nspname", "typname"}
	types := []string{"BOOL", "NAME", "NAME"}
	cases := []struct {
		oid  int64
		want [][]any
	}{
		{23, [][]any{{true, "pg_catalog", "int4"}}},
		{25, [][]any{{true, "pg_catalog", "text"}}},
		{1007, [][]any{{true, "pg_catalog", "_int4"}}},
	}
	pgTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, tc := range cases {
			s := fixture.Select(q, cols, types, tc.want, tc.oid)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Prepared(s))
		}
	})
}

// Source: sqlalchemy/sqlalchemy, lib/sqlalchemy/dialects/postgresql/base.py (PGDialect._get_server_version_info), tag rel_2_0_59.
func TestReferenceDriverSQLAlchemyVersionProbe(t *testing.T) {
	const q = "select pg_catalog.version()"
	pattern := regexp.MustCompile(`^PostgreSQL \d+\.\d+`)
	pgTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, mode := range []struct {
			name     string
			prepared bool
		}{
			{"direct", false},
			{"prepared", true},
		} {
			t.Run(mode.name, func(t *testing.T) {
				var (
					rows *sql.Rows
					err  error
				)
				if mode.prepared {
					stmt, prepErr := b.DB.PrepareContext(p.Ctx, q)
					if prepErr != nil {
						t.Fatal(prepErr)
					}
					defer stmt.Close()
					rows, err = stmt.QueryContext(p.Ctx)
				} else {
					rows, err = b.DB.QueryContext(p.Ctx, q)
				}
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				cols, err := rows.Columns()
				if err != nil {
					t.Fatal(err)
				}
				types, err := rows.ColumnTypes()
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(cols, []string{"version"}) || len(types) != 1 || types[0].DatabaseTypeName() != "TEXT" {
					t.Fatalf("version metadata got cols=%v types=%v", cols, types)
				}
				if !rows.Next() {
					t.Fatalf("expected 1 version row, err=%v", rows.Err())
				}
				var got string
				if err := rows.Scan(&got); err != nil {
					t.Fatal(err)
				}
				if !pattern.MatchString(got) {
					t.Fatalf("version %q does not match %s", got, pattern)
				}
				if rows.Next() {
					t.Fatal("expected single version row")
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				if err := rows.Close(); err != nil {
					t.Fatal(err)
				}
			})
		}
	})
}
