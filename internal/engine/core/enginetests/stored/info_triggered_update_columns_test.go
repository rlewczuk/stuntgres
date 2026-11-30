package stored_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func TestInfoTriggeredUpdateColumnsCapture(t *testing.T) {
	const sourceOID ids.OID = 16261
	e, scope, read, relation, function := triggerUnitFixture(t, "BEGIN RETURN NEW; END")
	produce, ok := pgcatalog.ProducerFor(sourceOID)
	if !ok {
		t.Fatal("missing triggered_update_columns producer")
	}
	input := func() pgcatalog.Input {
		t.Helper()
		e.Mu.Lock()
		auth, err := e.AuthorizationLocked(scope.Op)
		e.Mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		view := auth.Catalog
		source := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: sourceOID})
		return pgcatalog.Input{Context: t.Context(), Catalog: view, Roles: auth.Roles, CatalogOwner: view.CatalogOwner(), Source: source, Ref: view.CatalogOwner().Domain.Ref(view.Epoch(), source.Address()), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Auth: auth, Database: "captured_database"})}
	}
	initial := input()
	if rows, err := produce(initial); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal("empty capture", rows, err)
	}
	p := triggerUnitDefinition(t, read, relation, function, "actual", stored.TriggerUpdate).Parts()
	install := func(attribute int32) {
		t.Helper()
		ref := relation.Address()
		ref.SubID = attribute
		p.UpdateColumns = []int32{attribute}
		p.References = []ids.ObjectAddress{function.Address(), ref}
		definition, err := stored.NewTrigger(p)
		if err != nil {
			t.Fatal(err)
		}
		triggerUnitInstall(t, e, relation, definition)
	}
	assertRow := func(in pgcatalog.Input, rows [][]sqltype.Value, column string) {
		t.Helper()
		want := [...]string{"captured_database", "public", "actual", "captured_database", "public", "trigger_unit_table", column}
		if len(rows) != 1 || len(rows[0]) != len(want) {
			t.Fatal("unexpected capture shape", rows)
		}
		identifier, _ := in.Catalog.LookupType(13248)
		for i, value := range rows[0] {
			usage := in.Source.Columns[i].Usage
			if value.IsNull() || value.Type() != identifier || usage.Type != identifier || !value.ValidResult(usage) || infoTriggersUnitText(t, value) != want[i] {
				t.Fatalf("column %d: %v, want %q in captured domain", i, value, want[i])
			}
		}
	}
	install(2)
	old := input()
	retained, err := produce(old)
	if err != nil {
		t.Fatal(err)
	}
	assertRow(old, retained, "v")
	install(1)
	fresh := input()
	rows, err := produce(fresh)
	if err != nil {
		t.Fatal(err)
	}
	assertRow(fresh, rows, "id")
	assertRow(old, retained, "v")
	if old.Catalog.State() == fresh.Catalog.State() || &rows[0][0] == &retained[0][0] {
		t.Fatal("capture reused the wrong root or row backing")
	}
	rows, err = produce(old)
	if err != nil {
		t.Fatal(err)
	}
	assertRow(old, rows, "v")

	for name, corrupt := range map[string]func(*pgcatalog.Input){
		"catalog": func(in *pgcatalog.Input) { in.Catalog = fresh.Catalog },
		"roles":   func(in *pgcatalog.Input) { in.Roles = authorization.Read{} },
		"source": func(in *pgcatalog.Input) {
			copy := *in.Source
			in.Source = &copy
		},
		"owner": func(in *pgcatalog.Input) { in.CatalogOwner = new(catalog.Owner) },
	} {
		t.Run(name, func(t *testing.T) {
			input := old
			corrupt(&input)
			if rows, err := produce(input); err == nil || rows != nil {
				t.Fatal("invalid capture published rows", rows, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	fresh.Context = ctx
	if rows, err := produce(fresh); !errors.Is(err, context.Canceled) || rows != nil {
		t.Fatal("canceled capture published rows", rows, err)
	}
}
