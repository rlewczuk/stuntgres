package core_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestPGStatDatabaseConflictsAdmission(t *testing.T) {
	t.Run("routine_metadata", func(t *testing.T) {
		e, other := engine.New(), engine.New()
		getters := []struct {
			id   ids.OID
			name string
		}{
			{3065, "pg_stat_get_db_conflict_tablespace"},
			{3066, "pg_stat_get_db_conflict_lock"},
			{3067, "pg_stat_get_db_conflict_snapshot"},
			{3068, "pg_stat_get_db_conflict_bufferpin"},
			{3069, "pg_stat_get_db_conflict_startup_deadlock"},
			{6309, "pg_stat_get_db_conflict_logicalslot"},
		}
		for _, g := range getters {
			address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: g.id}
			view := e.CatalogRead()
			p, ok := view.Procedure(address)
			q, exists := other.CatalogRead().Procedure(address)
			if !ok || !exists || p == q || p.Builtin == nil || p.Builtin != q.Builtin || p.Builtin != routine.BuiltinRoutine(g.id) {
				t.Fatalf("metadata descriptor mismatch for %s: %v %v", g.name, p, q)
			}
			wantID := catalog.RoutineIdentity{ID: g.id, Namespace: ids.PGCatalogNamespaceOID, Name: g.name, Signature: "26"}
			if p.Builtin.Identity != wantID || p.Result != 20 || p.RoutineKind != catalog.FunctionRoutine ||
				!p.Strict || p.Volatility != expr.Stable || p.Builtin.Parallel != 'r' || p.ReturnsSet() ||
				p.Builtin.Providers != 0 || p.OutputDeclaration() != nil {
				t.Fatalf("unexpected declaration for %s: %+v %+v", g.name, p, p.Builtin)
			}
			if p.Display != (catalog.RoutineDisplay{Language: catalog.InternalRoutineLanguage, Source: g.name}) ||
				p.ACL.Explicit || len(p.ACL.Entries) != 0 || p.Owner != e.Roles().LookupRef("postgres") {
				t.Fatalf("unexpected ACL/display for %s: %+v", g.name, p)
			}
			if err := (stored.ProcedureProvider{}).Validate(view, p); err != nil {
				t.Fatal(err)
			}
			for _, provider := range []expr.RoutineProvider{
				functions.CatalogRoutineProvider,
				functions.OperatorRoutineProvider,
				functions.EmbeddedRoutineProvider,
				functions.IndexSupportRoutineProvider,
			} {
				if _, err := routine.LookupBuiltinRoutineDeclaration(provider, g.name, []sqltype.ID{sqltype.Oid}); err == nil {
					t.Fatalf("metadata-only getter %s acquired callable capability in %v", g.name, provider)
				}
			}
		}
	})

	t.Run("keep_suppression_and_reader_demand", func(t *testing.T) {
		e := engine.New()
		view := e.CatalogRead()
		d := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.StatDatabaseConflictsOID})
		ref := view.CatalogOwner().Domain.Ref(view.Epoch(), d.Address())
		boolean, _ := view.LookupType(sqltype.Bool)
		root := &plan.FilterNode{
			Child:     &plan.SourceNode{Ref: ref},
			Predicate: plan.LiteralExpr{Info: expr.Info{Usage: boolean.Usage()}, Value: sqltype.Boolean(boolean, false)},
		}
		leaf := exec.Leaf{Ref: ref, Relation: d, Table: &parser.TableReference{}}
		query := catalogrt.KeepQuery{Root: root, Leaves: []exec.Leaf{leaf}}
		if !query.ScalarStatsReadSuppressed([]exec.Leaf{leaf}, 0, plan.RowMark{}) {
			t.Fatal("expected WHERE FALSE to suppress scalar stats read")
		}

		admin := enginetest.StartSession(t, e, nil)
		reader := enginetest.StartSession(t, e, nil)
		statsFunctionExec(t, admin, "CREATE ROLE conflicts_admission_reader")
		statsFunctionExec(t, reader, "SET ROLE conflicts_admission_reader", "SET stats_fetch_consistency=snapshot", "BEGIN")
		defer statsFunctionExec(t, reader, "ROLLBACK")

		owned := reflect.ValueOf(core.PayloadOf(reader)).Elem().FieldByName("statsReader")
		assertReaderEmpty := func(label string) {
			t.Helper()
			if owned.FieldByName("full").Bool() || !owned.FieldByName("stamp").IsZero() {
				t.Fatalf("%s unexpectedly initialized statsReader", label)
			}
		}

		// Identity/presence-only and WHERE FALSE queries leave Reader uninitialized.
		for _, q := range []string{
			"SELECT datid::int8, datname FROM pg_catalog.pg_stat_database_conflicts",
			"SELECT count(*) FROM pg_catalog.pg_stat_database_conflicts",
			"SELECT 1 FROM pg_catalog.pg_stat_database_conflicts",
			"SELECT confl_lock FROM pg_catalog.pg_stat_database_conflicts WHERE FALSE",
		} {
			statsFunctionExec(t, reader, q)
			assertReaderEmpty(q)
		}

		// Revoking one getter denies WHERE FALSE and frontier joins before Reader init.
		statsFunctionExec(t, admin, "REVOKE EXECUTE ON FUNCTION pg_catalog.pg_stat_get_db_conflict_lock(oid) FROM PUBLIC")
		statsFunctionExec(t, reader, "SAVEPOINT sp_revoked")
		ast, desc := enginetest.PreparedDescription(t, e, reader, "SELECT confl_lock FROM pg_catalog.pg_stat_database_conflicts WHERE FALSE")
		res, err := enginetest.PreparedExecute(e, reader, ast, &desc)
		if res.Rows != nil {
			res.Rows.Close()
			t.Fatal("revoked WHERE FALSE published rows")
		}
		enginetest.Diagnostic(t, err, sqlstate.Error{Code: "42501", Message: "permission denied for function pg_stat_get_db_conflict_lock"})
		assertReaderEmpty("revoked WHERE FALSE")
		statsFunctionExec(t, reader, "ROLLBACK TO SAVEPOINT sp_revoked")

		// Frontier join with pg_stat_bgwriter must deny before bgwriter initializes Reader.
		statsFunctionExec(t, reader, "SAVEPOINT sp_join")
		ast, desc = enginetest.PreparedDescription(t, e, reader, "SELECT b.buffers_clean, c.confl_lock FROM pg_catalog.pg_stat_bgwriter b, pg_catalog.pg_stat_database_conflicts c")
		res, err = enginetest.PreparedExecute(e, reader, ast, &desc)
		if res.Rows != nil {
			res.Rows.Close()
			t.Fatal("revoked frontier join published rows")
		}
		enginetest.Diagnostic(t, err, sqlstate.Error{Code: "42501", Message: "permission denied for function pg_stat_get_db_conflict_lock"})
		assertReaderEmpty("revoked frontier join")
		statsFunctionExec(t, reader, "ROLLBACK TO SAVEPOINT sp_join")

		// Identity-only and unrelated counter still work while confl_lock is revoked.
		statsFunctionExec(t, reader, "SELECT datid::int8, datname FROM pg_catalog.pg_stat_database_conflicts")
		assertReaderEmpty("identity after revoke")

		// Regranting restores prepared execution without retaining stale denial.
		statsFunctionExec(t, admin, "GRANT EXECUTE ON FUNCTION pg_catalog.pg_stat_get_db_conflict_lock(oid) TO PUBLIC")
		statsFunctionExec(t, reader, "SELECT confl_lock FROM pg_catalog.pg_stat_database_conflicts")
		if !owned.FieldByName("full").Bool() || owned.FieldByName("stamp").IsZero() {
			t.Fatal("counter query did not initialize snapshot Reader")
		}
	})
}

func TestPGStatDatabaseConflictsControlAuthority(t *testing.T) {
	e := engine.New()
	admin := enginetest.StartSession(t, e, nil)
	statsFunctionExec(t, admin, "CREATE DATABASE conflicts_ctrl_noconn WITH ALLOW_CONNECTIONS false")

	defaultDB := e.CatalogRead().MustDatabase(e.Catalog.DatabaseAddress()).Name()
	vec := statistics.DatabaseRecoveryConflicts{Tablespace: 1, Lock: 2, Snapshot: 3, BufferPin: 4, Deadlock: 5, ActiveLogicalSlot: 6}

	// Exact-name target including ALLOW_CONNECTIONS=false succeeds without borrowing a connection.
	if err := e.SetDatabaseRecoveryConflicts(t.Context(), "conflicts_ctrl_noconn", vec); err != nil {
		t.Fatalf("noCONNECT target failed: %v", err)
	}
	if err := e.SetDatabaseRecoveryConflicts(t.Context(), defaultDB, vec); err != nil {
		t.Fatalf("%s target failed: %v", defaultDB, err)
	}

	// Unknown database name fails without creating a registration.
	if err := e.SetDatabaseRecoveryConflicts(t.Context(), "no_such_db_xyz", vec); err == nil {
		t.Fatal("expected error for unknown database")
	}

	// Pre-cancelled context leaves state unchanged.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	other := statistics.DatabaseRecoveryConflicts{Tablespace: 99}
	if err := e.SetDatabaseRecoveryConflicts(ctx, defaultDB, other); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	key := statistics.Key{Object: e.Catalog.Domain.Ref(0, e.Catalog.DatabaseAddress()), Category: statistics.Database}
	if got := e.Statistics.Read(key).Database.RecoveryConflicts; got != vec {
		t.Fatalf("cancelled set mutated state: got %+v want %+v", got, vec)
	}

	// Invalid vector fails atomically without mutating state.
	if err := e.SetDatabaseRecoveryConflicts(t.Context(), defaultDB, statistics.DatabaseRecoveryConflicts{Deadlock: -1}); err == nil {
		t.Fatal("expected error for negative deadlock")
	}
	if got := e.Statistics.Read(key).Database.RecoveryConflicts; got != vec {
		t.Fatalf("invalid set mutated state: got %+v want %+v", got, vec)
	}

	// Concurrent setter + replacement + read serialization (Engine.Mu -> Provider.mu).
	var wg sync.WaitGroup
	for i := range 3 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 25 {
				v := statistics.DatabaseRecoveryConflicts{Tablespace: int64(id), Lock: int64(j)}
				_ = e.SetDatabaseRecoveryConflicts(t.Context(), defaultDB, v)
				_ = e.Statistics.Read(key)
				if j%10 == 0 {
					e.Mu.Lock()
					e.Statistics.Replace(time.Unix(int64(j), 0), nil)
					e.Mu.Unlock()
				}
			}
		}(i)
	}
	wg.Wait()
}
