package core_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
)

// TestPublishedCatalogTypeProviderScope checks which descriptors publication
// validates for current type generations. A stage that replaces an existing
// type is checked against every descriptor, so an unchanged user of the old
// generation is rejected; a stage that adds or changes other descriptors is
// checked on its staged descriptors only.
func TestPublishedCatalogTypeProviderScope(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE TYPE pair AS (a INT, b INT)")
	enginetest.Run(t, e, "CREATE TABLE holder(p pair)")
	read := e.CatalogRead()
	current := read.State()
	holder := read.MustRelation(enginetest.RoleTableRef(t, e, "holder").Address)
	pair := read.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(holder.Columns[0].Usage.Type.ID())})
	// A distinct generation of pair: same identity, another descriptor.
	generation := *pair.SQLType
	replaced := *pair
	replaced.SQLType = &generation
	validate := func(staged ...catalog.Descriptor) error {
		t.Helper()
		stage := e.BeginCatalogStage(read)
		for _, d := range staged {
			stage.UpdateDescriptor(d)
		}
		return core.ValidatePublishedCatalog(e, current, stage.ApplyTo(current), stage)
	}
	conflict := func(err error) bool { return errors.As(err, &catalog.Conflict{}) }

	if err := validate(&replaced); !conflict(err) {
		t.Fatal("replaced type left an unchanged user on its old generation", err)
	}
	stale := *holder
	stale.Columns = slices.Clone(holder.Columns)
	stale.Columns[0].Usage.Type = &generation
	if err := validate(&stale); !conflict(err) {
		t.Fatal("staged relation names a type generation the catalog does not hold", err)
	}
	same := *holder
	if err := validate(&same); err != nil {
		t.Fatal(err)
	}
}

func TestValidateCatalogStageSecurityLabelScope(t *testing.T) {
	e := sepgsqlPhaseEngine(t)
	enginetest.Run(t, e, "CREATE TABLE sec_scope_keep(v integer)")
	enginetest.Run(t, e, "CREATE TABLE sec_scope_drop(v integer)")

	read := e.CatalogRead()
	keepRef := enginetest.RoleTableRef(t, e, "sec_scope_keep")
	dropRef := enginetest.RoleTableRef(t, e, "sec_scope_drop")
	dropRel := read.MustRelation(dropRef.Address)

	keepKey := catalog.SecurityLabelKey{Object: keepRef.Address, Provider: "selinux"}
	validRecord := &catalog.SecurityLabelRecord{Label: "S", PolicyID: "phase-owner", PolicyVersion: "1"}
	invalidRecord := &catalog.SecurityLabelRecord{Label: "INVALID_CTX", PolicyID: "phase-owner", PolicyVersion: "1"}

	// Label-only stage with an invalid label change must be rejected.
	invalidStage := e.BeginCatalogStage(read)
	invalidStage.RecordSecurityLabel(keepKey, invalidRecord)
	if _, err := e.ValidateCatalogStage(context.Background(), invalidStage); err == nil {
		t.Fatal("label-only stage accepted invalid security label")
	}

	// Label-only stage with a valid label change must pass.
	validStage := e.BeginCatalogStage(read)
	validStage.RecordSecurityLabel(keepKey, validRecord)
	if _, err := e.ValidateCatalogStage(context.Background(), validStage); err != nil {
		t.Fatalf("label-only stage rejected valid security label: %v", err)
	}

	// Stage with a descriptor removal and a label change must still run full
	// ValidateSecurityLabels and reject a dangling label on the removed relation.
	removalStage := e.BeginCatalogStage(read)
	removalStage.RecordRawRemoval(dropRef, dropRel)
	removalStage.RecordSecurityLabel(keepKey, validRecord)
	if _, err := e.ValidateCatalogStage(context.Background(), removalStage); err == nil {
		t.Fatal("stage with descriptor removal accepted dangling security label")
	}
}
