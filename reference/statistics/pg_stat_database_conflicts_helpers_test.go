package reference_test

import (
	"database/sql"
	"reflect"
	"strconv"
	"testing"

	"stuntgres/reference/fixture"
)

const dbConflictsSQL = "SELECT * FROM pg_catalog.pg_stat_database_conflicts"

var dbConflictsNames = []string{
	"datid",
	"datname",
	"confl_tablespace",
	"confl_lock",
	"confl_snapshot",
	"confl_bufferpin",
	"confl_deadlock",
	"confl_active_logicalslot",
}

var dbConflictsTypes = []string{
	"OID", "NAME", "INT8", "INT8", "INT8", "INT8", "INT8", "INT8",
}

var dbConflictsGetters = []struct {
	slot    int
	col     string
	routine string
	oid     int64
}{
	{2, "confl_tablespace", "pg_stat_get_db_conflict_tablespace", 3065},
	{3, "confl_lock", "pg_stat_get_db_conflict_lock", 3066},
	{4, "confl_snapshot", "pg_stat_get_db_conflict_snapshot", 3067},
	{5, "confl_bufferpin", "pg_stat_get_db_conflict_bufferpin", 3068},
	{6, "confl_deadlock", "pg_stat_get_db_conflict_startup_deadlock", 3069},
	{7, "confl_active_logicalslot", "pg_stat_get_db_conflict_logicalslot", 6309},
}

type dbConflictRow struct {
	datid             int64
	datname           string
	tablespace        int64
	lock              int64
	snapshot          int64
	bufferpin         int64
	deadlock          int64
	activeLogicalSlot int64
}

func (r dbConflictRow) isAllZero() bool {
	return r.tablespace == 0 && r.lock == 0 && r.snapshot == 0 &&
		r.bufferpin == 0 && r.deadlock == 0 && r.activeLogicalSlot == 0
}

func dbConflictsMetadata(t *testing.T, rows *sql.Rows, pg bool) {
	t.Helper()
	names, err := rows.Columns()
	if err != nil || !reflect.DeepEqual(names, dbConflictsNames) {
		t.Fatalf("eight PG18 columns: got %v (%v), want %v", names, err, dbConflictsNames)
	}
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != 8 {
		t.Fatalf("eight column descriptors: got %v (%v)", types, err)
	}
	for i, typ := range types {
		if typ.Name() != names[i] || typ.DatabaseTypeName() != dbConflictsTypes[i] {
			t.Fatalf("column %d: got %s/%s, want %s/%s", i, typ.Name(), typ.DatabaseTypeName(), names[i], dbConflictsTypes[i])
		}
		if i >= 2 && typ.ScanType() != reflect.TypeFor[int64]() {
			t.Fatalf("counter column %d scan type: got %v, want int64", i, typ.ScanType())
		}
		if nullable, known := typ.Nullable(); nullable != !pg || known != !pg {
			t.Fatalf("column %d nullable: got %t/%t, want %t/%t", i, nullable, known, !pg, !pg)
		}
		if length, known := typ.Length(); length != 0 || known {
			t.Fatalf("column %d length: got %d/%t, want 0/false", i, length, known)
		}
		if precision, scale, known := typ.DecimalSize(); precision != 0 || scale != 0 || known {
			t.Fatalf("column %d precision: got %d/%d/%t, want 0/0/false", i, precision, scale, known)
		}
	}
}

func scanOIDCell(t *testing.T, raw any) int64 {
	t.Helper()
	switch v := raw.(type) {
	case int64:
		return v
	case []byte:
		n, err := strconv.ParseInt(string(v), 10, 64)
		if err != nil {
			t.Fatalf("parse oid bytes %q: %v", string(v), err)
		}
		return n
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			t.Fatalf("parse oid string %q: %v", v, err)
		}
		return n
	default:
		t.Fatalf("unexpected OID scan type %T (%v)", raw, raw)
		return 0
	}
}

func dbConflictsReadRows(t *testing.T, rows *sql.Rows, pg bool) []dbConflictRow {
	t.Helper()
	defer rows.Close()
	dbConflictsMetadata(t, rows, pg)
	var out []dbConflictRow
	for rows.Next() {
		var rawOID any
		var r dbConflictRow
		if err := rows.Scan(
			&rawOID, &r.datname,
			&r.tablespace, &r.lock, &r.snapshot, &r.bufferpin, &r.deadlock, &r.activeLogicalSlot,
		); err != nil {
			t.Fatalf("scan pg_stat_database_conflicts row: %v", err)
		}
		r.datid = scanOIDCell(t, rawOID)
		if r.datid <= 0 {
			t.Fatalf("unexpected non-positive datid (no OID-0 shared row): %+v", r)
		}
		if r.tablespace < 0 || r.lock < 0 || r.snapshot < 0 || r.bufferpin < 0 || r.deadlock < 0 || r.activeLogicalSlot < 0 {
			t.Fatalf("negative recovery conflict counter: %+v", r)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	return out
}

func dbConflictsQueryAll(t *testing.T, p *fixture.Pair, b fixture.Backend, e fixture.Executor, query string) map[string]dbConflictRow {
	t.Helper()
	rows, err := e.QueryContext(p.Ctx, query)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	list := dbConflictsReadRows(t, rows, b.PG)
	bag := make(map[string]dbConflictRow, len(list))
	for _, r := range list {
		if _, dup := bag[r.datname]; dup {
			t.Fatalf("duplicate datname %q in pg_stat_database_conflicts", r.datname)
		}
		bag[r.datname] = r
	}
	return bag
}

func dbConflictsCatalogBag(t *testing.T, p *fixture.Pair, e fixture.Executor) map[string]int64 {
	t.Helper()
	rows, err := e.QueryContext(p.Ctx, "SELECT oid, datname FROM pg_catalog.pg_database")
	if err != nil {
		t.Fatalf("query pg_database: %v", err)
	}
	defer rows.Close()
	bag := make(map[string]int64)
	for rows.Next() {
		var rawOID any
		var name string
		if err := rows.Scan(&rawOID, &name); err != nil {
			t.Fatal(err)
		}
		bag[name] = scanOIDCell(t, rawOID)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return bag
}

func dbConflictsAssertMatchesCatalog(t *testing.T, p *fixture.Pair, b fixture.Backend, e fixture.Executor, requireZero bool) map[string]dbConflictRow {
	t.Helper()
	want := dbConflictsCatalogBag(t, p, e)
	got := dbConflictsQueryAll(t, p, b, e, dbConflictsSQL)
	if len(got) != len(want) {
		t.Fatalf("database inventory count mismatch: got %d, want %d", len(got), len(want))
	}
	for name, oid := range want {
		row, ok := got[name]
		if !ok {
			t.Fatalf("database %q missing from pg_stat_database_conflicts", name)
		}
		if row.datid != oid {
			t.Fatalf("database %q datid mismatch: got %d, want %d", name, row.datid, oid)
		}
		if requireZero && !row.isAllZero() {
			t.Fatalf("database %q expected all-zero recovery conflicts, got %+v", name, row)
		}
	}
	return got
}

func dbConflictsDiagnostic(code, message string) fixture.Diagnostic {
	return fixture.Diagnostic{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                code,
		Message:             message,
	}
}

func dbConflictsComputedDiagnostic(verb, column string) fixture.Diagnostic {
	d := dbConflictsDiagnostic("0A000", "cannot "+verb+" column \""+column+"\" of view \"pg_stat_database_conflicts\"")
	d.Detail = "View columns that are not columns of their base relation are not updatable."
	return d
}
