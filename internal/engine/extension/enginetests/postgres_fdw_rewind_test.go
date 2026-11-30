package enginetests

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func TestPostgresFDWStageRewind(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION postgres_fdw")
	view := e.CatalogRead()
	wrapper := view.MustForeign(view.NameAddress(ids.NameKey{ClassID: ids.ForeignWrapperClassID, Name: "postgres_fdw"}))
	selection := exec.SelectForeignHandler(view, wrapper.Handler)
	integer, ok := view.LookupType(sqltype.Int4)
	if !ok {
		t.Fatal("missing builtin integer")
	}

	// There is only one scripted FETCH. A rewind that issues another remote
	// command instead of using the typed batch fails the transport script.
	ctx, transport, _ := newSettlementSource(t, e, false,
		settlementCommand(settlementStart, "START TRANSACTION"),
		settlementCommand(settlementDeclare, "DECLARE CURSOR"),
		settlementStep{query: settlementFetch, results: []catalog.ExternalSQLResult{{
			Tuple: true, Columns: []catalog.ExternalSQLColumn{{Name: "id", TypeOID: 23}}, RowCount: 2,
			Cells: []catalog.ExternalSQLCell{{Text: "007"}, {Text: "+11"}},
		}}},
		settlementCommand("CLOSE c1", "CLOSE CURSOR"),
		settlementCommand(settlementAbort, "ROLLBACK"),
	)

	inputs := 0
	columns := []catalog.Column{{Name: "id", Usage: integer.Usage()}}
	foreign := &exec.ForeignQuerySource{
		Handler:   selection.Procedure.Foreign,
		Selection: selection,
		Columns:   columns,
		ImportValue: func(ctx context.Context, cell driver.Value, usage sqltype.Usage, input sqltype.InputEnvironment) (sqltype.Value, error) {
			inputs++
			text, ok := cell.(string)
			if !ok {
				return sqltype.Value{}, fmt.Errorf("expected remote text, got %T", cell)
			}
			return usage.Type.InputWithEnvironment(ctx, text, usage.Typmod, input)
		},
	}
	// Admit the installed handler through a real scope. The detached stage
	// then calls the stock BeginForeignScan with the scripted transport lease.
	scope, err := e.StartStatement(transport.op)
	if err != nil {
		t.Fatal(err)
	}
	if err := scope.Finish(foreign.InitializeHandler(core.HostOf(scope))); err != nil {
		t.Fatal(err)
	}
	tx := transport.begin(t, ctx)
	t.Cleanup(func() {
		if err := tx.Rollback(ctx); err != nil {
			t.Error(err)
		}
	})
	foreign.Request = catalog.ForeignRequest{
		Schema: "public", Table: "held",
		Columns: []catalog.ForeignColumn{{Name: "id", Attribute: 1}}, RequiredAttributes: []int32{1},
		ExternalSQL: transport, Transaction: tx,
	}
	owner := &exec.ForeignScanHolder{}
	owner.Add(foreign)
	t.Cleanup(func() {
		if err := owner.Finish(ctx); err != nil {
			t.Error(err)
		}
	})
	source := &exec.Source{Kind: exec.SourceAnonymous, Foreign: foreign}
	node := &plan.SourceNode{QuerySchema: plan.QuerySchema(columns)}
	stage, err := exec.OpenForeignStage(ctx, &exec.State{}, source, node)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()

	var dst [1]sqltype.Value
	pull := func(want int64) {
		t.Helper()
		if present, err := stage.Next(ctx, dst[:]); !present || err != nil {
			t.Fatalf("pull %d: present = %t, error = %v", want, present, err)
		}
		if got, err := dst[0].Integer(); got != want || err != nil || dst[0].Type() != integer {
			t.Fatalf("pull %d: value = %d, type = %v, error = %v", want, got, dst[0].Type(), err)
		}
	}
	pull(7)
	if inputs != 2 {
		t.Fatalf("first pull ran input %d times, want 2 for the whole FETCH", inputs)
	}
	pull(11)
	if changed, err := stage.Rewind(ctx); !changed || err != nil {
		t.Fatalf("rewind: changed = %t, error = %v", changed, err)
	}
	pull(7)
	pull(11)
	if inputs != 2 {
		t.Fatalf("replayed batch ran input again: %d total calls, want 2", inputs)
	}

	published := len(source.Anonymous)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if changed, err := stage.Rewind(canceled); changed || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled rewind: changed = %t, error = %v", changed, err)
	}
	if !stage.Closed || stage.Source != nil || len(stage.Selection) != 0 {
		t.Fatal("canceled rewind left output reachable")
	}
	// A live demand after the failure cannot publish the cached first row.
	if present, err := stage.Next(ctx, dst[:]); present || !errors.Is(err, context.Canceled) {
		t.Fatalf("pull after canceled rewind: present = %t, error = %v", present, err)
	}
	if got, err := dst[0].Integer(); got != 11 || err != nil || dst[0].Type() != integer || len(source.Anonymous) != published || inputs != 2 {
		t.Fatalf("pull after canceled rewind modified output: value = %d, rows = %d, inputs = %d, error = %v", got, len(source.Anonymous), inputs, err)
	}
}
