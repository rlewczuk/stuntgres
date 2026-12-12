package fixture

import (
	"database/sql"
	"math"
	"reflect"
	"strings"
	"stuntgres"
	"testing"
)

func SettingsIntegralMetadata(t *testing.T, rows *sql.Rows, postgres bool) {
	t.Helper()
	columns, err := rows.Columns()
	if err != nil || !reflect.DeepEqual(columns, []string{"v"}) {
		t.Fatal(columns, err)
	}
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != 1 {
		t.Fatal(types, err)
	}
	scan := reflect.TypeFor[int64]()
	if postgres {
		scan = reflect.TypeFor[int32]()
	}
	n, known := types[0].Nullable()
	if types[0].DatabaseTypeName() != "INT4" || types[0].ScanType() != scan || known == postgres || n {
		t.Fatal(types[0], n, known)
	}
	if length, known := types[0].Length(); known || length != 0 {
		t.Fatal("INT4 length", length, known)
	}
}

func SettingsTextMetadata(t *testing.T, rows *sql.Rows, postgres, nullable bool) {
	t.Helper()
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != 1 {
		t.Fatal(types, err)
	}
	n, known := types[0].Nullable()
	if types[0].DatabaseTypeName() != "TEXT" || types[0].ScanType() != reflect.TypeFor[string]() || known == postgres || (!postgres && n != nullable) || (postgres && n) {
		t.Fatal(types[0], n, known)
	}
	if length, known := types[0].Length(); !known || length != math.MaxInt64 {
		t.Fatal("TEXT unbounded length", length, known)
	}
	if precision, scale, known := types[0].DecimalSize(); precision != 0 || scale != 0 || known {
		t.Fatal("TEXT decimal size", precision, scale, known)
	}
}

func LocalReferenceSelect(postgres bool, q, column, want string) Step {
	s := Select(q, []string{column}, []string{"TEXT"}, [][]any{{want}})
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		SettingsTextMetadata(t, rows, postgres, strings.HasPrefix(q, "SELECT"))
	}
	return s
}

func SettingsOptionsFlags(pg bool, query string, want any, args ...any) Step {
	s := ArrayReferenceSelect(query, []string{"pg_settings_get_flags"}, []string{"_TEXT"}, []string{"_TEXT"}, [][]any{{want}}, pg, args...)
	base := s.CheckMetadata
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		base(t, rows)
		types, err := rows.ColumnTypes()
		if err != nil || len(types) != 1 {
			t.Fatal(types, err)
		}
		n, known := types[0].Nullable()
		if pg && (n || known) || !pg && (!n || !known) {
			t.Fatal("flags nullability", n, known)
		}
		if p, s, ok := types[0].DecimalSize(); p != 0 || s != 0 || ok {
			t.Fatal(p, s, ok)
		}
	}
	return s
}

func ReplicationSentinel(t *testing.T, p *Pair, b Backend, c *sql.Conn) {
	t.Helper()
	RunStep(t, p.Ctx, c, b.Recorder, Select("SELECT v FROM replication_sentinel", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))
}

func SettingsDefinitionsForTest() []stuntgres.SettingDefinition {
	return []stuntgres.SettingDefinition{
		{Name: "demo.flag", Type: stuntgres.SettingBoolean, Default: "off", Description: "flag"},
		{Name: "demo.text", Type: stuntgres.SettingString, Default: "seed", Description: "text"},
		{Name: "demo.count", Type: stuntgres.SettingInteger, Default: "2", IntegerMin: -10, IntegerMax: 10, Description: "count"},
		{Name: "demo.ratio", Type: stuntgres.SettingFloating, Default: "1", FloatMax: 10, Description: "ratio"},
		{Name: "demo.mode", Type: stuntgres.SettingEnum, Default: "safe", EnumValues: []string{"safe", "fast"}, Description: "mode"},
		{Name: "demo.memory", Type: stuntgres.SettingInteger, Unit: stuntgres.SettingKilobytes, Default: "1024", IntegerMax: math.MaxInt32, Description: "memory"},
		{Name: "demo.bytes", Type: stuntgres.SettingInteger, Unit: stuntgres.SettingBytes, Default: "0", IntegerMax: math.MaxInt32, Description: "bytes"},
		{Name: "demo.duration", Type: stuntgres.SettingInteger, Unit: stuntgres.SettingMilliseconds, Default: "1500", IntegerMax: math.MaxInt32, Description: "duration"},
		{Name: "demo.real_time", Type: stuntgres.SettingFloating, Unit: stuntgres.SettingSeconds, Default: "1", FloatMax: 10, Description: "real time"},
		{Name: "demo.fixed", Type: stuntgres.SettingString, Access: stuntgres.SettingReadOnly, Default: "locked", Description: "fixed"},
		{Name: "demo.priv", Type: stuntgres.SettingBoolean, Access: stuntgres.SettingPrivileged, Default: "off", Description: "privileged"},
	}
}

func StatisticsSettingsCheckMetadata(t *testing.T, rows *sql.Rows, pg bool, expectedColumns, expectedTypes []string) {
	t.Helper()
	columns, err := rows.Columns()
	if err != nil || !reflect.DeepEqual(columns, expectedColumns) {
		t.Fatal(columns, err)
	}
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != len(expectedTypes) {
		t.Fatal(types, err)
	}
	for i, typ := range types {
		if typ.Name() != expectedColumns[i] || typ.DatabaseTypeName() != expectedTypes[i] {
			t.Fatalf("column %d: %v", i, typ)
		}
		nullable, known := typ.Nullable()
		if known == pg || (!pg && !nullable) || (pg && nullable) {
			t.Fatalf("%s nullable=(%v,%v)", typ.Name(), nullable, known)
		}
		if precision, scale, known := typ.DecimalSize(); precision != 0 || scale != 0 || known {
			t.Fatalf("%s decimal=(%d,%d,%v)", typ.Name(), precision, scale, known)
		}
		scan := reflect.TypeFor[string]()
		length, lengthKnown := int64(0), false
		switch expectedTypes[i] {
		case "TEXT":
			length, lengthKnown = math.MaxInt64, true
		case "_TEXT":
			if pg {
				scan = reflect.TypeFor[any]()
			}
		case "INT4":
			scan = reflect.TypeFor[int64]()
			if pg {
				scan = reflect.TypeFor[int32]()
			}
		case "BOOL":
			scan = reflect.TypeFor[bool]()
		}
		if typ.ScanType() != scan {
			t.Fatalf("%s scan=%v want %v", typ.Name(), typ.ScanType(), scan)
		}
		if n, known := typ.Length(); n != length || known != lengthKnown {
			t.Fatalf("%s length=(%d,%v)", typ.Name(), n, known)
		}
	}
}
