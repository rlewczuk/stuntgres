package core_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
)

func temporaryProjectionFixture(t *testing.T) (*core.Engine, *session.Session, *catalog.Relation, *catalog.Relation, *catalog.Relation) {
	t.Helper()
	return temporaryProjectionFixtureWithIndexExpression(t, "z+0")
}

func temporaryProjectionFixtureWithIndexExpression(t *testing.T, expression string) (*core.Engine, *session.Session, *catalog.Relation, *catalog.Relation, *catalog.Relation) {
	t.Helper()
	e := engine.New()
	owner := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		"CREATE TEMP TABLE shape_provider(v INT)",
		"CREATE TABLE public.shape_survivor(a INT,g BOOL GENERATED ALWAYS AS('shape_provider'::regclass IS NOT NULL) STORED,z INT)",
		"CREATE INDEX shape_external ON public.shape_survivor(('shape_provider'::regclass IS NOT NULL))",
		"CREATE INDEX shape_z_expr ON public.shape_survivor((" + expression + "))",
		"INSERT INTO public.shape_survivor(a,z) VALUES(7,9)",
	} {
		enginetest.SessionSQL(t, owner, q)
	}
	var provider, survivor, index *catalog.Relation
	for _, d := range e.Catalog.State.Descriptors() {
		if r, ok := d.(*catalog.Relation); ok {
			switch r.Name() {
			case "shape_provider":
				provider = r
			case "shape_survivor":
				survivor = r
			case "shape_z_expr":
				index = r
			}
		}
	}
	if provider == nil || survivor == nil || index == nil || len(survivor.ColumnMeta.Generations) != 1 || e.Storage.IndexRoots[index.Address()] == nil {
		t.Fatal("missing genuine generated/index fixture")
	}
	return e, owner, provider, survivor, index
}

func temporaryProjectionStage(t *testing.T, e *core.Engine, provider *catalog.Relation) (*core.CatalogStage, *core.TemporarySessionIndexes) {
	t.Helper()
	stage := e.BeginCatalogStage(e.CatalogRead())
	core.SetStageTerminalCleanup(stage, true)
	ref := e.Catalog.Domain.Ref(stage.Base.Epoch(), provider.Address())
	if err := stage.Remove(ref); err != nil {
		t.Fatal(err)
	}
	if err := core.StageExpressionDependencies(context.Background(), stage, []ids.ObjectAddress{provider.Address()}, parser.DropCascade, nil, nil, nil, ids.ObjectAddress{}); err != nil {
		t.Fatal(err)
	}
	indexes, err := core.EnginePrepareTemporarySessionIndexes(e, stage)
	if err != nil {
		t.Fatal(err)
	}
	return stage, indexes
}

func temporaryProjectionInstall(e *core.Engine, owner *session.Session, provider *catalog.Relation, stage *core.CatalogStage, indexes *core.TemporarySessionIndexes) (bool, error) {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return core.EngineInstallTemporarySessionStageLocked(e, owner, stage, []ids.ObjectAddress{provider.Namespace()}, indexes)
}

func TestTemporaryTableTerminalShapePredecessors(t *testing.T) {
	for _, mode := range []string{"CurrentRows", "AffectedIndexRoot", "UnrelatedRoot"} {
		t.Run(mode, func(t *testing.T) {
			e, owner, provider, survivor, idx := temporaryProjectionFixture(t)
			oldRows := e.Storage.Relations[survivor.Address()].Versions
			stage, indexes := temporaryProjectionStage(t, e, provider)
			captured := e.Catalog.State
			var unrelated ids.ObjectAddress
			var unrelatedRoot *storage.IndexRoot
			switch mode {
			case "CurrentRows":
				enginetest.SessionSQL(t, owner, "INSERT INTO public.shape_survivor(a,z) VALUES(11,13)")
			case "AffectedIndexRoot":
				root, err := index.BuildIndexRoot(&exec.Context{EvalStatement: exec.EvalStatement{Catalog: operatorFamilyTestRead(), Context: context.Background()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1}}, survivor, idx.SQLIndex, e.Storage.Relations[survivor.Address()], nil)
				if err != nil {
					t.Fatal(err)
				}
				e.Mu.Lock()
				e.Storage.InstallIndexRootLocked(idx.Address(), root)
				e.Mu.Unlock()
			case "UnrelatedRoot":
				enginetest.SessionSQL(t, owner, "CREATE TABLE public.shape_unrelated(v INT)")
				enginetest.SessionSQL(t, owner, "CREATE INDEX shape_unrelated_v ON public.shape_unrelated(v)")
				// Reprepare after its catalog creation, then only its row/index publication.
				e.DiscardCatalogStage(stage)
				stage, indexes = temporaryProjectionStage(t, e, provider)
				captured = e.Catalog.State
				enginetest.SessionSQL(t, owner, "INSERT INTO public.shape_unrelated VALUES(99)")
				for address, d := range e.Catalog.State.Descriptors() {
					if d.Name() == "shape_unrelated_v" {
						unrelated = address
					}
				}
				unrelatedRoot = e.Storage.IndexRoots[unrelated]
			}
			if e.Catalog.State != captured {
				t.Fatal("fixture changed catalog for a row/root-only fence")
			}
			installed, err := temporaryProjectionInstall(e, owner, provider, stage, indexes)
			if err != nil || installed != (mode == "UnrelatedRoot") {
				t.Fatal("terminal predecessor decision", mode, installed, err)
			}
			if !installed {
				if e.Catalog.State != captured || e.Catalog.State.Get(survivor.Address()) != survivor || e.Catalog.State.Get(provider.Address()) != provider {
					t.Fatal("stale shape mutated catalog")
				}
				e.DiscardCatalogStage(stage)
				stage, indexes = temporaryProjectionStage(t, e, provider)
				installed, err = temporaryProjectionInstall(e, owner, provider, stage, indexes)
				if err != nil || !installed {
					t.Fatal("reprepared shape failed", err)
				}
			}
			next := e.Catalog.State.MustRelation(survivor.Address())
			rows := e.Storage.Relations[survivor.Address()].Versions
			if len(next.Columns) != 2 || next.Columns[1].Name != "z" || len(next.ColumnMeta.Generations) != 0 || len(oldRows) != 1 || len(oldRows[0].Values) != 3 {
				t.Fatal("shape/snapshot incoherent")
			}
			v, er := rows[0].Values[1].Integer()
			if er != nil || v != 9 {
				t.Fatal("projected z", v, er)
			}
			if mode == "CurrentRows" {
				v, er = rows[1].Values[1].Integer()
				if er != nil || v != 13 {
					t.Fatal("row-only retry lost newest row", v, er)
				}
			}
			if mode == "UnrelatedRoot" && e.Storage.IndexRoots[unrelated] != unrelatedRoot {
				t.Fatal("unrelated row/index publication overwritten")
			}
			if e.Storage.IndexRoots[idx.Address()] == core.TemporarySessionIndexesPrevious(indexes)[idx.Address()] {
				t.Fatal("affected dense-slot index root reused")
			}
			e.DiscardCatalogStage(stage)
		})
	}
}

func TestTemporaryTableTerminalCombinedMaximum(t *testing.T) {
	e, owner, provider, survivor, idx := temporaryProjectionFixture(t)
	original := e.Catalog.State
	originalStore := e.Storage.Relations[survivor.Address()]
	retained := originalStore.Versions
	maximum := *survivor
	maximum.ObjectRevision = ids.DefinitionRevision(^uint64(0))
	maximumIndex := *idx
	maximumIndex.ObjectRevision = ids.DefinitionRevision(^uint64(0))
	maximumStore := *originalStore
	maximumStore.Generation = ^uint64(0)
	e.Catalog.PublishLocked(catalog.CloneState(original))
	e.Catalog.State.SetDescriptor(survivor.Address(), &maximum)
	e.Catalog.State.SetDescriptor(idx.Address(), &maximumIndex)
	e.Mu.Lock()
	e.Storage.InstallRelationLocked(survivor.Address(), &maximumStore)
	e.Mu.Unlock()
	t.Cleanup(func() {
		if e.Catalog.State.Get(provider.Address()) != nil {
			e.Catalog.PublishLocked(original)
			e.Mu.Lock()
			e.Storage.InstallRelationLocked(survivor.Address(), originalStore)
			e.Mu.Unlock()
		}
	})
	stage, indexes := temporaryProjectionStage(t, e, provider)
	projected := stage.RowShapes[survivor.Address()].Replacement
	next := stage.Get(survivor.Address()).(*catalog.Relation)
	nextIndex := stage.Get(idx.Address()).(*catalog.Relation)
	if next == &maximum || next.Revision() != maximum.Revision() || nextIndex == &maximumIndex || nextIndex.Revision() != maximumIndex.Revision() || projected == &maximumStore || projected.Generation != maximumStore.Generation || projected.Ends != maximumStore.Ends || storage.SameVersionRoot(projected.Versions, retained) {
		t.Fatal("terminal maxima require fresh descriptor/store/vector and unchanged history")
	}
	oldRoot := core.TemporarySessionIndexesPrevious(indexes)[idx.Address()]
	if core.TemporarySessionIndexesRoots(indexes)[idx.Address()] == oldRoot {
		t.Fatal("maximum index root reused")
	}
	// A real changed root invalidates the prepared attempt even at equal maxima.
	changedRoot, err := index.BuildIndexRoot(&exec.Context{EvalStatement: exec.EvalStatement{Catalog: operatorFamilyTestRead(), Context: context.Background()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1}}, &maximum, maximumIndex.SQLIndex, &maximumStore, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Mu.Lock()
	e.Storage.InstallIndexRootLocked(idx.Address(), changedRoot)
	e.Mu.Unlock()
	installed, err := temporaryProjectionInstall(e, owner, provider, stage, indexes)
	if err != nil || installed {
		t.Fatal("maximum stale index attempt installed", installed, err)
	}
	e.Mu.Lock()
	e.Storage.InstallIndexRootLocked(idx.Address(), oldRoot)
	e.Mu.Unlock()
	installed, err = temporaryProjectionInstall(e, owner, provider, stage, indexes)
	if err != nil || !installed {
		t.Fatal("maximum full-stage install", installed, err)
	}
	if e.Catalog.NextRevision() != maximum.Revision() || len(retained[0].Values) != 3 || len(e.Storage.Relations[survivor.Address()].Versions[0].Values) != 2 {
		t.Fatal("maximum frontier/retained shape")
	}
	root := e.Storage.IndexRoots[idx.Address()]
	if len(root.Entries) != 1 || len(root.Entries[0].Keys) != 1 {
		t.Fatal("maximum rebuilt index entries")
	}
	key, er := root.Entries[0].Keys[0].Integer()
	if er != nil || key != 9 {
		t.Fatal("maximum dense-slot index key", key, er)
	}
	value, er := e.Storage.Relations[survivor.Address()].Versions[0].Values[1].Integer()
	if er != nil || value != 9 {
		t.Fatal("maximum projected z", value, er)
	}
	if len(maximum.ColumnMeta.Generations) != 1 || len(survivor.ColumnMeta.Generations) != 1 {
		t.Fatal("captured generation mutated")
	}
	e.DiscardCatalogStage(stage)
}

func TestTemporaryTablePrivateProjectionRoots(t *testing.T) {
	e := engine.New()
	owner := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, owner, "BEGIN ISOLATION LEVEL REPEATABLE READ")
	enginetest.SessionSQL(t, owner, "CREATE TEMP TABLE private_shape_provider(v INT)")
	enginetest.SessionSQL(t, owner, "CREATE TEMP TABLE private_shape(a INT,g BOOL GENERATED ALWAYS AS('private_shape_provider'::regclass IS NOT NULL) STORED,z INT UNIQUE)")
	enginetest.SessionSQL(t, owner, "INSERT INTO private_shape(a,z) VALUES(7,9)")
	before := owner.Transactions.Journal().Clone()
	var address ids.ObjectAddress
	for a, d := range before.Descriptors {
		if relation, ok := d.(*catalog.Relation); ok && relation.Name() == "private_shape" {
			address = a
			break
		}
	}
	originalRows := owner.Transactions.Writes[address]
	enginetest.SessionSQL(t, owner, "SAVEPOINT before_shape")
	enginetest.SessionSQL(t, owner, "DROP TABLE private_shape_provider CASCADE")
	shape := owner.Transactions.Journal().Storage[address]
	if shape.Shape.Original != nil || e.Storage.Relations[address] != nil || len(shape.Relation.Columns) != 2 {
		t.Fatal("invented committed predecessor")
	}
	rows := owner.Transactions.Writes[address]
	if len(rows) != 1 || len(rows[0].Values) != 2 || len(originalRows[0].Values) != 3 || rows[0].Row != originalRows[0].Row || rows[0].Version != originalRows[0].Version || rows[0].Born != originalRows[0].Born {
		t.Fatal("private write shape/identity")
	}
	value, err := rows[0].Values[1].Integer()
	if err != nil || value != 9 {
		t.Fatal("private projected z", value, err)
	}
	enginetest.SessionSQL(t, owner, "ROLLBACK TO before_shape")
	if len(owner.Transactions.Writes[address][0].Values) != 3 || owner.Transactions.Journal().Storage[address].Relation != before.Storage[address].Relation {
		t.Fatal("savepoint shape root not restored")
	}
	enginetest.SessionSQL(t, owner, "ROLLBACK")
}

func TestTemporaryTableOrdinaryShapeOverflow(t *testing.T) {
	for _, counter := range []string{"Table", "Storage", "Index"} {
		t.Run(counter, func(t *testing.T) {
			e, _, provider, survivor, index := temporaryProjectionFixture(t)
			original := e.Catalog.State
			store := e.Storage.Relations[survivor.Address()]
			maximum := *survivor
			maximumIndex := *index
			maximumStore := *store
			e.Catalog.PublishLocked(catalog.CloneState(original))
			switch counter {
			case "Table":
				maximum.ObjectRevision = ids.DefinitionRevision(^uint64(0))
				e.Catalog.State.SetDescriptor(survivor.Address(), &maximum)
			case "Storage":
				maximumStore.Generation = ^uint64(0)
				e.Mu.Lock()
				e.Storage.InstallRelationLocked(survivor.Address(), &maximumStore)
				e.Mu.Unlock()
			case "Index":
				maximumIndex.ObjectRevision = ids.DefinitionRevision(^uint64(0))
				e.Catalog.State.SetDescriptor(index.Address(), &maximumIndex)
			}
			captured := e.Catalog.State
			t.Cleanup(func() {
				if e.Catalog.State.Get(provider.Address()) != nil {
					e.Catalog.PublishLocked(original)
					e.Mu.Lock()
					e.Storage.InstallRelationLocked(survivor.Address(), store)
					e.Mu.Unlock()
				}
			})
			stage := e.BeginCatalogStage(e.CatalogRead())
			err := core.StageExpressionDependencies(context.Background(), stage, []ids.ObjectAddress{provider.Address()}, parser.DropCascade, nil, nil, nil, ids.ObjectAddress{})
			if err == nil {
				e.Mu.Lock()
				err = core.EvolveStageIndexesLocked(stage, ids.ObjectAddress{}, nil)
				e.Mu.Unlock()
			}
			want := map[string]string{"Table": "stuntgres: definition revision exhausted", "Storage": "stuntgres: storage generation exhausted", "Index": "stuntgres: index revision exhausted"}[counter]
			if err == nil || err.Error() != want || e.Catalog.State != captured {
				t.Fatal("ordinary overflow accepted or altered live catalog", counter, err)
			}
			e.DiscardCatalogStage(stage)
		})
	}
}

func TestTemporaryTableTerminalConcurrentIndexFlags(t *testing.T) {
	for _, ready := range []bool{false, true} {
		t.Run(map[bool]string{false: "NotReady", true: "ReadyInvalid"}[ready], func(t *testing.T) {
			e, owner, provider, survivor, index := temporaryProjectionFixture(t)
			changed := *index
			definition := *index.SQLIndex
			definition.Ready, definition.Valid = ready, false
			changed.SQLIndex = &definition
			e.Catalog.PublishLocked(catalog.CloneState(e.Catalog.State))
			e.Catalog.State.SetDescriptor(index.Address(), &changed)
			previous := e.Storage.IndexRoots[index.Address()]
			if !ready {
				e.Mu.Lock()
				e.Storage.RemoveIndexRootLocked(index.Address())
				e.Mu.Unlock()
			}
			stage, indexes := temporaryProjectionStage(t, e, provider)
			installed, err := temporaryProjectionInstall(e, owner, provider, stage, indexes)
			if err != nil || !installed {
				t.Fatal("concurrent flag projection", installed, err)
			}
			next := e.Catalog.State.MustRelation(index.Address())
			if next.SQLIndex.Ready != ready || next.SQLIndex.Valid || next.SQLIndex.Live != definition.Live {
				t.Fatal("shape cleanup healed concurrent flags")
			}
			if ready && (e.Storage.IndexRoots[index.Address()] == nil || e.Storage.IndexRoots[index.Address()] == previous) || !ready && e.Storage.IndexRoots[index.Address()] != nil {
				t.Fatal("concurrent root policy changed")
			}
			if len(e.Storage.Relations[survivor.Address()].Versions[0].Values) != 2 {
				t.Fatal("concurrent survivor not projected")
			}
			e.DiscardCatalogStage(stage)
		})
	}
}

func TestTemporaryTableRetainedOwnerProjection(t *testing.T) {
	e := engine.New()
	owner := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		"CREATE TEMP TABLE shape_provider(v INT)",
		"CREATE TEMP TABLE shape_survivor(a INT,g BOOL GENERATED ALWAYS AS('shape_provider'::regclass IS NOT NULL) STORED,z INT UNIQUE)",
		"CREATE INDEX shape_external ON shape_survivor(('shape_provider'::regclass IS NOT NULL))",
		"CREATE INDEX shape_z_idx ON shape_survivor(z)",
		"INSERT INTO shape_survivor(a,z) VALUES(7,9)",
	} {
		enginetest.SessionSQL(t, owner, q)
	}
	var survivor *catalog.Relation
	for _, descriptor := range e.Catalog.State.Descriptors() {
		if table, ok := descriptor.(*catalog.Relation); ok && table.Name() == "shape_survivor" {
			survivor = table
		}
	}
	enginetest.SessionSQL(t, owner, "INSERT INTO shape_survivor(a,z) VALUES(8,10)")
	frozen := enginetest.SessionSQL(t, owner, "SELECT * FROM shape_survivor ORDER BY a").Rows.(*exec.FinalRows)
	defer frozen.Close()
	original := e.Storage.Relations[survivor.Address()].Versions
	check := func(phase string) {
		t.Helper()
		copy := enginetest.IndependentFinalRows(frozen)
		decoded := enginetest.Tuples(core.Result{Rows: copy})
		if len(decoded) != 2 || decoded[0][1] != true || decoded[0][2] != int64(9) || decoded[1][1] != true || decoded[1][2] != int64(10) {
			t.Fatal(phase, "retained extraction", decoded, frozen.Slots)
		}
		for i, want := range []int64{9, 10} {
			row := frozen.Source.Row(i)
			if len(row) != 3 {
				t.Fatal(phase, "retained source width", len(row))
			}
			generated, err := row[1].Boolean()
			z, zerr := row[2].Integer()
			if err != nil || !generated || zerr != nil || z != want {
				t.Fatal(phase, "retained source", enginetest.Export(row[0]), enginetest.Export(row[1]), enginetest.Export(row[2]), err, zerr)
			}
			if len(original[i].Values) != 3 {
				t.Fatal(phase, "original version mutated")
			}
		}
	}
	check("Captured")
	for _, q := range []string{
		"BEGIN",
		"INSERT INTO shape_survivor(a,z) VALUES(11,13)",
		"UPDATE shape_survivor SET z=z+100 WHERE a=7",
		"DELETE FROM shape_survivor WHERE a=8",
		"SAVEPOINT before_shape",
		"DROP TABLE shape_provider CASCADE",
		"SELECT * FROM shape_survivor ORDER BY a",
		"ROLLBACK TO before_shape",
		"ROLLBACK",
	} {
		result := enginetest.SessionSQL(t, owner, q)
		if result.Rows != nil {
			result.Rows.Close()
		}
		check(q)
	}
}
