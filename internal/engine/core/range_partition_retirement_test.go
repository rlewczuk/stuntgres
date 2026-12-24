package core_test

import (
	"context"
	"maps"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
)

// SQL is fixture construction only: assertions exercise private dependency
// staging, cloned transaction roots and atomic physical installation, not a
// second native copy of the public SQL lifecycle contract.
func rangePartitionRetirementFixture(t *testing.T, s *session.Session, commitFixture bool) {
	t.Helper()
	provider := "CREATE TEMP TABLE rp_retire_provider(v INT)"
	for _, q := range []string{
		provider,
		"INSERT INTO rp_retire_provider VALUES(9)",
		"CREATE SEQUENCE rp_retire_seq",
		"CREATE TABLE rp_retire_root(k REGCLASS,v INT DEFAULT nextval('rp_retire_seq')) PARTITION BY RANGE(COALESCE(k,'rp_retire_provider'::REGCLASS))",
		"ALTER SEQUENCE rp_retire_seq OWNED BY rp_retire_root.v",
		"CREATE TABLE rp_retire_mid PARTITION OF rp_retire_root DEFAULT PARTITION BY RANGE(v)",
		"CREATE TABLE rp_retire_leaf PARTITION OF rp_retire_mid(v UNIQUE) FOR VALUES FROM(MINVALUE) TO(2)",
		"CREATE TABLE rp_retire_other PARTITION OF rp_retire_mid(v UNIQUE) DEFAULT",
		"CREATE INDEX rp_retire_index ON rp_retire_leaf(v)",
		"CREATE INDEX rp_retire_other_index ON rp_retire_other(v)",
		"CREATE SEQUENCE rp_retire_leaf_seq OWNED BY rp_retire_leaf.v",
		"CREATE SEQUENCE rp_retire_other_seq OWNED BY rp_retire_other.v",
		"CREATE VIEW rp_retire_view AS SELECT v FROM rp_retire_root",
	} {
		enginetest.SessionSQL(t, s, q)
	}
	if !commitFixture {
		enginetest.SessionSQL(t, s, "DELETE FROM rp_retire_provider WHERE v=9")
		enginetest.SessionSQL(t, s, "INSERT INTO rp_retire_root(k,v) VALUES(NULL,1),(NULL,2)")
	}
}

func rangePartitionRetirementDescriptors(t *testing.T, view catalog.Read) (*catalog.Relation, *catalog.Relation) {
	t.Helper()
	var provider, root *catalog.Relation
	for _, d := range view.Descriptors() {
		if r, ok := d.(*catalog.Relation); ok {
			switch r.Name() {
			case "rp_retire_provider":
				provider = r
			case "rp_retire_root":
				root = r
			}
		}
	}
	if provider == nil || root == nil || root.Partition == nil || root.Partition.Keys[0].Derived == nil {
		t.Fatal("missing actual provider/expression hierarchy")
	}
	captured := false
	for _, ref := range root.Partition.Keys[0].Derived.Dependencies {
		captured = captured || ref.Address == provider.Address()
	}
	if !captured {
		t.Fatal("bound COALESCE REGCLASS key did not capture its real provider")
	}
	return provider, root
}

func TestRangePartitionRetirementNilScopeStage(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	rangePartitionRetirementFixture(t, s, false)
	base := e.CatalogRead()
	provider, root := rangePartitionRetirementDescriptors(t, base)
	stage := e.BeginCatalogStage(base)
	defer e.DiscardCatalogStage(stage)
	edges, err := core.DomainDependencyClosure(context.Background(), stage, []ids.ObjectAddress{provider.Address()})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, edge := range edges {
		found = found || edge.Address == root.Address() && edge.Relation == root && edge.Address.SubID == 0
	}
	if !found {
		t.Fatal("real closure lacks whole-hierarchy dependency edge")
	}
	drop := core.StageDropProvider(context.Background(), stage, nil, nil, nil)
	dependencies, err := drop.PrepareExpressionDependencies([]ids.ObjectAddress{provider.Address()}, parser.DropCascade, ids.ObjectAddress{})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Remove(e.Catalog.Domain.Ref(base.Epoch(), provider.Address())); err != nil {
		t.Fatal(err)
	}
	if err := drop.ApplyExpressionDependencies(dependencies); err != nil {
		t.Fatal(err)
	}
	if err := drop.ApplyOwnedExpressionDependencies(dependencies); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"rp_retire_provider", "rp_retire_root", "rp_retire_mid", "rp_retire_leaf", "rp_retire_other", "rp_retire_leaf_v_key", "rp_retire_other_v_key", "rp_retire_index", "rp_retire_other_index", "rp_retire_seq", "rp_retire_leaf_seq", "rp_retire_other_seq", "rp_retire_view"} {
		found := false
		for a, d := range base.Descriptors() {
			if d.Name() == name {
				found = true
				if _, removed := stage.Removal(a); !removed {
					t.Fatalf("closure retained %s", name)
				}
			}
		}
		if !found {
			t.Fatalf("fixture omitted %s", name)
		}
	}
	if e.CatalogRead().State() != base.State() {
		t.Fatal("preparation partially published catalog")
	}
	for a := range stage.Removals() {
		if e.CatalogRead().Get(a) != base.Get(a) {
			t.Fatal("staging changed live closure descriptor", a)
		}
	}
}

func TestRangePartitionRetirementCommitPrivateRoots(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	rangePartitionRetirementFixture(t, s, true)
	// Permanent CREATE/index/view utilities are not admitted in a native
	// explicit transaction. Build those owned descriptors outside it, then
	// configure the provider lifetime through the real validated catalog seam.
	committed := e.CatalogRead()
	provider, _ := rangePartitionRetirementDescriptors(t, committed)
	originalAction := provider.OnCommit
	stage := e.BeginCatalogStage(committed)
	defer e.DiscardCatalogStage(stage)
	replacement := *provider
	replacement.OnCommit = parser.OnCommitDrop
	replacement.ObjectRevision++
	if err := stage.Replace(&replacement); err != nil {
		t.Fatal(err)
	}
	enginetest.PublishStage(t, e, stage)
	if committed.Get(provider.Address()) != provider || provider.OnCommit != originalAction {
		t.Fatal("provider lifetime replacement mutated the published predecessor")
	}
	ref := enginetest.TransactionBegin(t, s)
	enginetest.SessionSQL(t, s, "INSERT INTO rp_retire_root(k,v) VALUES(NULL,1),(NULL,2)")
	enginetest.SessionSQL(t, s, "DELETE FROM rp_retire_provider WHERE v=9")
	owner := s.Transactions
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	e.Mu.Lock()
	base := e.PrivateCatalogLocked(owner.Journal())
	e.Mu.Unlock()
	_, _ = rangePartitionRetirementDescriptors(t, base)
	writes, deletes, changes := owner.Writes, owner.Deletes, owner.Journal()
	if deletes[provider.Address()] == nil {
		t.Fatal("fixture has no actual committed-provider deletion root")
	}
	beforeWrites := make(map[ids.ObjectAddress][]storage.RowVersion, len(writes))
	for a, rows := range writes {
		beforeWrites[a] = append([]storage.RowVersion(nil), rows...)
	}
	beforeDeletes := maps.Clone(deletes)
	leafWrites := 0
	for a, rows := range writes {
		if r, ok := base.Relation(a); ok && r.Membership != nil && len(rows) != 0 {
			leafWrites++
		}
	}
	if leafWrites != 2 {
		t.Fatalf("fixture has %d private routed leaf write roots, want two", leafWrites)
	}
	nextWrites, nextDeletes, next, err := core.EnginePrepareTemporaryCommit(e, op, ref, writes, deletes, changes)
	if err != nil {
		t.Fatal(err)
	}
	if next == changes || !reflect.DeepEqual(writes, beforeWrites) || !reflect.DeepEqual(deletes, beforeDeletes) || owner.Journal() != changes {
		t.Fatal("retirement preparation mutated original transaction state")
	}
	removed := make(map[ids.ObjectAddress]bool)
	for a, d := range next.Descriptors {
		if d != nil {
			continue
		}
		removed[a] = true
		if _, exists := nextWrites[a]; exists {
			t.Fatal("removed closure retained private writes", a)
		}
		if _, exists := nextDeletes[a]; exists {
			t.Fatal("removed closure retained private deletes", a)
		}
		if next.Storage[a].Shape.Replacement != nil || next.Generators[a] != nil || index.JournalIndexesOrZero(next).UniqueRoots[a] != nil {
			t.Fatal("removed closure retained staged storage/generator/index", a)
		}
	}
	for a := range writes {
		if !removed[a] {
			t.Fatal("routed leaf was not removed", a)
		}
	}
	op.Done()
	enginetest.TransactionEnd(t, s, ref, true)
	for a := range removed {
		if e.Catalog.State.Get(a) != nil || e.Storage.Relations[a] != nil || e.Storage.IndexRoots[a] != nil || e.Storage.Sequences[a] != nil {
			t.Fatal("outer commit retained closure state", a)
		}
	}
	if owner.Writes != nil || owner.Deletes != nil || owner.Journal() != nil {
		t.Fatal("outer commit retained transaction roots")
	}
}

func TestRangePartitionRetirementPhysicalState(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	peer := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, peer, "CREATE TEMP TABLE rp_retire_peer(v INT UNIQUE)")
	enginetest.SessionSQL(t, peer, "INSERT INTO rp_retire_peer VALUES(91)")
	rangePartitionRetirementFixture(t, s, false)
	base := e.CatalogRead()
	provider, _ := rangePartitionRetirementDescriptors(t, base)
	stage := e.BeginCatalogStage(base)
	defer e.DiscardCatalogStage(stage)
	drop := core.StageDropProvider(context.Background(), stage, nil, nil, nil)
	dependencies, err := drop.PrepareExpressionDependencies([]ids.ObjectAddress{provider.Address()}, parser.DropCascade, ids.ObjectAddress{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drop.ApplyExpressionDependencies(dependencies); err != nil {
		t.Fatal(err)
	}
	if err := drop.ApplyOwnedExpressionDependencies(dependencies); err != nil {
		t.Fatal(err)
	}
	peerDescriptors := make(map[ids.ObjectAddress]catalog.Descriptor)
	peerStorage := make(map[ids.ObjectAddress]*storage.Relation)
	peerIndexes := make(map[ids.ObjectAddress]*storage.IndexRoot)
	for a, d := range base.Descriptors() {
		if ns, ok := base.Namespace(d.Namespace()); ok && ns.Temporary == peer.SessionToken {
			peerDescriptors[a], peerStorage[a], peerIndexes[a] = d, e.Storage.Relations[a], e.Storage.IndexRoots[a]
		}
	}
	s.RequestEnd(session.CleanClose)
	if err := s.WaitEnd(context.Background()); err != nil {
		t.Fatal(err)
	}
	for a := range stage.Removals() {
		if e.Catalog.State.Get(a) != nil || e.Storage.Relations[a] != nil || e.Storage.IndexRoots[a] != nil || e.Storage.Sequences[a] != nil {
			t.Fatal("physical retirement retained closure state", a)
		}
	}
	if e.Catalog.State.Get(provider.Address()) != nil || e.Storage.Relations[provider.Address()] != nil {
		t.Fatal("physical retirement retained provider")
	}
	for a, d := range peerDescriptors {
		if e.Catalog.State.Get(a) != d || e.Storage.Relations[a] != peerStorage[a] || e.Storage.IndexRoots[a] != peerIndexes[a] {
			t.Fatal("physical retirement changed peer authority/storage/index", a)
		}
	}
}
