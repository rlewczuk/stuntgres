package contrib

import (
	"context"
	"errors"
	"strings"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestDblinkCursorResult(t *testing.T) {
	store := catalog.NewStore(catalog.Owner{}, 16384, 2)
	state := catalog.NewState(1)
	catalog.InstallBuiltinTypes(state, sqltype.Builtins(), authorization.PrincipalRef{})
	view := store.Read(state)
	shapeOf := func(ids ...sqltype.ID) *sqltype.Descriptor {
		t.Helper()
		members := make([]sqltype.CompositeMember, len(ids))
		for i, id := range ids {
			typ, _ := view.LookupType(id)
			members[i] = sqltype.CompositeMember{Attribute: int32(i + 1), Name: "c" + string(rune('a'+i)), Usage: typ.Usage()}
		}
		record, err := sqltype.RecordShape(members)
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	ctx := context.Background()
	in := sqltype.InputEnvironment{}
	intShape := shapeOf(sqltype.Int4)
	twoShape := shapeOf(sqltype.Int4, sqltype.Text)

	// Valid tuple batch materializes owned rows.
	tupleRes := catalog.ExternalSQLResult{
		Tuple:      true,
		Columns:    []catalog.ExternalSQLColumn{{Name: "i", TypeOID: 23, TypeModifier: -1}},
		RowCount:   2,
		Cells:      []catalog.ExternalSQLCell{{Text: "7"}, {Text: "11"}},
		CommandTag: "FETCH 2",
	}
	rows, diag, err := dblinkCursorFetchResult(ctx, intShape, in, remote.DblinkCursorOutcome{Results: []catalog.ExternalSQLResult{tupleRes}}, "cur", "link", true, true)
	if err != nil || diag != nil || len(rows) != 2 {
		t.Fatalf("valid tuple: rows=%v diag=%+v err=%v", rows, diag, err)
	}
	if n, err := rows[1].CompositeField(0).Integer(); err != nil || n != 11 {
		t.Fatalf("row[1]=%d err=%v", n, err)
	}

	// Empty tuple with matching width succeeds; wrong width even when empty raises local 42804.
	emptyTuple := catalog.ExternalSQLResult{
		Tuple:      true,
		Columns:    []catalog.ExternalSQLColumn{{Name: "i", TypeOID: 23, TypeModifier: -1}},
		RowCount:   0,
		CommandTag: "FETCH 0",
	}
	rows, diag, err = dblinkCursorFetchResult(ctx, intShape, in, remote.DblinkCursorOutcome{Results: []catalog.ExternalSQLResult{emptyTuple}}, "cur", "link", true, false)
	if err != nil || diag != nil || len(rows) != 0 {
		t.Fatalf("empty matching tuple: rows=%v diag=%+v err=%v", rows, diag, err)
	}
	rows, diag, err = dblinkCursorFetchResult(ctx, twoShape, in, remote.DblinkCursorOutcome{Results: []catalog.ExternalSQLResult{emptyTuple}}, "cur", "link", true, false)
	var se *sqlstate.Error
	if rows != nil || diag != nil || !errors.As(err, &se) || se.Code != "42804" || se.Context != "" {
		t.Fatalf("empty wrong width: rows=%v diag=%+v err=%v", rows, diag, err)
	}

	// Command-only non-tuple FETCH success produces local 34000 with no wrapper Context or demotion.
	cmdOnly := catalog.ExternalSQLResult{CommandTag: "SELECT 0"}
	rows, diag, err = dblinkCursorFetchResult(ctx, intShape, in, remote.DblinkCursorOutcome{Results: []catalog.ExternalSQLResult{cmdOnly}}, "ghost", "link", true, false)
	if rows != nil || diag != nil || !errors.As(err, &se) || se.Code != "34000" || se.Message != `cursor "ghost" does not exist` || se.Context != "" {
		t.Fatalf("command-only fetch: rows=%v diag=%+v err=%v", rows, diag, err)
	}

	// Terminal error discards any prefix tuple rows and formats phase Context for true/false.
	term := &sqlstate.Error{Code: "22012", Message: "division by zero", Detail: "d", Hint: "h", Context: "PL/pgSQL line 1"}
	rows, diag, err = dblinkCursorFetchResult(ctx, intShape, in,
		remote.DblinkCursorOutcome{Results: []catalog.ExternalSQLResult{tupleRes}, Terminal: term}, "cur", "link", true, false)
	if err != nil || rows != nil || diag == nil ||
		diag.Severity != "NOTICE" || diag.SeverityUnlocalized != "NOTICE" ||
		diag.Code != "22012" || diag.Message != "division by zero" || diag.Detail != "d" || diag.Hint != "h" ||
		diag.Context != "PL/pgSQL line 1\n"+`while fetching from cursor "cur" on dblink connection named "link"` {
		t.Fatalf("terminal fetch notice: rows=%v diag=%+v err=%v", rows, diag, err)
	}

	// Phase text is bounded to 511 bytes matching PG's char[512] buffer.
	longCursor := strings.Repeat("x", 600)
	phase := dblinkCursorPhase("opening", longCursor)
	if len(phase) != dblinkCursorPhaseLimit {
		t.Fatalf("phase len = %d, want %d", len(phase), dblinkCursorPhaseLimit)
	}

	// BEGIN and COMMIT internal errors format multi-line libpq primary with XX000 and no Context.
	beginErr := dblinkCursorInternalError("begin error", &sqlstate.Error{
		Severity: "ERROR", Code: "25001", Message: "cannot begin", Detail: "detail line",
	})
	if beginErr.Code != "XX000" || beginErr.Context != "" ||
		beginErr.Message != "begin error: ERROR:  cannot begin\nDETAIL:  detail line" {
		t.Fatalf("begin internal error = %+v", beginErr)
	}
	commitErr := dblinkCursorInternalError("commit error", &sqlstate.Error{
		Severity: "ERROR", Code: "23505", Message: `duplicate key value violates unique constraint "k"`,
		Detail: "Key (id)=(1) already exists.",
	})
	if commitErr.Code != "XX000" || commitErr.Context != "" ||
		commitErr.Message != "commit error: ERROR:  duplicate key value violates unique constraint \"k\"\nDETAIL:  Key (id)=(1) already exists." {
		t.Fatalf("commit internal error = %+v", commitErr)
	}
}
