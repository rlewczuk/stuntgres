package core_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
)

func TestCatalogDependencyReplayBounded(t *testing.T) {
	for _, n := range []int{1, 128} {
		t.Run(fmt.Sprintf("unrelated_%d", n), func(t *testing.T) {
			e := engine.New()
			owner, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
			for i := range n {
				enginetest.SessionSQL(t, peer, fmt.Sprintf("CREATE TABLE replay_inventory_%d (v integer)", i))
			}
			original := e.CatalogRead().CaptureDescriptorVersion()
			tx := enginetest.TransactionBegin(t, owner)
			var targets []ids.ObjectAddress
			for i := range 8 {
				name := fmt.Sprintf("replay_alter_%d", i)
				enginetest.SessionSQL(t, owner, "CREATE TABLE "+name+" (id integer, marker integer)")
				private := dependencyReplayPrivate(e, owner.Transactions.Journal())
				ref := enginetest.CatalogRef(t, e, private, name)
				target := ref.Address
				target.SubID = private.MustRelation(ref.Address).Attributes[1]
				targets = append(targets, target)
				enginetest.SessionSQL(t, owner, "ALTER TABLE "+name+" DROP COLUMN marker")
			}
			retained := owner.Transactions.Journal().Clone()
			if len(retained.Dependencies) != len(targets) {
				t.Fatalf("ALTER observations = %d, want %d", len(retained.Dependencies), len(targets))
			}

			winner := enginetest.TransactionBegin(t, peer)
			enginetest.SessionSQL(t, peer, "CREATE SCHEMA replay_peer")
			if !enginetest.TransactionEnd(t, peer, winner, true).Committed {
				t.Fatal("peer did not commit")
			}
			current := e.CatalogRead()
			peerKeys := current.Lookup(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "replay_peer"})
			if len(peerKeys) != 1 || original.Matches(current) {
				t.Fatal("peer did not advance the committed descriptor inventory")
			}
			for i, observation := range retained.Dependencies {
				if observation.Base() != original || !slices.Equal(slices.Collect(observation.Targets()), targets[i:i+1]) {
					t.Fatalf("ALTER %d did not retain the committed grant and its retired attribute", i)
				}
				// The util walker test bounds comparisons, not just output. Here
				// both inventories feed the same stale grant and one real delta.
				dependencyReplayDelta(t, observation.Base(), current, peerKeys...)
			}
			enginetest.SessionSQL(t, owner, "CREATE TABLE replay_adopted (v integer)")
			adopted := owner.Transactions.Journal()
			if reflect.DeepEqual(adopted.Dependencies, retained.Dependencies) {
				t.Fatal("successful stage did not retain the nonempty committed-owner delta")
			}
			for i, observation := range adopted.Dependencies {
				if observation.Base() != retained.Dependencies[i].Base() {
					t.Fatalf("owner receipt replaced observation %d's original base", i)
				}
			}
			if !enginetest.TransactionEnd(t, owner, tx, true).Committed {
				t.Fatal("owner did not commit the replayed overlay")
			}
			published := e.CatalogRead()
			if published.Get(peerKeys[0]) != current.Get(peerKeys[0]) {
				t.Fatal("owner publication overwrote the peer descriptor")
			}
			for _, target := range targets {
				address := target
				address.SubID = 0
				relation := published.MustRelation(address)
				if relation.HasAttribute(target.SubID) || len(relation.Columns) != 1 {
					t.Fatalf("private ALTER was not published: %s", relation.Name())
				}
			}
			enginetest.CatalogRef(t, e, published, "replay_adopted")
		})
	}
}

func TestCatalogDependencyReplayAuthority(t *testing.T) {
	t.Run("receipt_ownership", func(t *testing.T) {
		e := engine.New()
		owner, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, peer, "CREATE SEQUENCE replay_seq")
		tx := enginetest.TransactionBegin(t, owner)
		base, _ := dependencyReplayDrop(t, e, owner)
		committed := e.CatalogRead()
		enginetest.SessionSQL(t, owner, "SAVEPOINT replay_mark")
		parent := owner.Transactions.Journal()
		before := parent.Clone()

		rejected, err := dependencyReplayVeto(t, e, owner)
		if err == nil || err.Error() != "stuntgres: authorization changed before publication" {
			t.Fatalf("post-preflight authorization veto = %v", err)
		}
		if !reflect.DeepEqual(rejected.Dependencies, before.Dependencies) || !reflect.DeepEqual(parent.Dependencies, before.Dependencies) {
			t.Fatal("rejected admission retained an empty-delta certificate")
		}
		enginetest.SessionSQL(t, owner, "ROLLBACK TO replay_mark")
		if owner.Transactions.Journal() != parent {
			t.Fatal("rollback after rejection did not restore the marked journal")
		}

		enginetest.SessionSQL(t, owner, "CREATE TABLE replay_child (v integer)")
		child := owner.Transactions.Journal()
		if child == parent || reflect.DeepEqual(child.Dependencies, before.Dependencies) || !reflect.DeepEqual(parent.Dependencies, before.Dependencies) || child.Dependencies[0].Base() != base {
			t.Fatal("successful adoption did not retain a certificate on only its new observation value")
		}
		childRead := dependencyReplayPrivate(e, child)
		childRef := enginetest.CatalogRef(t, e, childRead, "replay_child")
		childProof := child.Clone()
		enginetest.SessionSQL(t, owner, "ROLLBACK TO replay_mark")
		if owner.Transactions.Journal() != parent || dependencyReplayPrivate(e, parent).Get(childRef.Address) != nil || !reflect.DeepEqual(parent.Dependencies, before.Dependencies) || !reflect.DeepEqual(child.Dependencies, childProof.Dependencies) {
			t.Fatal("rollback crossed the parent/child catalog or observation boundary")
		}
		enginetest.SessionSQL(t, owner, "RELEASE replay_mark")
		if enginetest.TransactionEnd(t, owner, tx, false).Committed || e.CatalogRead().State() != committed.State() {
			t.Fatal("full rollback published an overlay")
		}

		// Reuse the exact immutable descriptor backing under a different
		// owner. Shared backing alone is not proof authority.
		foreign := engine.New().CatalogRead().WithState(committed.State())
		checked := committed.CaptureDescriptorVersion()
		if checked.Matches(foreign) || base.SameAuthority(foreign) {
			t.Fatal("foreign owner authenticated another database's backing")
		}
		dependencyReplayDelta(t, base, foreign)
		if err := engine.Reset(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		if _, err := core.EnginePreparePrivateCatalog(e, t.Context(), child, committed.Epoch()); !errors.Is(err, ids.ErrCatalogReplaced) || base.SameAuthority(e.CatalogRead()) {
			t.Fatalf("replacement authenticated the retained observation or journal: %v", err)
		}
		if !reflect.DeepEqual(child.Dependencies, childProof.Dependencies) {
			t.Fatal("replacement mutated the retained child proof")
		}
	})

	t.Run("candidate_provider", func(t *testing.T) {
		e := engine.New()
		owner, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, peer, "CREATE FUNCTION replay_handler() RETURNS integer RETURN 1")
		original := e.CatalogRead()
		var handler ids.ObjectAddress
		for address, p := range catalog.OfKind[*catalog.Procedure](original.Descriptors()) {
			if p.Name() == "replay_handler" {
				handler = address
				break
			}
		}
		if handler == (ids.ObjectAddress{}) {
			t.Fatal("missing retiring function")
		}
		tx := enginetest.TransactionBegin(t, owner)
		enginetest.SessionSQL(t, owner, "DROP FUNCTION replay_handler()")
		enginetest.SessionSQL(t, peer, "CREATE TABLE replay_method_user (v integer)")
		enginetest.SessionSQL(t, owner, "CREATE SCHEMA replay_after_peer")
		journal := owner.Transactions.Journal().Clone()
		if !slices.ContainsFunc(journal.Dependencies, func(observation session.DependencyObservation) bool {
			return slices.Contains(slices.Collect(observation.Targets()), handler)
		}) {
			t.Fatal("DROP FUNCTION did not record its retirement")
		}
		current := e.CatalogRead()
		ref := enginetest.CatalogRef(t, e, current, "replay_method_user")
		user := current.MustRelation(ref.Address)
		method, ok := current.AccessMethod(user.TableMethod)
		candidate := dependencyReplayPrivate(e, journal)
		if !ok || original.Get(method.Address()) != method || original.Get(ref.Address) != nil || candidate.Get(ref.Address) != user || candidate.Get(handler) != nil {
			t.Fatal("incorrect eligible owner or handler baseline")
		}
		// The committed relation is eligible but unchanged in this candidate.
		// Only its access-method provider differs since the successful replay.
		// This dependency-only probe is not a request to publish the handler.
		changed := *method
		changed.ObjectRevision++
		changed.Handler = handler.ObjectID
		state := catalog.CloneState(candidate.State())
		state.SetDescriptor(method.Address(), &changed)
		if err := core.CatalogDependencyPreflight(current, candidate.WithState(state), journal.Dependencies, journal.Originals); err != (catalog.Conflict{}) {
			t.Fatalf("replay ignored changed candidate handler with the same committed inventory: %v", err)
		}
		enginetest.TransactionEnd(t, owner, tx, false)
	})

	t.Run("nil_committed_descriptor", func(t *testing.T) {
		e := engine.New()
		peer := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, peer, "CREATE SEQUENCE replay_nil_seq")
		enginetest.SessionSQL(t, peer, "CREATE TABLE replay_nil_source (v bigint DEFAULT nextval('replay_nil_seq'))")
		candidate := e.CatalogRead()
		target := enginetest.CatalogRef(t, e, candidate, "replay_nil_seq").Address
		source := enginetest.CatalogRef(t, e, candidate, "replay_nil_source").Address

		absent := catalog.CloneState(candidate.State())
		absent.RemoveDescriptor(source)
		presentNil := catalog.CloneState(absent)
		presentNil.SetDescriptor(source, nil)
		committed := candidate.WithState(presentNil)
		local := candidate.WithState(absent).CaptureDescriptorVersion()
		foreign := engine.New().CatalogRead().WithState(absent).CaptureDescriptorVersion()
		if !local.SameAuthority(committed) || foreign.SameAuthority(committed) {
			t.Fatal("fixture did not distinguish sparse reconciliation from fallback")
		}
		for _, base := range []catalog.DescriptorVersion{local, foreign} {
			obs := []session.DependencyObservation{session.NewDependencyObservation(base, []ids.ObjectAddress{target})}
			dependencyReplayDelta(t, base, committed)
			if err := core.CatalogDependencyPreflight(committed, candidate, obs, nil); err != nil {
				t.Fatalf("nil versus absent made the candidate-only owner eligible: %v", err)
			}
		}
		// An actual predecessor replaced with nil is still a descriptor change:
		// the candidate override must be checked in that case.
		previous := candidate.CaptureDescriptorVersion()
		obs := []session.DependencyObservation{session.NewDependencyObservation(previous, []ids.ObjectAddress{target})}
		dependencyReplayDelta(t, previous, committed, source)
		if err := core.CatalogDependencyPreflight(committed, candidate, obs, nil); err != (catalog.Conflict{}) {
			t.Fatalf("replacing a real predecessor with nil lost the candidate conflict: %v", err)
		}
	})
}

func TestCatalogDependencyReplayPublication(t *testing.T) {
	e := engine.New()
	owner, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, peer, "CREATE SEQUENCE replay_seq")
	enginetest.SessionSQL(t, peer, "CREATE TABLE replay_source (v bigint DEFAULT nextval('replay_seq'))")
	enginetest.SessionSQL(t, peer, "CREATE TABLE replay_live (v integer)")
	enginetest.SessionSQL(t, peer, "INSERT INTO replay_live VALUES (7)")
	committed := e.CatalogRead()
	source := enginetest.CatalogRef(t, e, committed, "replay_source").Address
	live := enginetest.CatalogRef(t, e, committed, "replay_live").Address
	definition := committed.MustRelation(source)
	enginetest.SessionSQL(t, peer, "ALTER TABLE replay_source ALTER COLUMN v DROP DEFAULT")

	tx := enginetest.TransactionBegin(t, owner)
	base, target := dependencyReplayDrop(t, e, owner)
	entry := owner.Transactions.Journal().Clone()
	enginetest.SessionSQL(t, owner, "CREATE TABLE replay_adopted (v integer)")
	enginetest.SessionSQL(t, owner, "INSERT INTO replay_live VALUES (99)")
	journal := owner.Transactions.Journal()
	accepted := journal.Clone()
	if reflect.DeepEqual(accepted.Dependencies, entry.Dependencies) {
		t.Fatal("late-dependent fixture did not first retain a successful empty-delta proof")
	}
	if dependencyReplayPrivate(e, journal).Get(target) != nil {
		t.Fatal("owner did not stage the retirement")
	}

	// Ordinary DDL can wait on the DROP's sequence lock. Install the same
	// previously bound default via its real descriptor validation/publication
	// seam, while the sequence is still a valid committed provider.
	before := e.CatalogRead()
	old := before.MustRelation(source)
	late := *old
	late.ObjectRevision++
	late.ColumnMeta = definition.ColumnMeta
	if table.DefaultDepends(old, target) || !table.DefaultDepends(&late, target) {
		t.Fatal("fixture did not introduce a real previously bound dependency")
	}
	stage := e.BeginCatalogStage(before)
	defer e.DiscardCatalogStage(stage)
	if err := stage.Replace(&late); err != nil {
		t.Fatal(err)
	}
	prepared, err := e.ValidateCatalogStage(t.Context(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := enginetest.PublishCatalog(e, prepared, core.PublishToken{Epoch: before.Epoch()}); err != nil {
		t.Fatal(err)
	}
	current := e.CatalogRead()
	dependencyReplayDelta(t, base, current, source)
	liveStore := e.Storage.Relations[live]
	candidate := journal.Clone()
	e.Mu.Lock()
	err = e.CatalogPreflightLocked(candidate)
	e.Mu.Unlock()
	if err != (catalog.Conflict{}) || !reflect.DeepEqual(candidate.Dependencies, accepted.Dependencies) {
		t.Fatalf("statement preflight accepted a late default or advanced the receipt: %v", err)
	}

	op := enginetest.TransactionOperation(t, owner)
	result, err := e.Commit(op, tx)
	op.Done()
	if err != (catalog.Conflict{}) || result.Committed || owner.TransactionState() != session.TxIdle || owner.Transactions.Journal() != nil {
		t.Fatalf("late dependency did not reject and dispose final commit: committed=%v err=%v", result.Committed, err)
	}
	if e.CatalogRead().State() != current.State() || current.Get(source) != &late || current.Get(target) != before.Get(target) || e.Storage.Relations[live] != liveStore || !reflect.DeepEqual(journal.Dependencies, accepted.Dependencies) {
		t.Fatal("failed commit changed the published roots or advanced the retained observation")
	}
	enginetest.TransactionRows(t, peer, "SELECT v FROM replay_live", 7)
}

func dependencyReplayPrivate(e *core.Engine, journal *session.Journal) catalog.Read {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return e.PrivateCatalogLocked(journal)
}

func dependencyReplayDrop(t *testing.T, e *core.Engine, owner *session.Session) (catalog.DescriptorVersion, ids.ObjectAddress) {
	t.Helper()
	enginetest.SessionSQL(t, owner, "CREATE SCHEMA replay_local")
	private := dependencyReplayPrivate(e, owner.Transactions.Journal())
	committed := e.CatalogRead()
	target := enginetest.CatalogRef(t, e, private, "replay_seq").Address
	enginetest.SessionSQL(t, owner, "DROP SEQUENCE replay_seq")
	observations := owner.Transactions.Journal().Dependencies
	if len(observations) != 1 {
		t.Fatalf("sequence retirement observations = %d, want 1", len(observations))
	}
	observation := observations[0]
	base := observation.Base()
	// The sequence DROP records its explicit target, then the stage removal.
	if base != private.CaptureDescriptorVersion() || !base.SameAuthority(committed) || base.Matches(committed) || !slices.Equal(slices.Collect(observation.Targets()), []ids.ObjectAddress{target, target}) {
		t.Fatal("sequence DROP did not retain the actual distinct private base and ordered targets")
	}
	dependencyReplayDelta(t, base, committed)
	return base, target
}

func dependencyReplayDelta(t *testing.T, base catalog.DescriptorVersion, current catalog.Read, want ...ids.ObjectAddress) {
	t.Helper()
	var got []ids.ObjectAddress
	for address, descriptor := range base.ChangedDescriptors(current) {
		if current.Get(address) != descriptor || base.Get(address) == descriptor {
			t.Fatalf("not an eligible committed descriptor: %v", address)
		}
		got = append(got, address)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("eligible owners = %v, want %v", got, want)
	}
}

func dependencyReplayVeto(t *testing.T, e *core.Engine, owner *session.Session) (*session.Journal, error) {
	t.Helper()
	op := enginetest.TransactionOperation(t, owner)
	defer op.Done()
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	finished := false
	defer func() {
		if !finished {
			_ = scope.Finish(errors.New("catalog replay fixture did not finish"))
		}
	}()
	if err := scope.Gate(enginetest.Statement(t, "CREATE SCHEMA replay_rejected")); err != nil {
		t.Fatal(err)
	}
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	stage := e.BeginAuthorizedCatalogStage(auth, owner)
	defer e.DiscardCatalogStage(stage)
	address := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: enginetest.CatalogUnitOID(t, e)}
	if err := stage.Create(&catalog.Namespace{ObjectAddress: address, ObjectName: "replay_rejected", ObjectRevision: 1, Owner: auth.State.CurrentUser}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ValidateCatalogStage(op.Context(), stage); err != nil {
		t.Fatal(err)
	}
	stage.Authorization.Revision++
	prior := scope.PendingCatalog()
	candidate := prior.Clone()
	err = e.StageCatalogOverlay(scope, stage, candidate)
	if err != nil && scope.PendingCatalog() != prior {
		t.Fatal("rejected stage replaced its entry journal")
	}
	finished = true
	return candidate, scope.Finish(err)
}
