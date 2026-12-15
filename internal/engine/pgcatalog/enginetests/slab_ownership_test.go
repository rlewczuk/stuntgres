package enginetests_test

import (
	"context"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"
)

func TestSlabBackedProducersRowIsolation(t *testing.T) {
	e := engine.New()
	view := e.CatalogRead()
	roles := e.Roles()
	runtime := core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})

	producers := []struct {
		name string
		oid  ids.OID
	}{
		{"pg_class", 1259},
		{"pg_index", 2610},
		{"pg_attribute", 1249},
		{"pg_depend", 2608},
		{"pg_proc", 1255},
	}

	for _, tc := range producers {
		t.Run(tc.name, func(t *testing.T) {
			produce, ok := pgcatalog.ProducerFor(tc.oid)
			if !ok {
				t.Fatalf("missing registered producer for %s (%d)", tc.name, tc.oid)
			}
			addr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: tc.oid}
			source := view.MustRelation(addr)
			ref := e.Catalog.Domain.Ref(view.Epoch(), addr)

			e.Mu.Lock()
			captured, err := catalogrt.CaptureRows(pgcatalog.Input{
				Context:      context.Background(),
				Catalog:      view,
				Roles:        roles,
				Ref:          ref,
				Source:       source,
				CatalogOwner: view.CatalogOwner(),
				Runtime:      runtime,
			}, produce)
			e.Mu.Unlock()
			if err != nil {
				t.Fatalf("CaptureRows(%s): %v", tc.name, err)
			}
			rows := captured.Anonymous
			if len(rows) < 2 {
				t.Fatalf("%s returned %d rows, want >= 2", tc.name, len(rows))
			}
			for i, row := range rows {
				if cap(row) != len(row) {
					t.Fatalf("%s row %d: cap(row) = %d, want len(row) = %d", tc.name, i, cap(row), len(row))
				}
			}

			row1Copy := append([]sqltype.Value(nil), rows[1]...)
			sentinel := sqltype.Null(source.Columns[0].Usage.Type)
			rows[0][0] = sentinel
			grown := append(rows[0], sentinel)
			if len(grown) != len(rows[0])+1 {
				t.Fatalf("%s: len(grown) = %d, want %d", tc.name, len(grown), len(rows[0])+1)
			}
			if !reflect.DeepEqual(rows[1], row1Copy) {
				t.Fatalf("%s: mutating/appending row 0 corrupted row 1", tc.name)
			}
		})
	}
}
