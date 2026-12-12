package pgcatalog_test

import (
	"context"
	"errors"
	"maps"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
)

func pgStatisticUnitInput(t *testing.T, e *core.Engine, body func(pgcatalog.Input, core.AuthorizationView)) {
	t.Helper()
	op, done, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		t.Fatal(err)
	}
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.StatisticOID}
	d := auth.Catalog.MustRelation(address)
	body(pgcatalog.Input{
		Context:      op.Context(),
		Catalog:      auth.Catalog,
		Roles:        auth.Roles,
		CatalogOwner: auth.CatalogOwner,
		Ref:          auth.Ref(address),
		Source:       d,
		Runtime:      core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e, Auth: auth}),
	}, auth)
}

func assertPGStatisticInvariant(t *testing.T, nilRows bool, err error) {
	t.Helper()
	if !nilRows || err == nil {
		t.Fatal("invalid capture did not fail atomically", nilRows, err)
	}
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		t.Fatal("invariant fabricated SQLSTATE", err)
	}
}

func TestPGStatisticCaptureValidation(t *testing.T) {
	produce, ok := pgcatalog.ProducerFor(pgcatalog.StatisticOID)
	if !ok {
		t.Fatal("pg_statistic producer missing")
	}

	empty := engine.New()
	pgStatisticUnitInput(t, empty, func(in pgcatalog.Input, _ core.AuthorizationView) {
		got, err := catalogrt.CaptureRows(in, produce)
		if err != nil || got == nil || len(got.Anonymous) != 0 || got.Ref != in.Ref {
			t.Fatal("empty capture", got, err)
		}
	})

	foreign := engine.New()
	var foreignInput pgcatalog.Input
	pgStatisticUnitInput(t, foreign, func(in pgcatalog.Input, _ core.AuthorizationView) { foreignInput = in })

	e := engine.New()
	enginetest.Run(t, e, "CREATE TABLE pgs_unit(a int4, b text)")
	enginetest.Run(t, e, "INSERT INTO pgs_unit VALUES (1,'aaaa'),(1,'aaaa'),(2,'bbbb'),(NULL,NULL)")
	enginetest.Run(t, e, "ANALYZE pgs_unit")
	retainedRoles := e.Roles()
	enginetest.Run(t, e, "CREATE ROLE pgs_unit_role")

	var captured *exec.Source
	pgStatisticUnitInput(t, e, func(in pgcatalog.Input, auth core.AuthorizationView) {
		d := in.Source
		descriptors := maps.Collect(in.Catalog.State().Descriptors())
		names := maps.Collect(in.Catalog.State().Names())

		var err error
		captured, err = catalogrt.CaptureRows(in, produce)
		if err != nil || captured == nil || len(captured.Anonymous) != 2 || captured.Ref != in.Ref {
			t.Fatal("populated capture", captured, err)
		}
		for _, row := range captured.Anonymous {
			if len(row) != 31 {
				t.Fatal("row width", len(row))
			}
			for i, v := range row {
				if !v.ValidResult(d.Columns[i].Usage) {
					t.Fatal("invalid column value", i, v)
				}
			}
		}

		cases := []struct {
			name   string
			mutate func(*pgcatalog.Input)
		}{
			{"nil owner", func(b *pgcatalog.Input) { b.CatalogOwner = nil }},
			{"foreign owner", func(b *pgcatalog.Input) { b.CatalogOwner = foreignInput.CatalogOwner }},
			{"foreign domain", func(b *pgcatalog.Input) { b.Ref = foreignInput.CatalogOwner.Domain.Ref(in.Ref.Epoch, in.Ref.Address) }},
			{"stale epoch", func(b *pgcatalog.Input) { b.Ref.Epoch-- }},
			{"wrong class", func(b *pgcatalog.Input) { b.Ref.Address.ClassID = ids.TypeClassID }},
			{"wrong object", func(b *pgcatalog.Input) { b.Ref.Address.ObjectID++ }},
			{"subobject", func(b *pgcatalog.Input) { b.Ref.Address.SubID = 1 }},
			{"missing roles", func(b *pgcatalog.Input) { b.Roles = authorization.Read{} }},
			{"foreign roles", func(b *pgcatalog.Input) { b.Roles = foreignInput.Roles }},
			{"mismatched role root", func(b *pgcatalog.Input) { b.Roles = retainedRoles }},
			{"nil runtime", func(b *pgcatalog.Input) { b.Runtime = nil }},
			{"foreign runtime", func(b *pgcatalog.Input) { b.Runtime = foreignInput.Runtime }},
			{"foreign backing engine", func(b *pgcatalog.Input) {
				b.Runtime = core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: foreign, Auth: auth})
			}},
			{"nil backing engine", func(b *pgcatalog.Input) { b.Runtime = core.NewCatalogRuntime(core.CatalogRuntimeFields{Auth: auth}) }},
			{"mismatched catalog root", func(b *pgcatalog.Input) { b.Catalog = in.Catalog.WithState(catalog.CloneState(in.Catalog.State())) }},
			{"nil source", func(b *pgcatalog.Input) { b.Source = nil }},
			{"unregistered source", func(b *pgcatalog.Input) {
				copyRel := *d
				copyRel.ObjectName = "impostor"
				b.Source = &copyRel
			}},
			{"wrong source address", func(b *pgcatalog.Input) {
				b.Source = in.Catalog.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.ClassOID})
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				bad := in
				tc.mutate(&bad)
				rows, err := catalogrt.CaptureRows(bad, produce)
				assertPGStatisticInvariant(t, rows == nil, err)
			})
		}

		// Canceled context returns ordinary context.Canceled.
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		bad := in
		bad.Context = canceled
		rows, err := catalogrt.CaptureRows(bad, produce)
		assertPGStatisticInvariant(t, rows == nil, err)
		if !errors.Is(err, context.Canceled) {
			t.Fatal("capture lost cancellation", err)
		}

		if !maps.Equal(descriptors, maps.Collect(in.Catalog.State().Descriptors())) || !maps.Equal(names, maps.Collect(in.Catalog.State().Names())) {
			t.Fatal("capture mutated catalog roots")
		}
	})

	// Owned detached rows survive subsequent catalog DDL changes.
	enginetest.Run(t, e, "DROP TABLE pgs_unit")
	if len(captured.Anonymous) != 2 {
		t.Fatal("detached rows lost after DROP TABLE", len(captured.Anonymous))
	}
	for _, row := range captured.Anonymous {
		if _, err := row[0].OID(); err != nil {
			t.Fatal("detached starelid invalid after DROP TABLE", err)
		}
		if _, err := row[1].Integer(); err != nil {
			t.Fatal("detached staattnum invalid after DROP TABLE", err)
		}
	}
}
