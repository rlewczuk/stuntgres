package contrib

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestDblinkAsyncResult(t *testing.T) {
	store := catalog.NewStore(catalog.Owner{}, 16384, 2)
	state := catalog.NewState(1)
	catalog.InstallBuiltinTypes(state, sqltype.Builtins(), authorization.PrincipalRef{})
	view := store.Read(state)
	shape := func(id sqltype.ID, typmod int32) *sqltype.Descriptor {
		t.Helper()
		typ, _ := view.LookupType(id)
		usage := typ.Usage()
		usage.Typmod = typmod
		record, err := sqltype.RecordShape([]sqltype.CompositeMember{{Attribute: 1, Name: "local", Usage: usage}})
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	tuple := func(cells ...catalog.ExternalSQLCell) catalog.ExternalSQLResult {
		return catalog.ExternalSQLResult{
			Tuple:      true,
			Columns:    []catalog.ExternalSQLColumn{{Name: "remote", TypeOID: 25, TypeModifier: -1}},
			RowCount:   len(cells),
			Cells:      cells,
			CommandTag: "SELECT",
		}
	}
	ctx := context.Background()
	in := sqltype.InputEnvironment{}
	intShape := shape(sqltype.Int4, -1)

	// Empty sentinel returns 0 rows without shape check.
	rows, diag, err := dblinkAsyncResult(ctx, view, intShape, in, remote.DblinkAsyncResult{Empty: true}, "c", true)
	if err != nil || diag != nil || len(rows) != 0 {
		t.Fatalf("sentinel: rows=%v diag=%+v err=%v", rows, diag, err)
	}

	// Tuple result materializes rows.
	rows, diag, err = dblinkAsyncResult(ctx, view, intShape, in,
		remote.DblinkAsyncResult{Result: tuple(catalog.ExternalSQLCell{Text: "7"}, catalog.ExternalSQLCell{Text: "9"})}, "c", true)
	if err != nil || diag != nil || len(rows) != 2 {
		t.Fatalf("tuple: rows=%v diag=%+v err=%v", rows, diag, err)
	}
	if n, err := rows[1].CompositeField(0).Integer(); err != nil || n != 9 {
		t.Fatalf("row[1]=%d err=%v", n, err)
	}

	// Command status result returns 1 text row and rejects non-text shape even with fail=false.
	textShape := shape(sqltype.Text, -1)
	rows, diag, err = dblinkAsyncResult(ctx, view, textShape, in,
		remote.DblinkAsyncResult{Result: catalog.ExternalSQLResult{CommandTag: "INSERT 0 2", RowsAffected: 2}}, "c", true)
	if err != nil || diag != nil || len(rows) != 1 {
		t.Fatalf("command: rows=%v diag=%+v err=%v", rows, diag, err)
	}
	if tag, err := rows[0].CompositeField(0).Text(); err != nil || tag != "INSERT 0 2" {
		t.Fatalf("command tag=%q err=%v", tag, err)
	}
	rows, diag, err = dblinkAsyncResult(ctx, view, intShape, in,
		remote.DblinkAsyncResult{Result: catalog.ExternalSQLResult{CommandTag: "SET"}}, "c", false)
	var se *sqlstate.Error
	if rows != nil || diag != nil || !errors.As(err, &se) || se.Code != "42804" {
		t.Fatalf("command mismatch: rows=%v diag=%+v err=%v", rows, diag, err)
	}

	// Empty query produces 08006 (ERROR if fail=true, NOTICE if fail=false).
	rows, diag, err = dblinkAsyncResult(ctx, view, intShape, in,
		remote.DblinkAsyncResult{Result: catalog.ExternalSQLResult{}}, "c", false)
	if err != nil || rows != nil || diag == nil || diag.Severity != "NOTICE" || diag.Code != "08006" ||
		diag.Context != `while executing query on dblink connection named "c"` {
		t.Fatalf("empty query notice: rows=%v diag=%+v err=%v", rows, diag, err)
	}

	// Terminal cancel and FATAL 57P01 preserve their exact SQLSTATE and primary message.
	cancelErr := sqlstate.New("57014", "canceling statement due to user request")
	rows, diag, err = dblinkAsyncResult(ctx, view, intShape, in, remote.DblinkAsyncResult{Terminal: cancelErr}, "c", false)
	if err != nil || rows != nil || diag == nil || diag.Severity != "NOTICE" || diag.Code != "57014" ||
		diag.Context != `while executing query on dblink connection named "c"` {
		t.Fatalf("cancel notice: rows=%v diag=%+v err=%v", rows, diag, err)
	}

	fatal := &sqlstate.Error{
		Severity:            "FATAL",
		SeverityUnlocalized: "FATAL",
		Code:                "57P01",
		Message:             "terminating connection due to administrator command",
	}
	rows, diag, err = dblinkAsyncResult(ctx, view, intShape, in, remote.DblinkAsyncResult{Terminal: fatal}, "c", true)
	if err != nil || rows != nil || diag == nil || diag.Severity != "ERROR" || diag.Code != "57P01" ||
		diag.Message != "terminating connection due to administrator command" ||
		diag.Context != `while executing query on dblink connection named "c"` {
		t.Fatalf("fatal 57P01: rows=%v diag=%+v err=%v", rows, diag, err)
	}
	rows, diag, err = dblinkAsyncResult(ctx, view, intShape, in, remote.DblinkAsyncResult{LostSession: fatal}, "c", true)
	if err != nil || rows != nil || diag == nil || diag.Severity != "ERROR" || diag.Code != "08006" ||
		diag.Context != `while executing query on dblink connection named "c"` {
		t.Fatalf("lost session follow-up: rows=%v diag=%+v err=%v", rows, diag, err)
	}

	// Remote DateStyle / IntervalStyle apply without mutating caller's InputEnvironment.
	dateShape := shape(sqltype.Date, -1)
	r := tuple(catalog.ExternalSQLCell{Text: "01/02/2003"})
	r.DateStyle, r.IntervalStyle = "SQL, DMY", "sql_standard"
	rows, diag, err = dblinkAsyncResult(ctx, view, dateShape, in, remote.DblinkAsyncResult{Result: r}, "c", true)
	if err != nil || diag != nil || len(rows) != 1 {
		t.Fatalf("date result: rows=%v diag=%+v err=%v", rows, diag, err)
	}
	if got, err := dateShape.CompositeMember(0).Usage.Type.OutputWithEnvironment(ctx, rows[0].CompositeField(0), sqltype.OutputEnvironment{}); err != nil || got != "2003-02-01" {
		t.Fatalf("remote DateStyle output=%q err=%v", got, err)
	}
	if in.DateStyle.String() != "ISO, MDY" || in.IntervalStyle != sqltype.IntervalPostgres {
		t.Fatal("remote settings mutated local InputEnvironment")
	}
}
