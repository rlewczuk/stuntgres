package core_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
)

func TestNodeTreeContextTemporaryPublication(t *testing.T) {
	e, owner, provider, survivor, index := temporaryProjectionFixture(t)
	before := e.Catalog.State
	rows, root := e.Storage.Relations[survivor.Address()], e.Storage.IndexRoots[index.Address()]

	canceledStage := e.BeginCatalogStage(e.CatalogRead())
	defer e.DiscardCatalogStage(canceledStage)
	core.SetStageTerminalCleanup(canceledStage, true)
	ref := e.Catalog.Domain.Ref(canceledStage.Base.Epoch(), provider.Address())
	if err := canceledStage.Remove(ref); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := core.StageExpressionDependencies(ctx, canceledStage, []ids.ObjectAddress{provider.Address()}, parser.DropCascade, nil, nil, nil, ids.ObjectAddress{}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled TEMP dependency staging did not reject", err)
	}
	if e.Catalog.State != before || e.Storage.Relations[survivor.Address()] != rows || e.Storage.IndexRoots[index.Address()] != root || e.Catalog.State.Get(provider.Address()) != provider {
		t.Fatal("canceled TEMP staging changed catalog/rows/index predecessor")
	}

	stage, indexes := temporaryProjectionStage(t, e, provider)
	defer e.DiscardCatalogStage(stage)
	installed, err := temporaryProjectionInstall(e, owner, provider, stage, indexes)
	if err != nil || !installed {
		t.Fatal("healthy later publication could not reuse authentic candidate", installed, err)
	}
	if e.Catalog.State.Get(provider.Address()) != nil || len(e.Catalog.State.MustRelation(survivor.Address()).Columns) != 2 {
		t.Fatal("healthy TEMP retirement did not project the generated column")
	}
}
