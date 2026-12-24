package core_test

import (
	"context"
	"errors"
	"reflect"
	"stuntgres/internal/engine/core"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/parser"
)

func discardUnitScope(t *testing.T, session *session.Session, ctx context.Context, category parser.DiscardCategory) (*session.Operation, *core.StatementScope) {
	t.Helper()
	op, err := session.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := core.EngineOf(session).StartStatement(op)
	if err != nil {
		op.Done()
		t.Fatal(err)
	}
	if err := scope.Gate(&parser.Discard{Category: category}); err != nil {
		scope.Finish(err)
		op.Done()
		t.Fatal(err)
	}
	return op, scope
}

func discardUnitApply(t *testing.T, session *session.Session, category parser.DiscardCategory) {
	t.Helper()
	op, scope := discardUnitScope(t, session, context.Background(), category)
	defer op.Done()
	_, err := core.ScopeExecuteDiscard(scope, &parser.Discard{Category: category}, 0)
	if err := scope.Finish(err); err != nil {
		t.Fatal(err)
	}
}

func TestDiscardOwnerPrecision(t *testing.T) {
	for _, category := range []parser.DiscardCategory{parser.DiscardPlans, parser.DiscardSequences, parser.DiscardAll} {
		t.Run(map[parser.DiscardCategory]string{parser.DiscardPlans: "plans", parser.DiscardSequences: "sequences", parser.DiscardAll: "all"}[category], func(t *testing.T) {
			e := engine.New()
			a, b := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
			address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 90001}
			memory := core.PayloadOf(a).Sequences.DemandLocked(address)
			memory.SetLocked(7, true)
			core.PayloadOf(b).Sequences.DemandLocked(address).SetLocked(8, true)
			core.PayloadOf(a).Sequences.RecordLastLocked(address)
			core.PayloadOf(b).Sequences.RecordLastLocked(address)
			entry := &core.PreparedDefinition{Body: &parser.Select{}}
			core.PayloadOf(a).PreparedSQL.Install("p", entry)
			core.PayloadOf(b).PreparedSQL.Install("p", entry)
			var tx ids.TxRef
			if category != parser.DiscardAll {
				tx = enginetest.TransactionBegin(t, a)
			}
			cursor := core.NewCursor(core.CursorFields{Root: &plan.ProjectNode{}, Authority: &exec.Authority{}})
			core.SetCursorTx(cursor, tx)
			core.PayloadOf(a).Cursors.Entries["c"] = cursor
			resources, serial, ticket, catalog, roles := a.Resources, a.Serial, a.Advisory.Ticket, e.Catalog.State, e.RoleStore.Published
			discardUnitApply(t, a, category)
			if a.Resources != resources || a.Serial != serial || a.Advisory.Ticket != ticket || !a.IsLive() {
				t.Fatal("DISCARD detached or retired physical owners")
			}
			if e.Catalog.State != catalog || e.RoleStore.Published != roles || core.PayloadOf(b).PreparedSQL.Lookup("p") != entry || !currvalIs(core.PayloadOf(b).Sequences.Memory(address), 8) || core.PayloadOf(b).Sequences.Last() != address || b.DiscardPlansGeneration != 0 {
				t.Fatal("DISCARD changed shared/peer state")
			}
			if category == parser.DiscardAll {
				if !preparedRegistryEmpty(core.PayloadOf(a).PreparedSQL) || len(core.PayloadOf(a).Cursors.Entries) != 0 || cursor.Root != nil || core.CursorAuthority(cursor).Host != nil {
					t.Fatal("ALL did not dispose actual registries")
				}
			} else if core.PayloadOf(a).PreparedSQL.Lookup("p") != entry || core.PayloadOf(a).Cursors.Entries["c"] != cursor || cursor.Root == nil {
				t.Fatal("subset deallocated definitions/cursors")
			}
			if category == parser.DiscardPlans {
				if core.PayloadOf(a).Sequences.Memory(address) != memory || core.PayloadOf(a).Sequences.Last() != address {
					t.Fatal("PLANS lost sequence memory")
				}
			} else if core.PayloadOf(a).Sequences.Len() != 0 || core.PayloadOf(a).Sequences.Last() != (ids.ObjectAddress{}) {
				t.Fatal("sequence memories retained")
			}
			if category != parser.DiscardAll {
				enginetest.TransactionEnd(t, a, tx, false)
			}
		})
	}
}

func TestDiscardPublicationBoundary(t *testing.T) {
	for _, category := range []parser.DiscardCategory{parser.DiscardPlans, parser.DiscardSequences, parser.DiscardAll} {
		for _, before := range []bool{false, true} {
			t.Run(map[bool]string{true: "cancel-before", false: "cancel-after"}[before], func(t *testing.T) {
				s := enginetest.StartSession(t, engine.New(), nil)
				address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 90001}
				core.PayloadOf(s).Sequences.DemandLocked(address).SetLocked(7, true)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				op, scope := discardUnitScope(t, s, ctx, category)
				defer op.Done()
				if before {
					cancel()
				}
				result, err := core.ScopeExecuteDiscard(scope, &parser.Discard{Category: category}, 0)
				if before {
					if !errors.Is(err, context.Canceled) || scope.Completed || s.DiscardPlansGeneration != 0 || core.PayloadOf(s).Sequences.Memory(address) == nil {
						t.Fatal("canceled preflight installed effects", err)
					}
					if err := scope.Finish(err); !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				} else {
					if err != nil || result.Count != 0 || result.Rows != nil || !scope.Completed || !core.ScopeSessionCompleted(scope) {
						t.Fatal(result, err)
					}
					cancel()
					if err := scope.Finish(nil); err != nil {
						t.Fatal("late cancellation retracted completed session effect", err)
					}
					if err := scope.Finish(nil); err != nil {
						t.Fatal("second Finish changed success", err)
					}
				}
			})
		}
	}
	t.Run("TemporaryCancelBeforeFinish", func(t *testing.T) {
		e := engine.New()
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "CREATE TEMP TABLE discard_cancel(v int)")
		catalog := e.Catalog.State
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		op, scope := discardUnitScope(t, s, ctx, parser.DiscardTemp)
		defer op.Done()
		_, err := core.ScopeExecuteDiscard(scope, &parser.Discard{Category: parser.DiscardTemp}, 0)
		if err != nil {
			scope.Finish(err)
			t.Fatal(err)
		}
		cancel()
		if err := scope.Finish(nil); !errors.Is(err, context.Canceled) || e.Catalog.State != catalog {
			t.Fatal("canceled TEMP partially published", err)
		}
	})
	t.Run("SubsetPreservesPrivateRoots", func(t *testing.T) {
		e := engine.New()
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "CREATE TEMP TABLE discard_pending(v int)")
		enginetest.SessionSQL(t, s, "BEGIN")
		enginetest.SessionSQL(t, s, "INSERT INTO discard_pending VALUES(7)")
		enginetest.SessionSQL(t, s, "SAVEPOINT mark")
		catalog, marks := s.Transactions.Journal(), len(s.Transactions.Savepoints)
		var address ids.ObjectAddress
		for a, rows := range s.Transactions.Writes {
			if len(rows) != 0 {
				address = a
			}
		}
		rows := s.Transactions.Writes[address]
		if len(rows) == 0 {
			t.Fatal("missing genuine private write")
		}
		for _, category := range []parser.DiscardCategory{parser.DiscardPlans, parser.DiscardSequences} {
			discardUnitApply(t, s, category)
			if s.Transactions.Journal() != catalog || len(s.Transactions.Savepoints) != marks || &s.Transactions.Writes[address][0] != &rows[0] {
				t.Fatal("stage-free subset merged or replaced private roots")
			}
		}
		enginetest.SessionSQL(t, s, "ROLLBACK")
	})
}

func TestDiscardCaptureGeneration(t *testing.T) {
	t.Run("ChangedSignatureDoesNotPublishCaptures", func(t *testing.T) {
		e := engine.New()
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "CREATE TABLE discard_signature_capture(v int)")
		enginetest.SessionSQL(t, s, "CREATE SEQUENCE discard_signature_seq")
		ast, d := enginetest.PreparedDescription(t, e, s, "SELECT *,TIMESTAMP 'now',nextval('discard_signature_seq'),'integer'::regtype FROM discard_signature_capture")
		if len(d.Temporals) == 0 || d.Sequences == nil || d.Regtypes == nil {
			t.Fatal("missing real capture groups")
		}
		before := d
		sequenceBefore, regtypeBefore := *d.Sequences, *d.Regtypes
		enginetest.SessionSQL(t, s, "ALTER TABLE discard_signature_capture ADD COLUMN other text")
		discardUnitApply(t, s, parser.DiscardPlans)
		for range 2 {
			r, err := enginetest.PreparedExecute(e, s, ast, &d)
			if r.Rows != nil {
				r.Rows.Close()
				t.Fatal("rejected signature returned rows")
			}
			var diagnostic interface{ SQLState() string }
			if !errors.As(err, &diagnostic) || diagnostic.SQLState() != "0A000" || err.Error() != "stuntgres: cached plan must not change result type" {
				t.Fatal("changed signature admitted", err)
			}
			if d.PlanOwner != before.PlanOwner || d.PlanGeneration != before.PlanGeneration || &d.Temporals[0] != &before.Temporals[0] || !reflect.DeepEqual(d.Results, before.Results) || !reflect.DeepEqual(*d.Sequences, sequenceBefore) || !reflect.DeepEqual(*d.Regtypes, regtypeBefore) {
				t.Fatal("signature rejection published capture group or stamp")
			}
		}
	})
	t.Run("ReplacementDoesNotPublishCaptures", func(t *testing.T) {
		e := engine.New()
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "CREATE SEQUENCE discard_retired_seq")
		ast, d := enginetest.PreparedDescription(t, e, s, "SELECT TIMESTAMP 'now',nextval('discard_retired_seq'),'integer'::regtype")
		before := d
		sequenceBefore, regtypeBefore := *d.Sequences, *d.Regtypes
		if err := engine.Reset(context.Background(), e); err != nil {
			t.Fatal(err)
		}
		enginetest.SessionSQL(t, s, "CREATE SEQUENCE discard_retired_seq")
		discardUnitApply(t, s, parser.DiscardPlans)
		for range 2 {
			r, err := enginetest.PreparedExecute(e, s, ast, &d)
			if r.Rows != nil {
				r.Rows.Close()
				t.Fatal("retired authority returned rows")
			}
			if !errors.Is(err, ids.ErrCatalogReplaced) {
				t.Fatal("DISCARD rescued retired sequence provenance", err)
			}
			if d.PlanOwner != before.PlanOwner || d.PlanGeneration != before.PlanGeneration || &d.Temporals[0] != &before.Temporals[0] || !reflect.DeepEqual(*d.Sequences, sequenceBefore) || !reflect.DeepEqual(*d.Regtypes, regtypeBefore) {
				t.Fatal("replacement rejection published capture group or stamp")
			}
		}
	})
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	// Genuine analyzer groups, retained descriptions and catalog fences; SQL is
	// only fixture construction, not a duplicate public response witness.
	enginetest.SessionSQL(t, s, "CREATE SEQUENCE discard_capture_seq")
	ast, d := enginetest.PreparedDescription(t, e, s, "SELECT TIMESTAMP 'now','{now}'::timestamp[],nextval('discard_capture_seq'),'integer'::regtype")
	if len(d.Temporals) < 2 || d.Sequences == nil || d.Regtypes == nil || d.PlanOwner != s.SessionToken {
		t.Fatal("missing complete private capture fixture")
	}
	original := d
	sequenceCell, regtypeCell := d.Sequences, d.Regtypes
	discardUnitApply(t, s, parser.DiscardPlans)
	if d.PlanGeneration != original.PlanGeneration || &d.Temporals[0] != &original.Temporals[0] {
		t.Fatal("discard eagerly mutated descriptions")
	}
	result, err := enginetest.PreparedExecute(e, s, ast, &d)
	if err != nil {
		t.Fatal(err)
	}
	result.Rows.Close()
	if d.PlanGeneration != s.DiscardPlansGeneration || d.PlanOwner != s.SessionToken || d.Sequences != sequenceCell || d.Regtypes != regtypeCell || &d.Temporals[0] == &original.Temporals[0] {
		t.Fatal("capture groups not lazily refreshed together")
	}
	if err := core.CheckStatementSignature(original, d); err != nil {
		t.Fatal("DISCARD changed fixed signature", err)
	}
	stable := d
	result, err = enginetest.PreparedExecute(e, s, ast, &d)
	if err != nil {
		t.Fatal(err)
	}
	result.Rows.Close()
	if &d.Temporals[0] != &stable.Temporals[0] || d.Sequences != stable.Sequences || d.Regtypes != stable.Regtypes {
		t.Fatal("unchanged generation allocated capture state")
	}
	// A genuine missing dependency fails reanalysis before publishing any stamp
	// or capture group. The retained definition remains available to its owner.
	enginetest.SessionSQL(t, s, "DROP SEQUENCE discard_capture_seq")
	discardUnitApply(t, s, parser.DiscardPlans)
	before := d
	sequenceBefore, regtypeBefore := *d.Sequences, *d.Regtypes
	_, err = enginetest.PreparedExecute(e, s, ast, &d)
	if err == nil || d.PlanGeneration != before.PlanGeneration || &d.Temporals[0] != &before.Temporals[0] || !reflect.DeepEqual(*d.Sequences, sequenceBefore) || !reflect.DeepEqual(*d.Regtypes, regtypeBefore) {
		t.Fatal("failed group published captures", err)
	}
	s.DiscardPlansGeneration = ^uint64(0)
	core.PayloadOf(s).PreparedSQL.Install("p", &core.PreparedDefinition{Body: ast, Description: d})
	op, scope := discardUnitScope(t, s, context.Background(), parser.DiscardAll)
	_, err = core.ScopeExecuteDiscard(scope, &parser.Discard{Category: parser.DiscardAll}, 0)
	if err == nil || core.PayloadOf(s).PreparedSQL.Lookup("p") == nil || scope.Completed {
		t.Fatal("generation exhaustion installed effects", err)
	}
	scope.Finish(err)
	op.Done()
}

func TestDiscardTemporaryOverlay(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TEMP TABLE discard_overlay(v int)")
	enginetest.SessionSQL(t, s, "INSERT INTO discard_overlay VALUES(7)")
	namespace := s.TemporaryNamespace
	var relation *catalog.Relation
	for _, d := range e.Catalog.State.Descriptors() {
		if r, ok := d.(*catalog.Relation); ok && r.Name() == "discard_overlay" {
			relation = r
		}
	}
	if relation == nil {
		t.Fatal("missing actual relation fixture")
	}
	storage := e.Storage.Relations[relation.Address()]
	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "CREATE TEMP TABLE discard_private(v int)")
	private := e.PrivateCatalogLocked(s.Transactions.Journal())
	var privateAddress ids.ObjectAddress
	for a, d := range private.Descriptors() {
		if d.Name() == "discard_private" {
			privateAddress = a
		}
	}
	op, scope := discardUnitScope(t, s, context.Background(), parser.DiscardTemp)
	_, err := core.ScopeExecuteDiscard(scope, &parser.Discard{Category: parser.DiscardTemp}, 0)
	if err != nil {
		scope.Finish(err)
		op.Done()
		t.Fatal(err)
	}
	if scope.Completed || core.ScopeSessionCompleted(scope) || scope.StatementCatalog() == nil || !scope.ProjectedRoots {
		t.Fatal("TEMP bypasses private publication")
	}
	if scope.StatementCatalog().Originals[relation.Address()] != relation || scope.StatementCatalog().Descriptors[relation.Address()] != nil || e.Storage.Relations[relation.Address()] != storage {
		t.Fatal("TEMP uses live undo instead of catalog original fence")
	}
	if original, present := scope.StatementCatalog().Originals[privateAddress]; !present || original != nil {
		t.Fatal("new private TEMP target lost committed absence fence")
	}
	if err := scope.Finish(nil); err != nil {
		op.Done()
		t.Fatal(err)
	}
	op.Done()
	if e.Catalog.State.Get(relation.Address()) != relation || s.Transactions.Journal() == nil || s.TemporaryNamespace != namespace {
		t.Fatal("private deletion leaked to shared catalog or retired namespace")
	}
	enginetest.SessionSQL(t, s, "ROLLBACK")
	if e.Catalog.State.Get(relation.Address()) != relation || e.Storage.Relations[relation.Address()] != storage || s.Transactions.Journal() != nil {
		t.Fatal("rollback failed to release private deletion")
	}
	t.Run("CollationDependentProjection", func(t *testing.T) {
		e := engine.New()
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, `CREATE COLLATION pg_temp.discard_collation FROM pg_catalog."C"`)
		enginetest.SessionSQL(t, s, `CREATE TABLE discard_survivor(id int,v text COLLATE pg_temp.discard_collation)`)
		enginetest.SessionSQL(t, s, `INSERT INTO discard_survivor VALUES(7,'a')`)
		namespace := s.TemporaryNamespace
		var survivor *catalog.Relation
		for _, d := range e.Catalog.State.Descriptors() {
			if r, ok := d.(*catalog.Relation); ok && r.Name() == "discard_survivor" {
				survivor = r
			}
		}
		if survivor == nil {
			t.Fatal("missing durable dependent fixture")
		}
		durableRows := e.Storage.Relations[survivor.Address()].Versions
		discardUnitApply(t, s, parser.DiscardTemp)
		next := e.Catalog.State.MustRelation(survivor.Address())
		if next == survivor || len(next.Columns) != 1 || len(e.Storage.Relations[survivor.Address()].Versions[0].Values) != 1 || len(durableRows[0].Values) != 2 {
			t.Fatal("CASCADE failed provider-owned durable projection or mutated old rows")
		}
		if e.Catalog.State.Get(namespace) == nil || s.TemporaryNamespace != namespace {
			t.Fatal("SQL TEMP retired its namespace")
		}
		for _, d := range e.Catalog.State.Descriptors() {
			if d.Namespace() == namespace {
				t.Fatal("owned TEMP collation child survived", d.Name())
			}
		}
	})
	t.Run("CollationTransactionalProjection", func(t *testing.T) {
		for _, boundary := range []string{"rollback", "savepoint", "commit"} {
			t.Run(boundary, func(t *testing.T) {
				e := engine.New()
				s := enginetest.StartSession(t, e, nil)
				enginetest.SessionSQL(t, s, `CREATE COLLATION pg_temp.discard_private_coll FROM pg_catalog."C"`)
				enginetest.SessionSQL(t, s, "CREATE TABLE discard_private_survivor(id int,v text COLLATE pg_temp.discard_private_coll)")
				enginetest.SessionSQL(t, s, "INSERT INTO discard_private_survivor VALUES(7,'a')")
				enginetest.SessionSQL(t, s, "CREATE INDEX discard_private_index ON discard_private_survivor(v)")
				var survivor *catalog.Relation
				var providerAddress, indexAddress ids.ObjectAddress
				for a, d := range e.Catalog.State.Descriptors() {
					switch d.Name() {
					case "discard_private_survivor":
						// The associated composite type has the same name; it must
						// not overwrite the actual relation selected earlier.
						if r, ok := d.(*catalog.Relation); ok {
							survivor = r
						}
					case "discard_private_coll":
						providerAddress = a
					case "discard_private_index":
						indexAddress = a
					}
				}
				provider, index := e.Catalog.State.Get(providerAddress), e.Catalog.State.Get(indexAddress)
				if survivor == nil || provider == nil || index == nil {
					t.Fatal("missing real dependent closure fixture")
				}
				namespace, storage := s.TemporaryNamespace, e.Storage.Relations[survivor.Address()]
				enginetest.SessionSQL(t, s, "BEGIN")
				if boundary == "savepoint" {
					enginetest.SessionSQL(t, s, "SAVEPOINT original")
				}
				op, scope := discardUnitScope(t, s, context.Background(), parser.DiscardTemp)
				_, err := core.ScopeExecuteDiscard(scope, &parser.Discard{Category: parser.DiscardTemp}, 0)
				if err != nil {
					scope.Finish(err)
					op.Done()
					t.Fatal(err)
				}
				if scope.Completed || core.ScopeSessionCompleted(scope) || !scope.ProjectedRoots || scope.StatementCatalog().Originals[survivor.Address()] != survivor || scope.StatementCatalog().Originals[providerAddress] != provider || scope.StatementCatalog().Originals[indexAddress] != index {
					scope.Finish(errors.New("invalid projection"))
					op.Done()
					t.Fatal("private projection lost original descriptor fences")
				}
				if err := scope.Finish(nil); err != nil {
					op.Done()
					t.Fatal(err)
				}
				op.Done()
				private := e.PrivateCatalogLocked(s.Transactions.Journal())
				projected := private.MustRelation(survivor.Address())
				if projected == survivor || len(projected.Columns) != 1 || private.Get(providerAddress) != nil || private.Get(indexAddress) != nil || e.Catalog.State.Get(survivor.Address()) != survivor || e.Storage.Relations[survivor.Address()] != storage || len(storage.Versions[0].Values) != 2 {
					t.Fatal("private projection leaked into committed descriptor/data or missed closure")
				}
				switch boundary {
				case "rollback":
					enginetest.SessionSQL(t, s, "ROLLBACK")
				case "savepoint":
					enginetest.SessionSQL(t, s, "ROLLBACK TO original")
					enginetest.SessionSQL(t, s, "COMMIT")
				case "commit":
					enginetest.SessionSQL(t, s, "COMMIT")
				}
				if boundary == "commit" {
					if len(e.Catalog.State.MustRelation(survivor.Address()).Columns) != 1 || len(e.Storage.Relations[survivor.Address()].Versions[0].Values) != 1 || e.Catalog.State.Get(providerAddress) != nil || e.Catalog.State.Get(indexAddress) != nil {
						t.Fatal("commit lost projected durable consumer or retained provider/index")
					}
				} else if e.Catalog.State.Get(survivor.Address()) != survivor || e.Catalog.State.Get(providerAddress) != provider || e.Catalog.State.Get(indexAddress) != index || e.Storage.Relations[survivor.Address()] != storage || len(storage.Versions[0].Values) != 2 {
					t.Fatal("rollback did not restore exact durable descriptor/data/provider/index")
				}
				if s.TemporaryNamespace != namespace || e.Catalog.State.Get(namespace) == nil {
					t.Fatal("projection retired TEMP namespace")
				}
			})
		}
	})
	t.Run("LiveCursorClosurePreflight", func(t *testing.T) {
		for _, exhausted := range []bool{false, true} {
			e := engine.New()
			s := enginetest.StartSession(t, e, nil)
			enginetest.SessionSQL(t, s, "CREATE TEMP TABLE discard_guard(v int)")
			enginetest.SessionSQL(t, s, "INSERT INTO discard_guard VALUES(7)")
			enginetest.SessionSQL(t, s, "BEGIN")
			enginetest.SessionSQL(t, s, "DECLARE c CURSOR FOR SELECT v FROM discard_guard")
			if exhausted {
				rows := enginetest.SessionSQL(t, s, "FETCH ALL FROM c")
				rows.Rows.Close()
			}
			cursor := core.PayloadOf(s).Cursors.Entries["c"]
			if cursor.Root == nil || len(core.CursorLeaves(cursor)) == 0 {
				t.Fatal("missing actual retained source manifest")
			}
			catalog, namespace := e.Catalog.State, s.TemporaryNamespace
			op, scope := discardUnitScope(t, s, context.Background(), parser.DiscardTemp)
			_, err := core.ScopeExecuteDiscard(scope, &parser.Discard{Category: parser.DiscardTemp}, 0)
			if err == nil || err.Error() != `stuntgres: cannot DROP TABLE "discard_guard" because it is being used by active queries in this session` || scope.StatementCatalog() != nil || scope.ProjectedRoots || e.Catalog.State != catalog || s.TemporaryNamespace != namespace || cursor.Root == nil {
				scope.Finish(err)
				op.Done()
				t.Fatal("live cursor preflight installed effects or lost source", err)
			}
			// The concrete ALL composition owns CLOSE at its eventual successful
			// frontier, so its staged closure must not reject the same source.
			if err := core.ScopeStageDiscardTemporary(scope, true); err != nil {
				scope.Finish(err)
				op.Done()
				t.Fatal("ALL staging failed its CLOSE exemption", err)
			}
			scope.Finish(errors.New("discard unit candidate discarded"))
			op.Done()
			enginetest.SessionSQL(t, s, "ROLLBACK")
		}
	})
}

type discardDefaultProvider struct {
	calls int
	role  string
}

func (p *discardDefaultProvider) SessionDefault(_ context.Context, d settings.Definition) (string, bool, error) {
	p.calls++
	switch d.Name {
	case "application_name":
		return "discard-configured", true, nil
	case "role":
		if p.role != "" {
			return p.role, true, nil
		}
		return "discard_reset_role", true, nil
	}
	return "", false, nil
}

func TestDiscardConfiguredReset(t *testing.T) {
	for _, name := range []string{"discard_reset_role", "postgres"} {
		t.Run(name, func(t *testing.T) {
			e := engine.New()
			enginetest.Run(t, e, "CREATE ROLE discard_reset_role")
			provider := &discardDefaultProvider{role: name}
			s := enginetest.StartSession(t, e, provider)
			calls := provider.calls
			reset, authenticated, counted := s.Authorization.State.ResetRole, s.Authorization.State.Authenticated, s.CountedAuthenticated
			captured := s.Authorization.State
			// Alter genuine owner overrides without inventing connector options.
			s.Settings.Values["application_name"] = "changed"
			s.Settings.Typed["application_name"] = settings.Value{Text: "changed"}
			s.Settings.Placeholders["discard.placeholder"] = true
			s.Settings.Values["discard.placeholder"] = "changed"
			s.Settings.Typed["discard.placeholder"] = settings.Value{Text: "changed"}
			s.Authorization.State.CurrentUser = authenticated
			s.Authorization.State.ActiveRole, s.Authorization.State.RoleText = false, ""
			discardUnitApply(t, s, parser.DiscardAll)
			if provider.calls != calls || s.Settings.Value("application_name") != "discard-configured" || !s.Settings.Placeholders["discard.placeholder"] || s.Authorization.State.CurrentUser != reset || s.Authorization.State.SessionUser != authenticated || s.Authorization.State != captured || s.CountedAuthenticated != counted {
				t.Fatal("ALL lost configured defaults/recognition/identity")
			}
			before := s.Authorization.State
			s.Authorization.Revision = ^uint64(0)
			op, scope := discardUnitScope(t, s, context.Background(), parser.DiscardAll)
			_, err := core.ScopeExecuteDiscard(scope, &parser.Discard{Category: parser.DiscardAll}, 0)
			if err == nil || !reflect.DeepEqual(before, s.Authorization.State) || scope.Completed {
				t.Fatal("revision exhaustion installed effects", err)
			}
			scope.Finish(err)
			op.Done()
		})
	}
}

// currvalIs reports whether a session memory holds currval want.
func currvalIs(m *sequence.Memory, want int64) bool {
	v, ok := m.Current()
	return ok && v == want
}
