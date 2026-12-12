package enginetests_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
)

func TestPGStatDatabaseConflictsProducerAuthority(t *testing.T) {
	e := engine.New()
	view := e.CatalogRead()
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.StatDatabaseConflictsOID}
	source, ok := view.Relation(address)
	if !ok {
		t.Fatal("missing registered pg_stat_database_conflicts")
	}
	produce, ok := pgcatalog.ProducerFor(pgcatalog.StatDatabaseConflictsOID)
	if !ok {
		t.Fatal("missing pg_stat_database_conflicts producer")
	}
	dbOID := e.Catalog.DatabaseAddress().ObjectID
	vec := statistics.DatabaseRecoveryConflicts{Tablespace: 2, Lock: 3, Snapshot: 5, BufferPin: 7, Deadlock: 11, ActiveLogicalSlot: 13}
	in := pgcatalog.Input{
		Context:           t.Context(),
		Catalog:           view,
		Roles:             e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}),
		CatalogOwner:      view.CatalogOwner(),
		Ref:               e.Catalog.Domain.Ref(view.Epoch(), address),
		Source:            source,
		DatabaseConflicts: map[ids.OID]statistics.DatabaseRecoveryConflicts{dbOID: vec},
	}

	rows, err := produce(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("expected at least one database row")
	}
	foundCurrent := false
	for _, row := range rows {
		if len(row) != 8 {
			t.Fatalf("expected 8 columns, got %d", len(row))
		}
		for i, cell := range row {
			if cell.Type() != source.Columns[i].Usage.Type || cell.IsNull() {
				t.Fatalf("column %d type/null mismatch: %v", i, cell)
			}
		}
		oid, err := row[0].OID()
		if err != nil {
			t.Fatal(err)
		}
		if oid == 0 {
			t.Fatal("unexpected OID-0 shared row in pg_stat_database_conflicts")
		}
		if ids.OID(oid) == dbOID {
			foundCurrent = true
			want := [...]int64{2, 3, 5, 7, 11, 13}
			for i, w := range want {
				if got, err := row[i+2].Integer(); err != nil || got != w {
					t.Fatalf("slot %d: got %d (%v), want %d", i+2, got, err, w)
				}
			}
		} else {
			for i := 2; i < 8; i++ {
				if got, err := row[i].Integer(); err != nil || got != 0 {
					t.Fatalf("missing-key database slot %d: got %d (%v), want 0", i, got, err)
				}
			}
		}
	}
	if !foundCurrent {
		t.Fatal("current database missing from producer rows")
	}

	// Detached rows via catalogrt.CaptureRows.
	captured, err := catalogrt.CaptureRows(in, produce)
	if err != nil || captured.Ref != in.Ref || len(captured.Anonymous) != len(rows) {
		t.Fatalf("CaptureRows mismatch: %v", err)
	}
	if &captured.Anonymous[0][0] == &rows[0][0] {
		t.Fatal("CaptureRows aliased backing row slice")
	}

	// Keep pushdown on datid (slot 0) and datname (slot 1).
	keepIn := in
	keepIn.Keep = pgcatalog.Keep{Column: 0, Test: func(v sqltype.Value) bool {
		oid, _ := v.OID()
		return ids.OID(oid) == dbOID
	}}
	filtered, err := produce(keepIn)
	if err != nil || len(filtered) != 1 {
		t.Fatalf("datid keep pushdown: len=%d err=%v", len(filtered), err)
	}
	keepIn.Keep = pgcatalog.Keep{Column: 1, Test: func(sqltype.Value) bool { return false }}
	filtered, err = produce(keepIn)
	if err != nil || len(filtered) != 0 {
		t.Fatalf("datname keep pushdown: len=%d err=%v", len(filtered), err)
	}

	// Authority and descriptor rejections.
	reject := func(wrong pgcatalog.Input) {
		t.Helper()
		if r, err := produce(wrong); r != nil || err == nil {
			t.Fatalf("invalid authority published: rows=%v err=%v", r, err)
		}
	}
	foreign := engine.New()
	for _, change := range []func(*pgcatalog.Input){
		func(v *pgcatalog.Input) { v.Source = nil },
		func(v *pgcatalog.Input) { v.CatalogOwner = nil },
		func(v *pgcatalog.Input) { v.CatalogOwner = foreign.CatalogRead().CatalogOwner() },
		func(v *pgcatalog.Input) { v.Catalog = catalog.Read{} },
		func(v *pgcatalog.Input) { v.Roles = foreign.RoleStore.Published.Root.Read(authorization.PrincipalRef{}) },
		func(v *pgcatalog.Input) { v.Ref.Epoch++ },
		func(v *pgcatalog.Input) { v.Ref.Address.ObjectID++ },
		func(v *pgcatalog.Input) { copied := *v.Source; v.Source = &copied },
	} {
		wrong := in
		change(&wrong)
		reject(wrong)
	}
	for _, change := range []func(*catalog.Relation){
		func(r *catalog.Relation) { r.Columns = r.Columns[:7] },
		func(r *catalog.Relation) { r.Columns[2].Usage.Collation.ID = 100 },
		func(r *catalog.Relation) { r.Columns[0].Usage.Typmod = 0 },
		func(r *catalog.Relation) { r.Columns[0].Usage.Type = nil },
		func(r *catalog.Relation) { r.Columns[1].Nullable = false },
		func(r *catalog.Relation) { r.Columns[1].DeclaredDimensions = 1 },
	} {
		state, copied := *view.State(), *source
		copied.Columns = append([]catalog.Column(nil), source.Columns...)
		change(&copied)
		state.SetDescriptor(address, &copied)
		wrong := in
		wrong.Catalog, wrong.Source = e.Catalog.Read(&state), &copied
		reject(wrong)
	}

	// Pre-cancelled context produces no partial prefix.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cancelled := in
	cancelled.Context = ctx
	if r, err := produce(cancelled); r != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled producer returned rows=%v err=%v", r, err)
	}
}
