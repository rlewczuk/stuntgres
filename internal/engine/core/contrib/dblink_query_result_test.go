package contrib

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestDblinkQueryResult(t *testing.T) {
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
		return catalog.ExternalSQLResult{Tuple: true, Columns: []catalog.ExternalSQLColumn{{Name: "remote", TypeOID: 25, TypeModifier: -1}}, RowCount: len(cells), Cells: cells}
	}
	ctx := context.Background()
	in := sqltype.InputEnvironment{}
	intShape := shape(sqltype.Int4, -1)
	upstream := &sqlstate.Error{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22012", Message: "division by zero",
		Detail: "remote detail", Hint: "remote hint", Context: "remote stack", Position: "19",
		InternalPosition: "2", InternalQuery: "private", Schema: "s", Table: "t", Column: "c",
		DataType: "d", Constraint: "k", File: "f", Line: "12", Routine: "r",
	}
	orig := *upstream
	wantNotice := sqlstate.Error{
		Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "22012", Message: "division by zero",
		Detail: "remote detail", Hint: "remote hint", Context: "remote stack\nwhile executing query on dblink connection named \"original\"",
	}
	results := []catalog.ExternalSQLResult{tuple(catalog.ExternalSQLCell{Text: "1"}), tuple(catalog.ExternalSQLCell{Text: "7"}, catalog.ExternalSQLCell{Text: "8"})}
	rows, notice, err := dblinkQueryResult(ctx, view, intShape, in, results, upstream, "original", true, false)
	if err != nil || notice == nil || *notice != wantNotice || *upstream != orig || len(rows) != 2 {
		t.Fatalf("retained SQL prefix: %v notice=%+v err=%v", rows, notice, err)
	}
	for i, row := range rows {
		if n, err := row.CompositeField(0).Integer(); row.Type() != intShape || n != int64(7+i) || err != nil {
			t.Fatalf("row %d: %d %v", i, n, err)
		}
	}
	rows, notice, err = dblinkQueryResult(ctx, view, intShape, in, nil, upstream, "original", true, false)
	if err != nil || notice == nil || *notice != wantNotice || rows != nil {
		t.Fatalf("SQL failure before rows: %v %+v %v", rows, notice, err)
	}
	rows, failure, err := dblinkQueryResult(ctx, view, intShape, in, results, upstream, "secret", false, true)
	if err != nil || failure == nil || failure.Code != "22012" || failure.Severity != "ERROR" || failure.SeverityUnlocalized != "ERROR" ||
		failure.Context != "remote stack\nwhile executing query on unnamed dblink connection" || rows != nil {
		t.Fatalf("terminal SQL ERROR: %v %+v %v", rows, failure, err)
	}
	results[0] = tuple(catalog.ExternalSQLCell{Text: "bad"})
	rows, notice, err = dblinkQueryResult(ctx, view, intShape, in, results, upstream, "", false, false)
	var diagnostic *sqlstate.Error
	if rows != nil || notice != nil || !errors.As(err, &diagnostic) || diagnostic.Code != "22P02" || diagnostic.Context != "" {
		t.Fatalf("local input before trailing SQL diagnostic: %v %+v %v", rows, notice, err)
	}
	results[0] = catalog.ExternalSQLResult{Tuple: true}
	rows, notice, err = dblinkQueryResult(ctx, view, intShape, in, results, upstream, "", false, false)
	if rows != nil || notice != nil || !errors.As(err, &diagnostic) || diagnostic.Code != "42804" || diagnostic.Context != "" {
		t.Fatalf("empty intermediate still validates its descriptor: %v %+v %v", rows, notice, err)
	}

	t.Run("undeclared-record", func(t *testing.T) {
		record := sqltype.DeferredRecord()
		rows, notice, err := dblinkQueryResult(ctx, view, record, in, []catalog.ExternalSQLResult{{CommandTag: "SET"}}, nil, "", false, true)
		if err != nil || notice != nil || len(rows) != 1 || rows[0].Type() != record || rows[0].CompositeLen() != 1 ||
			rows[0].ActualRecord().Type().CompositeMember(0).Name != "status" {
			t.Fatalf("command status record: %v %+v %v", rows, notice, err)
		}
		if tag, err := rows[0].CompositeField(0).Text(); tag != "SET" || err != nil {
			t.Fatal("command status", tag, err)
		}
		for _, results := range [][]catalog.ExternalSQLResult{{tuple()}, {tuple(), {CommandTag: "SET"}}} {
			var diagnostic *sqlstate.Error
			if rows, notice, err := dblinkQueryResult(ctx, view, record, in, results, upstream, "", false, false); rows != nil || notice != nil ||
				!errors.As(err, &diagnostic) || diagnostic.Code != "0A000" {
				t.Fatalf("tuple result without a row type: %v %+v %v", rows, notice, err)
			}
		}
	})
	t.Run("lost-session", func(t *testing.T) {
		fatal := &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P05", Message: "ended", Detail: "why", Hint: "retry", Table: "t"}
		rows, failure, err := dblinkQueryResult(ctx, view, intShape, in, nil, fatal, "n", true, true)
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "08006",
			Message: "FATAL:  ended\nDETAIL:  why\nHINT:  retry\nserver closed the connection unexpectedly\n" +
				"\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.\ninvalid socket",
			Context: `while executing query on dblink connection named "n"`}
		if err != nil || rows != nil || failure == nil || *failure != want {
			t.Fatalf("session loss: %v %+v %v", rows, failure, err)
		}
	})
	t.Run("malformed-command-before-result-or-error", func(t *testing.T) {
		invalid := catalog.ExternalSQLResult{RowsAffected: 1}
		for _, terminal := range []*sqlstate.Error{nil, upstream} {
			rows, notice, err := dblinkQueryResult(ctx, view, intShape, in,
				[]catalog.ExternalSQLResult{invalid, tuple(catalog.ExternalSQLCell{Text: "7"})}, terminal, "", false, false)
			var diagnostic *sqlstate.Error
			if err == nil || rows != nil || notice != nil || errors.As(err, &diagnostic) {
				t.Fatalf("malformed result must stay an ordinary error: %v %+v %v", rows, notice, err)
			}
		}
	})

	t.Run("null-and-empty-text", func(t *testing.T) {
		textShape := shape(sqltype.Text, -1)
		results := []catalog.ExternalSQLResult{tuple(catalog.ExternalSQLCell{Null: true}, catalog.ExternalSQLCell{})}
		rows, notice, err := dblinkQueryResult(ctx, view, textShape, in, results, nil, "", false, true)
		if err != nil || notice != nil || len(rows) != 2 {
			t.Fatalf("rows=%v notice=%+v err=%v", rows, notice, err)
		}
		null, empty := rows[0].CompositeField(0), rows[1].CompositeField(0)
		if text, err := empty.Text(); !null.IsNull() || empty.IsNull() || text != "" || err != nil {
			t.Fatalf("NULL and empty text conflated: null=%v empty=%v err=%v", null, empty, err)
		}
	})
	t.Run("command-status", func(t *testing.T) {
		varchar2 := shape(sqltype.VarChar, 6)
		results := []catalog.ExternalSQLResult{{CommandTag: "SET"}}
		rows, notice, err := dblinkQueryResult(ctx, view, varchar2, in, results, nil, "", false, true)
		if err != nil || notice != nil || len(rows) != 1 {
			t.Fatalf("rows=%v notice=%+v err=%v", rows, notice, err)
		}
		if v, err := rows[0].CompositeField(0).Text(); v != "SET" || err != nil {
			t.Fatalf("command tag passed through typmod input: %q %v", v, err)
		}
		rows, notice, err = dblinkQueryResult(ctx, view, intShape, in, results, nil, "", false, false)
		var diagnostic *sqlstate.Error
		if rows != nil || notice != nil || !errors.As(err, &diagnostic) || diagnostic.Code != "42804" ||
			diagnostic.Detail != "Returned type text at ordinal position 1, but query expects integer." {
			t.Fatalf("non-binary command type: %v %+v %v", rows, notice, err)
		}
		rows, notice, err = dblinkQueryResult(ctx, view, intShape, in, []catalog.ExternalSQLResult{{}}, nil, "", false, false)
		if err != nil || rows != nil || notice == nil || notice.Code != "08006" || notice.Message != "could not obtain message string for remote error" {
			t.Fatalf("empty query response: %v %+v %v", rows, notice, err)
		}
	})
	t.Run("result-settings", func(t *testing.T) {
		dateShape := shape(sqltype.Date, -1)
		a := tuple(catalog.ExternalSQLCell{Text: "01/02/2003"})
		a.DateStyle, a.IntervalStyle = "SQL, DMY", "sql_standard"
		b := a
		b.DateStyle, b.IntervalStyle = "SQL, MDY", "postgres"
		rows, notice, err := dblinkQueryResult(ctx, view, dateShape, in, []catalog.ExternalSQLResult{a, b}, nil, "", false, true)
		if err != nil || notice != nil || len(rows) != 1 {
			t.Fatalf("rows=%v notice=%+v err=%v", rows, notice, err)
		}
		typ := dateShape.CompositeMember(0).Usage.Type
		if got, err := typ.OutputWithEnvironment(ctx, rows[0].CompositeField(0), sqltype.OutputEnvironment{}); got != "2003-02-01" || err != nil {
			t.Fatalf("first changed settings did not last through batch: %q %v", got, err)
		}
		if in.DateStyle.String() != "ISO, MDY" || in.IntervalStyle != sqltype.IntervalPostgres {
			t.Fatal("remote settings mutated local input")
		}
		interval := tuple(catalog.ExternalSQLCell{Text: "-1 02:03:04"})
		interval.IntervalStyle = "sql_standard"
		rows, notice, err = dblinkQueryResult(ctx, view, shape(sqltype.Interval, -1), in, []catalog.ExternalSQLResult{interval}, nil, "", false, true)
		if err != nil || notice != nil || len(rows) != 1 {
			t.Fatalf("interval rows=%v notice=%+v err=%v", rows, notice, err)
		}
		if months, days, micros, err := rows[0].CompositeField(0).Interval(); months != 0 || days != -1 || micros != -7_384_000_000 || err != nil {
			t.Fatalf("remote IntervalStyle not applied: %d %d %d %v", months, days, micros, err)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := dblinkQueryResult(canceled, view, dateShape, in, []catalog.ExternalSQLResult{a}, nil, "", false, false); !errors.Is(err, context.Canceled) {
			t.Fatal("canceled materialization", err)
		}
	})
}
